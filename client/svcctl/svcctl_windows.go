// Package svcctl, client servisini kurar ve yönetir.
package svcctl

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"gecit/client/config"
	"gecit/client/engine"
)

const serviceName = "GecitClient"

// Program Files: normal kullanıcılar yazamaz, dolayısıyla SYSTEM olarak
// çalışan exe/dll ya da ayar değiştirilerek yetki yükseltilemez.
func InstallDir() string {
	d, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		d = `C:\Program Files`
	}
	return filepath.Join(d, "Gecit Client")
}

func DefaultConfig() string { return filepath.Join(InstallDir(), "client.json") }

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

func RunAsService(path string, c *config.Config, opt engine.Options) (bool, error) {
	is, err := svc.IsWindowsService()
	if err != nil || !is {
		return false, nil
	}
	lp := LogPath(path)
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

func Start() error {
	m, s, err := open()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	defer s.Close()
	if err := s.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return err
	}
	return nil
}

func Stop() error {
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

// ApplyIfRunning, servis çalışıyorsa yeni ayarla yeniden başlatır.
func ApplyIfRunning() (bool, error) {
	if q, err := Query(); err != nil || q.State == NotInstalled || q.State == Stopped {
		return false, nil
	}
	m, s, err := open()
	if err != nil {
		return false, err
	}
	defer m.Disconnect()
	defer s.Close()
	if err := stopAndWait(s); err != nil {
		return false, err
	}
	return true, s.Start()
}

type State int

const (
	NotInstalled State = iota
	Stopped
	Running
)

type Info struct {
	State     State
	AutoStart bool
}

// Query servisin durumunu verir; kurulu olmaması hata değildir.
func Query() (Info, error) {
	m, err := connect()
	if err != nil {
		return Info{}, err
	}
	defer m.Disconnect()
	s, err := m.OpenService(serviceName)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return Info{}, nil
	} else if err != nil {
		return Info{}, err
	}
	defer s.Close()
	q, err := s.Query()
	if err != nil {
		return Info{}, err
	}
	i := Info{State: Running}
	if q.State == svc.Stopped {
		i.State = Stopped
	}
	t, err := startType(s)
	if err != nil {
		return Info{}, err
	}
	i.AutoStart = t == mgr.StartAutomatic
	return i, nil
}

// SetAutoStart, Windows açılışında bağlanmayı açar ya da kapatır.
func SetAutoStart(on bool) error {
	m, s, err := open()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	defer s.Close()
	t := uint32(mgr.StartManual)
	if on {
		t = mgr.StartAutomatic
	}
	// Yalnızca başlangıç türü değişir; diğer servis ayarlarına dokunulmaz.
	const keep = windows.SERVICE_NO_CHANGE
	if err := windows.ChangeServiceConfig(s.Handle, keep, t, keep, nil, nil, nil, nil, nil, nil, nil); err != nil {
		return fmt.Errorf("başlangıç ayarı değiştirilemedi: %w", err)
	}
	return nil
}

func startType(s *mgr.Service) (uint32, error) {
	n := uint32(1024)
	for {
		b := make([]byte, n)
		c := (*windows.QUERY_SERVICE_CONFIG)(unsafe.Pointer(&b[0]))
		err := windows.QueryServiceConfig(s.Handle, c, n, &n)
		if err == nil {
			return c.StartType, nil
		}
		if !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) || int(n) <= len(b) {
			return 0, err
		}
	}
}

// LogPath servisin günlük dosyasıdır.
func LogPath(cfg string) string { return filepath.Join(filepath.Dir(cfg), "client.log") }

const (
	clientExe = "gecit-client.exe"
	uiExe     = "gecit-ui.exe"
)

// Install, çalışan exe'nin klasöründeki programları Program Files'a kopyalar,
// Wintun'u hazırlar, servisi kurup başlatır. İlerleme progress ile bildirilir.
func Install(cfg string, progress func(string)) error {
	cfg, err := filepath.Abs(cfg)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	src, dir := filepath.Dir(exe), InstallDir()
	if _, err := os.Stat(filepath.Join(src, clientExe)); err != nil {
		return fmt.Errorf("%s bu programla aynı klasörde olmalı", clientExe)
	}
	m, err := connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// İndirme gerekirse eski servisi durdurmadan önce yapılsın.
	if err := ensureWintun(src, dir, progress); err != nil {
		return err
	}
	progress("Servis kuruluyor...")
	auto := uint32(mgr.StartAutomatic)
	if q, err := Query(); err == nil && q.State != NotInstalled && !q.AutoStart {
		auto = mgr.StartManual // güncellemede kullanıcının seçimini koru
	}
	if err := removeService(m); err != nil {
		return err
	}
	for _, n := range []string{clientExe, uiExe} {
		from := filepath.Join(src, n)
		if _, err := os.Stat(from); err != nil && n == uiExe {
			continue // yalnızca CLI ile kurulum
		}
		if err := copyFile(from, filepath.Join(dir, n)); err != nil {
			return fmt.Errorf("%s kopyalanamadı: %w", n, err)
		}
	}
	s, err := m.CreateService(serviceName, filepath.Join(dir, clientExe), mgr.Config{
		StartType: auto, DisplayName: "Geçit VPN Client",
		Dependencies: []string{"Nsi", "Tcpip"},
		// Kill switch filtreleri yalnızca bu servisin SID'ine izin verir.
		SidType: windows.SERVICE_SID_TYPE_UNRESTRICTED,
	}, "run", "-config", cfg)
	if err != nil {
		return fmt.Errorf("servis oluşturulamadı: %w", err)
	}
	defer s.Close()
	s.SetRecoveryActions([]mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: 2 * time.Second}}, 86400)
	s.SetRecoveryActionsOnNonCrashFailures(true)
	if err := makeShortcut(filepath.Join(dir, uiExe)); err != nil {
		progress(fmt.Sprintf("Uyarı: Başlat menüsü kısayolu oluşturulamadı: %v", err))
	}
	if err := s.Start(); err != nil {
		return fmt.Errorf("servis kuruldu ama başlatılamadı: %w", err)
	}
	return nil
}

// Uninstall servisi ve kısayolu kaldırır; ayar dosyası yerinde kalır.
func Uninstall() error {
	m, err := connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	if err := removeService(m); err != nil {
		return err
	}
	if p, err := shortcutPath(); err == nil {
		os.Remove(p)
	}
	return engine.Cleanup()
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
		// Çalışan bir exe'nin üzerine yazılamaz ama adı değiştirilebilir.
		os.Remove(dst + ".old")
		if os.Rename(dst, dst+".old") == nil {
			out, err = os.Create(dst)
		}
	}
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
