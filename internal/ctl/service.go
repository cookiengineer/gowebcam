package ctl

import (
	"fmt"
	"os"
	"os/exec"

	"gowebcam/internal/config"
)

const (
	ServiceName = "webcamd"
	ServicePath = "/etc/systemd/system/webcamd.service"
)

func InstallService(cfg *config.Config, start bool) error {
	const binary = "/usr/local/bin/webcamd"
	if _, err := os.Stat(binary); err != nil {
		return fmt.Errorf("%s not found; install the webcamd binary there before enabling the service", binary)
	}

	unit := fmt.Sprintf(`[Unit]
Description=gowebcam motion recording daemon
Documentation=https://github.com/cookiengineer/gowebcam
After=network.target
Wants=network.target

[Service]
Type=simple
ExecStart=%s -config %s
Restart=always
RestartSec=5
TimeoutStopSec=120
KillSignal=SIGTERM
KillMode=mixed

[Install]
WantedBy=multi-user.target
`, binary, cfg.Path)

	if err := writeFileAtomic(ServicePath, []byte(unit), 0o644); err != nil {
		return err
	}
	if err := systemctl("daemon-reload"); err != nil {
		return err
	}
	if err := systemctl("enable", ServiceName); err != nil {
		return err
	}
	if start {
		if err := systemctl("restart", ServiceName); err != nil {
			return err
		}
		fmt.Println("webcamd.service installed and started.")
	} else {
		fmt.Println("webcamd.service installed (not started).")
	}
	return nil
}

func systemctl(args ...string) error {
	cmd := exec.Command("systemctl", args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func ServiceAction(action string) error {
	switch action {
	case "status", "start", "stop", "restart", "enable", "disable":
		return systemctl(action, ServiceName)
	case "logs":
		cmd := exec.Command("journalctl", "-u", ServiceName, "-n", "200", "--no-pager")
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return cmd.Run()
	default:
		return fmt.Errorf("unknown service action %q", action)
	}
}
