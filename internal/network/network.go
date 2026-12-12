package network

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"gowebcam/internal/config"
)

type Manager struct {
	cfg *config.Config
	log *slog.Logger

	mu          sync.Mutex
	lastRecover time.Time
}

func New(cfg *config.Config, log *slog.Logger) *Manager {
	return &Manager{cfg: cfg, log: log}
}

func (m *Manager) Check(ctx context.Context) error {
	host := m.cfg.Network.CheckHost
	port := m.cfg.Network.CheckPort
	if host == "" {
		host = m.cfg.Storage.Host
		port = m.cfg.Storage.Port
	}
	if port == 0 {
		port = 22
	}
	return m.CheckAddr(ctx, host, port)
}

func (m *Manager) CheckAddr(ctx context.Context, host string, port int) error {
	dialer := net.Dialer{Timeout: 5 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return err
	}
	return conn.Close()
}

// Recover tries to bring the configured WiFi interface back without touching
// the LAN interface. NetworkManager is never restarted unless explicitly
// enabled in the configuration.
func (m *Manager) Recover(ctx context.Context) error {
	if !m.cfg.Network.Enabled {
		m.log.Debug("network recovery skipped: disabled")
		return nil
	}

	m.mu.Lock()
	cooldown := time.Duration(m.cfg.Network.ReconnectCooldownSeconds) * time.Second
	if !m.lastRecover.IsZero() && time.Since(m.lastRecover) < cooldown {
		m.mu.Unlock()
		m.log.Debug("network recovery skipped: cooldown")
		return nil
	}
	m.lastRecover = time.Now()
	m.mu.Unlock()

	if err := m.Check(ctx); err == nil {
		m.log.Debug("network recovery not needed: already online")
		return nil
	}

	m.log.Warn("network recovery started",
		"interface", m.cfg.Network.Interface,
		"connection", m.cfg.Network.Connection,
		"ssid", m.cfg.Network.SSID,
	)

	if m.cfg.Network.Connection != "" {
		if out, err := nmcli(ctx, 45*time.Second, "connection", "up", m.cfg.Network.Connection); err != nil {
			m.log.Warn("nmcli connection up failed", "error", err, "output", out)
		} else {
			m.log.Info("nmcli connection up succeeded", "connection", m.cfg.Network.Connection)
		}
	}

	if err := m.waitOnline(ctx, 15*time.Second); err == nil {
		m.log.Info("network recovered")
		return nil
	}

	if m.cfg.Network.SSID != "" {
		args := []string{"device", "wifi", "connect", m.cfg.Network.SSID}
		if m.cfg.Network.Password != "" {
			args = append(args, "password", m.cfg.Network.Password)
		}
		if m.cfg.Network.Interface != "" {
			args = append(args, "ifname", m.cfg.Network.Interface)
		}
		if out, err := nmcli(ctx, 60*time.Second, args...); err != nil {
			m.log.Warn("nmcli wifi connect failed", "error", err, "output", out)
		} else {
			m.log.Info("nmcli wifi connect succeeded", "ssid", m.cfg.Network.SSID)
			if name := ConnectionName(ctx, m.cfg.Network.Interface); name != "" {
				if err := SetRouteMetric(ctx, name); err != nil {
					m.log.Warn("could not lower wifi route priority", "error", err)
				}
			}
		}
	}

	if err := m.waitOnline(ctx, 20*time.Second); err == nil {
		m.log.Info("network recovered")
		return nil
	}

	if m.cfg.Network.RestartNetworkManager {
		m.log.Warn("restarting NetworkManager as last resort")
		if out, err := run(ctx, 60*time.Second, "systemctl", "restart", "NetworkManager"); err != nil {
			m.log.Warn("NetworkManager restart failed", "error", err, "output", out)
		}
		time.Sleep(5 * time.Second)
	}

	if err := m.waitOnline(ctx, 60*time.Second); err != nil {
		m.log.Error("network recovery failed", "error", err)
		return fmt.Errorf("network still unavailable: %w", err)
	}
	m.log.Info("network recovered")
	return nil
}

