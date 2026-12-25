// Package status, çalışan servisin yazdığı durum dosyasını tanımlar.
// CLI ve arayüz bağlantıyı buradan izler.
package status

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

type Status struct {
	Updated       time.Time `json:"updated"`
	Mode          string    `json:"mode"`
	Endpoint      string    `json:"endpoint"`
	Address       string    `json:"address"`
	KillSwitch    bool      `json:"kill_switch"`
	LastHandshake time.Time `json:"last_handshake"`
	RX            uint64    `json:"rx"`
	TX            uint64    `json:"tx"`
	DomainRoutes  int       `json:"domain_routes"`
}

// Path, ayar dosyasının yanındaki durum dosyasıdır.
func Path(cfg string) string { return filepath.Join(filepath.Dir(cfg), "client-status.json") }

// Read güncel durumu okur; motor çalışmıyorsa ya da dosya bayatsa ok=false döner.
func Read(cfg string) (s Status, ok bool) {
	b, err := os.ReadFile(Path(cfg))
	if err != nil || json.Unmarshal(b, &s) != nil {
		return Status{}, false
	}
	return s, time.Since(s.Updated) < 15*time.Second
}

// Connected, server ile yakın zamanda el sıkışılıp sıkışılmadığını söyler.
func (s Status) Connected() bool { return time.Since(s.LastHandshake) < 3*time.Minute }
