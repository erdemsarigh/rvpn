package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"gecit/client/config"
	"gecit/client/engine"
)

const serviceName = "GecitClient"

// Program Files: normal kullanıcılar yazamaz, dolayısıyla SYSTEM olarak
// çalışan exe/dll ya da ayar değiştirilerek yetki yükseltilemez.
func installDir() string {
	d, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		d = `C:\Program Files`
	}
	return filepath.Join(d, "Gecit Client")
}

func defaultConfig() string { return filepath.Join(installDir(), "client.json") }

type service struct {
	cfg *config.Config
	opt engine.Options
}

func (s *service) Execute(_ []string, req <-chan svc.ChangeRequest, st chan<- svc.Status) (bool, uint32) {
	st <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- engine.Run(ctx, s.cfg, s.opt) }()
	st <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case err := <-done:
			if err != nil && ctx.Err() == nil {
				log.Printf("Hata: %v", err)
				return true, 1
			}
			return false, 0
		case r := <-req:
			switch r.Cmd {
			case svc.Interrogate:
				st <- r.CurrentStatus
			case svc.Stop, svc.Shutdown:
				st <- svc.Status{State: svc.StopPending, WaitHint: 20000}
				cancel()
			}
		}
	}
}

func runAsService(path string, c *config.Config, opt engine.Options) (bool, error) {
	is, err := svc.IsWindowsService()
	if err != nil || !is {
		return false, nil
	}
	lp := filepath.Join(filepath.Dir(path), "client.log")
	if fi, err := os.Stat(lp); err == nil && fi.Size() > 5<<20 {
		os.Rename(lp, lp+".old")
	}
	if f, err := os.OpenFile(lp, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		defer f.Close()
		log.SetOutput(f)
	}
	opt.Service = true
	return true, svc.Run(serviceName, &service{c, opt})
}

func connect() (*mgr.Mgr, error) {
	m, err := mgr.Connect()
	if err != nil {
		return nil, fmt.Errorf("yönetici olarak çalıştırın: %w", err)
	}
	return m, nil
}

func open() (*mgr.Mgr, *mgr.Service, error) {
	m, err := connect()
	if err != nil {
		return nil, nil, err
	}
	s, err := m.OpenService(serviceName)
	if err != nil {
		m.Disconnect()
		return nil, nil, fmt.Errorf("servis kurulu değil (install çalıştırın): %w", err)
	}
	return m, s, nil
}

func startService() error {
	m, s, err := open()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	defer s.Close()
	if err := s.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return err
	}
	fmt.Println("Başlatıldı. Durum için: gecit-client status")
	return nil
}

func stopService() error {
	m, s, err := open()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	defer s.Close()
	return stopAndWait(s)
}

func stopAndWait(s *mgr.Service) error {
	if _, err := s.Control(svc.Stop); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
		return err
	}
	for i := 0; i < 150; i++ {
		q, err := s.Query()
		if err != nil {
			return err
		}
		if q.State == svc.Stopped {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return errors.New("servis 30 saniyede durmadı")
}

func applyIfRunning() error {
	m, err := mgr.Connect()
	if err != nil {
		return nil
	}
	defer m.Disconnect()
	s, err := m.OpenService(serviceName)
	if err != nil {
		return nil
	}
	defer s.Close()
	if q, err := s.Query(); err != nil || q.State == svc.Stopped {
		return nil
	}
	if err := stopAndWait(s); err != nil {
		return err
	}
	if err := s.Start(); err != nil {
		return err
	}
	fmt.Println("Değişiklik uygulandı.")
	return nil
}

func installService(cfg string) error {
	cfg, err := filepath.Abs(cfg)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	m, err := connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	dir := installDir()
	dll := filepath.Join(filepath.Dir(exe), "wintun.dll")
	if _, err := os.Stat(dll); err != nil {
		return errors.New("wintun.dll bulunamadı; install.ps1 kullanın ya da wintun.net'ten indirip exe'nin yanına koyun")
	}
	if err := removeService(m); err != nil {
		return err
	}
	dst := filepath.Join(dir, "gecit-client.exe")
	if err := copyFile(exe, dst); err != nil {
		return err
	}
	if err := copyFile(dll, filepath.Join(dir, "wintun.dll")); err != nil {
		return err
	}
	s, err := m.CreateService(serviceName, dst, mgr.Config{
		StartType: mgr.StartAutomatic, DisplayName: "Geçit VPN Client",
		Dependencies: []string{"Nsi", "Tcpip"},
		// Kill switch filtreleri yalnızca bu servisin SID'ine izin verir.
		SidType: windows.SERVICE_SID_TYPE_UNRESTRICTED,
	}, "run", "-config", cfg)
	if err != nil {
		return err
	}
	defer s.Close()
	s.SetRecoveryActions([]mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: 2 * time.Second}}, 86400)
	s.SetRecoveryActionsOnNonCrashFailures(true)
	if err := s.Start(); err != nil {
		return err
	}
	fmt.Printf("Kuruldu ve başlatıldı.\nGünlük: %s\n", filepath.Join(filepath.Dir(cfg), "client.log"))
	return nil
}

func uninstallService() error {
	m, err := connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	if err := removeService(m); err != nil {
		return err
	}
	if err := engine.Cleanup(); err != nil {
		return err
	}
	fmt.Println("Servis kaldırıldı. Ayar dosyası yerinde duruyor:", defaultConfig())
	return nil
}

func removeService(m *mgr.Mgr) error {
	s, err := m.OpenService(serviceName)
	if err != nil {
		return nil // kurulu değil
	}
	stopAndWait(s)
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
	return errors.New("eski servis silinemedi; Hizmetler penceresini kapatıp tekrar deneyin")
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
