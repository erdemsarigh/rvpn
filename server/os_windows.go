package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const serviceName = "GecitServer"

// Program Files kullanılır: ProgramData'nın aksine normal kullanıcılar buraya
// yazamaz, dolayısıyla SYSTEM olarak çalışan exe ya da ayar değiştirilemez.
func installDir() string {
	d, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		d = `C:\Program Files`
	}
	return filepath.Join(d, "Gecit Server")
}

func defaultConfig() string { return filepath.Join(installDir(), "server.json") }

// restrictFile dosyayı yalnızca SYSTEM ve Administrators'a açar.
func restrictFile(p string) error {
	sd, err := windows.SecurityDescriptorFromString("D:PAI(A;;FA;;;SY)(A;;FA;;;BA)")
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(p, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

type service struct {
	path    string
	verbose bool
}

func (s *service) Execute(_ []string, req <-chan svc.ChangeRequest, st chan<- svc.Status) (bool, uint32) {
	st <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runServer(ctx, s.path, s.verbose) }()
	st <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case err := <-done:
			if err != nil {
				log.Printf("Hata: %v", err)
				return true, 1
			}
			return false, 0
		case r := <-req:
			switch r.Cmd {
			case svc.Interrogate:
				st <- r.CurrentStatus
			case svc.Stop, svc.Shutdown:
				st <- svc.Status{State: svc.StopPending}
				cancel()
			}
		}
	}
}

func runAsService(path string, verbose bool) (bool, error) {
	is, err := svc.IsWindowsService()
	if err != nil || !is {
		return false, nil
	}
	lp := filepath.Join(filepath.Dir(path), "server.log")
	if fi, err := os.Stat(lp); err == nil && fi.Size() > 5<<20 {
		os.Rename(lp, lp+".old")
	}
	if f, err := os.OpenFile(lp, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		defer f.Close()
		log.SetOutput(f)
	}
	return true, svc.Run(serviceName, &service{path, verbose})
}

func installService(cfg string, port uint16) error {
	cfg, err := filepath.Abs(cfg)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("yönetici olarak çalıştırın: %w", err)
	}
	defer m.Disconnect()
	if err := removeService(m); err != nil {
		return err
	}
	dst := filepath.Join(installDir(), "gecit-server.exe")
	if err := copyFile(exe, dst); err != nil {
		return err
	}
	s, err := m.CreateService(serviceName, dst, mgr.Config{
		StartType: mgr.StartAutomatic, DisplayName: "Geçit VPN Server", Dependencies: []string{"Tcpip"},
	}, "run", "-config", cfg)
	if err != nil {
		return err
	}
	defer s.Close()
	s.SetRecoveryActions([]mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: 3 * time.Second}}, 86400)
	s.SetRecoveryActionsOnNonCrashFailures(true)
	exec.Command("netsh", "advfirewall", "firewall", "delete", "rule", "name=Gecit VPN Server").Run()
	if out, err := exec.Command("netsh", "advfirewall", "firewall", "add", "rule", "name=Gecit VPN Server",
		"dir=in", "action=allow", "protocol=UDP", fmt.Sprintf("localport=%d", port), "program="+dst).CombinedOutput(); err != nil {
		fmt.Printf("Uyarı: Windows güvenlik duvarı kuralı eklenemedi: %s\n", out)
	}
	if err := s.Start(); err != nil {
		return err
	}
	fmt.Printf("Servis çalışıyor. Modem/bulut güvenlik duvarında UDP %d portunu bu makineye yönlendirin.\nGünlük: %s\n",
		port, filepath.Join(filepath.Dir(cfg), "server.log"))
	return nil
}

func uninstallService() error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("yönetici olarak çalıştırın: %w", err)
	}
	defer m.Disconnect()
	if err := removeService(m); err != nil {
		return err
	}
	exec.Command("netsh", "advfirewall", "firewall", "delete", "rule", "name=Gecit VPN Server").Run()
	fmt.Println("Servis kaldırıldı. Ayarlar yerinde duruyor.")
	return nil
}

func removeService(m *mgr.Mgr) error {
	s, err := m.OpenService(serviceName)
	if err != nil {
		return nil // kurulu değil
	}
	s.Control(svc.Stop)
	for i := 0; i < 50; i++ {
		if q, err := s.Query(); err != nil || q.State == svc.Stopped {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	err = s.Delete()
	s.Close()
	if err != nil {
		return err
	}
	for i := 0; i < 50; i++ { // silme, son tanıtıcı kapanınca tamamlanır
		x, err := m.OpenService(serviceName)
		if err != nil {
			return nil
		}
		x.Close()
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("eski servis silinemedi; Hizmetler penceresini kapatıp tekrar deneyin")
}

func copyFile(src, dst string) error {
	if a, err := os.Stat(src); err == nil {
		if b, err := os.Stat(dst); err == nil && os.SameFile(a, b) {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
