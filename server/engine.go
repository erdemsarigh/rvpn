package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
)

// PeerStatus, çalışan server'ın server-status.json dosyasına yazdığı özet.
type PeerStatus struct {
	LastHandshake time.Time `json:"last_handshake"`
	RX            uint64    `json:"rx"`
	TX            uint64    `json:"tx"`
}

func statusPath(cfg string) string { return filepath.Join(filepath.Dir(cfg), "server-status.json") }

func peerSet(b *strings.Builder, c Client) error {
	pub, err := hexKey(c.PublicKey)
	if err != nil {
		return err
	}
	psk, err := hexKey(c.PresharedKey)
	if err != nil {
		return err
	}
	fmt.Fprintf(b, "public_key=%s\npreshared_key=%s\nreplace_allowed_ips=true\nallowed_ip=%s\n",
		pub, psk, netip.PrefixFrom(c.Address, 32))
	return nil
}

func runServer(ctx context.Context, path string, verbose bool) error {
	s, err := loadStore(path)
	if err != nil {
		return err
	}
	t, err := newNATTun(s)
	if err != nil {
		return err
	}
	level := device.LogLevelError
	if verbose {
		level = device.LogLevelVerbose
	}
	dev := device.NewDevice(t, conn.NewDefaultBind(), device.NewLogger(level, "[wg] "))
	defer dev.Close()

	priv, err := hexKey(s.PrivateKey)
	if err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "private_key=%s\nlisten_port=%d\nreplace_peers=true\n", priv, s.Port)
	for _, c := range s.Clients {
		if err := peerSet(&b, c); err != nil {
			return err
		}
	}
	if err := dev.IpcSet(b.String()); err != nil {
		return fmt.Errorf("WireGuard ayarı: %w", err)
	}
	if err := dev.Up(); err != nil {
		return fmt.Errorf("UDP %d açılamadı: %w", s.Port, err)
	}
	log.Printf("Geçit server çalışıyor: udp/%d, tünel %s, %d istemci, LAN erişimi: %v", s.Port, s.Subnet, len(s.Clients), s.AllowLAN)

	mod := modTime(path)
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	defer os.Remove(statusPath(path))
	for n := 0; ; n++ {
		if n%5 == 0 {
			writeStatus(dev, s, statusPath(path))
		}
		select {
		case <-ctx.Done():
			log.Print("Kapatılıyor")
			return nil
		case <-dev.Wait():
			return fmt.Errorf("WireGuard aygıtı beklenmedik şekilde kapandı")
		case <-tick.C:
		}
		// add-client / remove-client yeniden başlatma gerektirmesin.
		if m := modTime(path); !m.Equal(mod) {
			next, err := loadStore(path)
			if err != nil {
				log.Printf("Yeni ayar okunamadı, eskisiyle devam: %v", err)
				continue
			}
			mod = m
			if err := applyClients(dev, s, next); err != nil {
				log.Printf("İstemciler güncellenemedi: %v", err)
				continue
			}
			s.Clients = next.Clients
		}
	}
}

func applyClients(dev *device.Device, old, next *Store) error {
	was, now := map[string]Client{}, map[string]Client{}
	for _, c := range old.Clients {
		was[c.PublicKey] = c
	}
	for _, c := range next.Clients {
		now[c.PublicKey] = c
	}
	var b strings.Builder
	for k, c := range was {
		if _, ok := now[k]; !ok {
			pub, err := hexKey(k)
			if err != nil {
				return err
			}
			fmt.Fprintf(&b, "public_key=%s\nremove=true\n", pub)
			log.Printf("İstemci kaldırıldı: %s", c.Name)
		}
	}
	for k, c := range now {
		if o, ok := was[k]; !ok || o.Address != c.Address || o.PresharedKey != c.PresharedKey {
			if err := peerSet(&b, c); err != nil {
				return err
			}
			log.Printf("İstemci eklendi: %s (%s)", c.Name, c.Address)
		}
	}
	if b.Len() == 0 {
		return nil
	}
	return dev.IpcSet(b.String())
}

func modTime(p string) time.Time {
	if fi, err := os.Stat(p); err == nil {
		return fi.ModTime()
	}
	return time.Time{}
}

func writeStatus(dev *device.Device, s *Store, path string) {
	raw, err := dev.IpcGet()
	if err != nil {
		return
	}
	byKey := map[string]string{}
	for _, c := range s.Clients {
		if h, err := hexKey(c.PublicKey); err == nil {
			byKey[h] = c.Name
		}
	}
	out := map[string]*PeerStatus{}
	cur := &PeerStatus{}
	sc := bufio.NewScanner(strings.NewReader(raw))
	for sc.Scan() {
		k, v, _ := strings.Cut(sc.Text(), "=")
		n, _ := strconv.ParseUint(v, 10, 64)
		switch k {
		case "public_key":
			cur = &PeerStatus{}
			out[byKey[v]] = cur
		case "last_handshake_time_sec":
			if n > 0 {
				cur.LastHandshake = time.Unix(int64(n), 0)
			}
		case "rx_bytes":
			cur.RX = n
		case "tx_bytes":
			cur.TX = n
		}
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	if err := writeSecret(path, b); err != nil {
		log.Printf("Durum yazılamadı: %v", err)
	}
}
