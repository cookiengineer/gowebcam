package ctl

import (
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"gowebcam/internal/config"
)

func loadOrCreateKey(keyPath string) (ssh.Signer, string, error) {
	if data, err := os.ReadFile(keyPath); err == nil {
		signer, err := ssh.ParsePrivateKey(data)
		if err != nil {
			return nil, "", fmt.Errorf("parse existing key %s: %w", keyPath, err)
		}
		_ = os.Chmod(keyPath, 0o600)
		return signer, strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))), nil
	} else if !os.IsNotExist(err) {
		return nil, "", err
	}

	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		return nil, "", fmt.Errorf("ssh-keygen not found; install openssh-client: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
		return nil, "", err
	}
	out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "webcamd", "-f", keyPath).CombinedOutput()
	if err != nil {
		return nil, "", fmt.Errorf("generate ssh key: %v: %s", err, strings.TrimSpace(string(out)))
	}
	_ = os.Chmod(keyPath, 0o600)
	data, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, "", err
	}
	signer, err := ssh.ParsePrivateKey(data)
	if err != nil {
		return nil, "", fmt.Errorf("parse generated key: %w", err)
	}
	return signer, strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))), nil
}

func connectProvision(cfg *config.Config, signer ssh.Signer, password string) (*ssh.Client, ssh.PublicKey, error) {
	var captured ssh.PublicKey
	callback := func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		captured = key
		return nil
	}
	auths := []ssh.AuthMethod{ssh.PublicKeys(signer)}
	if password != "" {
		auths = append(auths, ssh.Password(password))
	}
	addr := net.JoinHostPort(cfg.Storage.Host, strconv.Itoa(cfg.Storage.Port))
	client, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{
		User:            cfg.Storage.User,
		Auth:            auths,
		HostKeyCallback: callback,
		Timeout:         15 * time.Second,
	})
	if err != nil {
		if password == "" {
			return nil, nil, fmt.Errorf("connect %s@%s: %w (the public key may not be installed yet; re-run with --storage-password so webcamctl can install it)", cfg.Storage.User, addr, err)
		}
		return nil, nil, fmt.Errorf("connect %s@%s: %w", cfg.Storage.User, addr, err)
	}
	if captured == nil {
		client.Close()
		return nil, nil, fmt.Errorf("server %s did not present a host key", addr)
	}
	return client, captured, nil
}

func pinHostKey(cfg *config.Config, key ssh.PublicKey) error {
	addr := cfg.Storage.Host
	if cfg.Storage.Port != 22 {
		addr = "[" + cfg.Storage.Host + "]:" + strconv.Itoa(cfg.Storage.Port)
	}
	line := knownhosts.Line([]string{addr}, key)
	if ok, err := fileContainsLine(cfg.Storage.KnownHosts, line); err != nil {
		return err
	} else if ok {
		return nil
	}
	existing, err := os.ReadFile(cfg.Storage.KnownHosts)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	content := string(existing)
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	content += line + "\n"
	return writeFileAtomic(cfg.Storage.KnownHosts, []byte(content), 0o600)
}

func installAuthorizedKey(client *ssh.Client, publicKey string) error {
	sftpClient, err := sftp.NewClient(client)
	if err != nil {
		return err
	}
	defer sftpClient.Close()

	home, err := sftpClient.Getwd()
	if err != nil {
		return err
	}
	sshDir := path.Join(home, ".ssh")
	if err := sftpClient.MkdirAll(sshDir); err != nil {
		return err
	}
	_ = sftpClient.Chmod(sshDir, 0o700)

	authorized := path.Join(sshDir, "authorized_keys")
	existing, err := readRemoteFile(sftpClient, authorized)
	if err != nil {
		return err
	}
	found := false
	for _, line := range strings.Split(string(existing), "\n") {
		if strings.TrimSpace(line) == strings.TrimSpace(publicKey) {
			found = true
			break
		}
	}
	if !found {
		if len(existing) > 0 && !strings.HasSuffix(string(existing), "\n") {
			existing = append(existing, '\n')
		}
		existing = append(existing, []byte(publicKey)...)
		existing = append(existing, '\n')
		tmp := authorized + ".webcamd-tmp"
		if err := writeRemoteFile(sftpClient, tmp, existing, 0o600); err != nil {
			return err
		}
		if err := sftpClient.PosixRename(tmp, authorized); err != nil {
			_ = sftpClient.Remove(authorized)
			if err2 := sftpClient.Rename(tmp, authorized); err2 != nil {
				_ = sftpClient.Remove(tmp)
				return fmt.Errorf("install authorized_key: %v (fallback: %v)", err, err2)
			}
		}
	}
	_ = sftpClient.Chmod(authorized, 0o600)
	return nil
}

func readRemoteFile(client *sftp.Client, name string) ([]byte, error) {
	f, err := client.Open(name)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

func writeRemoteFile(client *sftp.Client, name string, data []byte, mode os.FileMode) error {
	f, err := client.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	_ = client.Chmod(name, mode)
	return nil
}

func remoteDir(client *ssh.Client, configured string) (string, error) {
	sftpClient, err := sftp.NewClient(client)
	if err != nil {
		return "", err
	}
	defer sftpClient.Close()

	home, err := sftpClient.Getwd()
	if err != nil {
		return "", err
	}
	target := configured
	if strings.HasPrefix(target, "~/") {
		target = path.Join(home, strings.TrimPrefix(target, "~/"))
	}
	if !strings.HasPrefix(target, "/") {
		return "", fmt.Errorf("remote directory %q is not absolute", configured)
	}
	if err := sftpClient.MkdirAll(target); err != nil {
		return "", err
	}
	return target, nil
}

func verifyKeyAuth(cfg *config.Config, signer ssh.Signer) error {
	hostKeyCallback, err := knownhosts.New(cfg.Storage.KnownHosts)
	if err != nil {
		return err
	}
	addr := net.JoinHostPort(cfg.Storage.Host, strconv.Itoa(cfg.Storage.Port))
	client, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{
		User:            cfg.Storage.User,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: hostKeyCallback,
		Timeout:         15 * time.Second,
	})
	if err != nil {
		return err
	}
	return client.Close()
}
