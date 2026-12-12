package ctl

import (
	"bufio"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/term"
)

type prompter struct {
	r *bufio.Reader
}

func newPrompter() *prompter {
	return &prompter{r: bufio.NewReader(os.Stdin)}
}

func (p *prompter) String(label, def string) string {
	if def != "" {
		fmt.Printf("%s [%s]: ", label, def)
	} else {
		fmt.Printf("%s: ", label)
	}
	line, _ := p.r.ReadString('\n')
	line = strings.TrimSpace(line)
	if line == "" {
		return def
	}
	return line
}

func (p *prompter) Secret(label string) string {
	fmt.Printf("%s: ", label)
	fd := int(os.Stdin.Fd())
	if term.IsTerminal(fd) {
		data, err := term.ReadPassword(fd)
		fmt.Println()
		if err == nil {
			return strings.TrimSpace(string(data))
		}
	}
	line, _ := p.r.ReadString('\n')
	return strings.TrimSpace(line)
}

func (p *prompter) Int(label string, def int) int {
	for {
		s := p.String(label, strconv.Itoa(def))
		if s == "" {
			return def
		}
		v, err := strconv.Atoi(s)
		if err == nil {
			return v
		}
		fmt.Println("Please enter a number.")
	}
}

func (p *prompter) Bool(label string, def bool) bool {
	base := "y/N"
	if def {
		base = "Y/n"
	}
	for {
		fmt.Printf("%s [%s]: ", label, base)
		line, _ := p.r.ReadString('\n')
		line = strings.ToLower(strings.TrimSpace(line))
		switch line {
		case "":
			return def
		case "y", "yes":
			return true
		case "n", "no":
			return false
		default:
			fmt.Println("Please answer yes or no.")
		}
	}
}

func ensureDir(path string, mode os.FileMode) error {
	return os.MkdirAll(path, mode)
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".webcamd-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func fileContainsLine(path, line string) (bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	for _, existing := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(existing) == strings.TrimSpace(line) {
			return true, nil
		}
	}
	return false, nil
}

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
}
