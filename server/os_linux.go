package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

func defaultConfig() string { return "/etc/gecit/server.json" }

func restrictFile(p string) error { return os.Chmod(p, 0o600) }

func runAsService(string, bool) (bool, error) { return false, nil }

const unitPath = "/etc/systemd/system/gecit-server.service"
const binPath = "/usr/local/bin/gecit-server"

// Kullanıcı alanı NAT sayesinde servis neredeyse hiçbir yetkiye ihtiyaç duymaz.
const unit = `[Unit]
Description=Gecit VPN server
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=%s run -config %s
Restart=on-failure
RestartSec=3
LimitNOFILE=65536
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
NoNewPrivileges=yes
ProtectSystem=strict
ReadWritePaths=%s
ProtectHome=read-only
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX AF_NETLINK
RestrictNamespaces=yes
MemoryDenyWriteExecute=yes

[Install]
WantedBy=multi-user.target
`

func installService(cfg string, port uint16) error {
	cfg, err := filepath.Abs(cfg)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe != binPath {
		b, err := os.ReadFile(exe)
		if err != nil {
			return err
		}
		tmp := binPath + ".new"
		if err := os.WriteFile(tmp, b, 0o755); err != nil {
			return err
		}
		if err := os.Rename(tmp, binPath); err != nil {
			return err
		}
	}
	if err := os.WriteFile(unitPath, fmt.Appendf(nil, unit, binPath, cfg, filepath.Dir(cfg)), 0o644); err != nil {
		return err
	}
	for _, a := range [][]string{{"daemon-reload"}, {"enable", "gecit-server"}, {"restart", "gecit-server"}} {
		if out, err := exec.Command("systemctl", a...).CombinedOutput(); err != nil {
			return fmt.Errorf("systemctl %v: %w: %s", a, err, out)
		}
	}
	fmt.Printf("Servis çalışıyor. Güvenlik duvarında UDP %d portunu açmayı unutmayın.\n", port)
	return nil
}

func uninstallService() error {
	if out, err := exec.Command("systemctl", "disable", "--now", "gecit-server").CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, out)
	}
	os.Remove(unitPath)
	exec.Command("systemctl", "daemon-reload").Run()
	fmt.Println("Servis kaldırıldı. Ayarlar yerinde duruyor.")
	return nil
}