func (m *Manager) waitOnline(ctx context.Context, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if err := m.Check(ctx); err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("connectivity check timed out")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func EnableRadio(ctx context.Context) (string, error) {
	return nmcli(ctx, 30*time.Second, "radio", "wifi", "on")
}

func ListWiFiInterfaces(ctx context.Context) ([]string, error) {
	out, err := nmcli(ctx, 15*time.Second, "-t", "-f", "DEVICE,TYPE", "device", "status")
	if err != nil {
		return nil, err
	}
	var ifaces []string
	for _, line := range strings.Split(out, "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), ":", 2)
		if len(parts) != 2 {
			continue
		}
		if parts[1] == "wifi" {
			ifaces = append(ifaces, parts[0])
		}
	}
	return ifaces, nil
}

// Connect connects a WiFi interface. It never touches eth0 or the LAN profile.
func Connect(ctx context.Context, iface, ssid, password string) (string, error) {
	if iface == "" {
		return "", errors.New("wifi interface is empty")
	}
	if ssid == "" {
		return "", errors.New("wifi ssid is empty")
	}
	args := []string{"device", "wifi", "connect", ssid}
	if password != "" {
		args = append(args, "password", password)
	}
	args = append(args, "ifname", iface)
	return nmcli(ctx, 90*time.Second, args...)
}

func VerifyConnected(ctx context.Context, iface string) error {
	deadline := time.Now().Add(30 * time.Second)
	for {
		state, _ := nmcli(ctx, 10*time.Second, "-t", "-f", "GENERAL.STATE", "device", "show", iface)
		addr, _ := nmcli(ctx, 10*time.Second, "-t", "-f", "IP4.ADDRESS", "device", "show", iface)
		if strings.Contains(state, "100") && strings.Contains(addr, "IP4.ADDRESS") {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("interface %s did not connect (state=%s)", iface, strings.TrimSpace(state))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func ConnectionUp(ctx context.Context, name string) (string, error) {
	return nmcli(ctx, 60*time.Second, "connection", "up", name)
}

// WiFiRouteMetric keeps the Wi-Fi default route below the usual Ethernet
// metric (100), so enabling Wi-Fi never takes traffic away from the LAN.
const WiFiRouteMetric = 600

func SetRouteMetric(ctx context.Context, connection string) error {
	if connection == "" {
		return nil
	}
	metric := strconv.Itoa(WiFiRouteMetric)
	out, err := nmcli(ctx, 30*time.Second,
		"connection", "modify", connection,
		"ipv4.route-metric", metric,
		"ipv6.route-metric", metric,
	)
	if err != nil {
		return fmt.Errorf("set route metric: %w: %s", err, out)
	}
	if out, err := nmcli(ctx, 60*time.Second, "connection", "up", connection); err != nil {
		return fmt.Errorf("reactivate %s: %w: %s", connection, err, out)
	}
	return nil
}

func ConnectionName(ctx context.Context, iface string) string {
	out, err := nmcli(ctx, 10*time.Second, "-t", "-f", "GENERAL.CONNECTION", "device", "show", iface)
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(out)
	const prefix = "GENERAL.CONNECTION:"
	if strings.HasPrefix(line, prefix) {
		name := strings.TrimSpace(strings.TrimPrefix(line, prefix))
		if name == "--" {
			return ""
		}
		return name
	}
	return ""
}

func Status(ctx context.Context, iface string) (string, error) {
	return nmcli(ctx, 15*time.Second, "device", "show", iface)
}

func Scan(ctx context.Context, iface string) (string, error) {
	args := []string{"-t", "-f", "SSID,SIGNAL,SECURITY", "device", "wifi", "list"}
	if iface != "" {
		args = append(args, "ifname", iface)
	}
	return nmcli(ctx, 30*time.Second, args...)
}

func nmcli(ctx context.Context, timeout time.Duration, args ...string) (string, error) {
	return run(ctx, timeout, "nmcli", args...)
}

func run(ctx context.Context, timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		if ctx.Err() != nil {
			return text, fmt.Errorf("%s timed out: %w", name, ctx.Err())
		}
		return text, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, text)
	}
	return text, nil
}

// IsNetworkError reports whether an upload error is likely caused by
// connectivity rather than by authentication, permissions or a missing file.
func IsNetworkError(err error) bool {
	if err == nil {
		return false
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	text := strings.ToLower(err.Error())
	exclude := []string{
		"permission denied",
		"unable to authenticate",
		"no supported methods remain",
		"host key",
		"knownhosts",
		"no such file",
		"not found",
		"connection refused",
	}
	for _, s := range exclude {
		if strings.Contains(text, s) {
			return false
		}
	}
	include := []string{
		"i/o timeout",
		"connection timed out",
		"connection timeout",
		"no route to host",
		"network is unreachable",
		"temporary failure in name resolution",
		"no such host",
		"server misbehaving",
		"connection reset by peer",
		"broken pipe",
		"unexpected eof",
		"eof",
		"use of closed network connection",
	}
	for _, s := range include {
		if strings.Contains(text, s) {
			return true
		}
	}
	return false
}
