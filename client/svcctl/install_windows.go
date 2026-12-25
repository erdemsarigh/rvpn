package svcctl

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// Wintun'un lisansı DLL'in yalnızca resmî paketten alınmasını kolaylaştırdığı
// için depoya konmaz; sabit hash ile doğrulanarak indirilir.
const (
	wintunZip  = "wintun-0.14.1.zip"
	wintunURL  = "https://www.wintun.net/builds/" + wintunZip
	wintunHash = "07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51"
	wintunDLL  = "wintun/bin/amd64/wintun.dll"
)

// ensureWintun DLL'i kurulum klasörüne koyar. Kaynak sırası: daha önce kurulmuş
// DLL, programın yanındaki resmî zip (çevrimdışı kurulum), wintun.net.
func ensureWintun(src, dir string, progress func(string)) error {
	dst := filepath.Join(dir, "wintun.dll")
	if _, err := os.Stat(dst); err == nil {
		return nil // Program Files'a yalnızca yöneticiler yazabilir
	}
	b, err := os.ReadFile(filepath.Join(src, wintunZip))
	if err != nil {
		progress("Wintun sürücüsü indiriliyor (wintun.net)...")
		if b, err = download(wintunURL); err != nil {
			return fmt.Errorf("Wintun indirilemedi: %w\n%s dosyasını elle indirip programın yanına koyabilirsiniz", err, wintunURL)
		}
	}
	dll, err := extractWintun(b, wintunHash)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, dll, 0o644)
}

func extractWintun(b []byte, want string) ([]byte, error) {
	if h := sha256.Sum256(b); hex.EncodeToString(h[:]) != want {
		return nil, errors.New("Wintun paketi doğrulanamadı (SHA-256 uyuşmuyor); kurulum durduruldu")
	}
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil, err
	}
	f, err := z.Open(wintunDLL)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

func download(url string) ([]byte, error) {
	c := http.Client{Timeout: 60 * time.Second}
	r, err := c.Get(url)
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK {
		return nil, errors.New(r.Status)
	}
	return io.ReadAll(io.LimitReader(r.Body, 20<<20))
}

func shortcutPath() (string, error) {
	d, err := windows.KnownFolderPath(windows.FOLDERID_CommonPrograms, 0)
	return filepath.Join(d, "Gecit VPN.lnk"), err
}

func makeShortcut(target string) error {
	if _, err := os.Stat(target); err != nil {
		return nil
	}
	lnk, err := shortcutPath()
	if err != nil {
		return err
	}
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	c := exec.Command(filepath.Join(sys, "WindowsPowerShell", "v1.0", "powershell.exe"), "-NoProfile", "-NonInteractive", "-Command",
		"$ErrorActionPreference='Stop'; $s=(New-Object -ComObject WScript.Shell).CreateShortcut("+q(lnk)+"); $s.TargetPath="+q(target)+"; $s.Save()")
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
