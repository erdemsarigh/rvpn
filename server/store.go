package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"golang.org/x/crypto/curve25519"
)

// Client, server'a kayıtlı bir istemcidir. Özel anahtarı burada tutulmaz.
type Client struct {
	Name         string     `json:"name"`
	PublicKey    string     `json:"public_key"`
	PresharedKey string     `json:"preshared_key"`
	Address      netip.Addr `json:"address"`
	CreatedAt    time.Time  `json:"created_at"`
}

type Store struct {
	PrivateKey string       `json:"private_key"`
	Endpoint   string       `json:"endpoint"` // istemcilerin bağlanacağı host (portsuz)
	Port       uint16       `json:"port"`
	Subnet     netip.Prefix `json:"subnet"`
	DNS        []string     `json:"dns"`       // server'ın sorguları ileteceği DNS'ler (ip:port)
	AllowLAN   bool         `json:"allow_lan"` // istemciler server'ın özel ağına erişebilir mi
	MTU        int          `json:"mtu"`
	Clients    []Client     `json:"clients"`
}

var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$`)

func newKey() (string, error) {
	var k [32]byte
	if _, err := rand.Read(k[:]); err != nil {
		return "", err
	}
	k[0] &= 248
	k[31] = (k[31] & 127) | 64
	return base64.StdEncoding.EncodeToString(k[:]), nil
}

func newPSK() (string, error) {
	var k [32]byte
	if _, err := rand.Read(k[:]); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(k[:]), nil
}

func publicKey(priv string) (string, error) {
	b, err := decodeKey(priv)
	if err != nil {
		return "", err
	}
	p, err := curve25519.X25519(b, curve25519.Basepoint)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(p), nil
}

func decodeKey(s string) ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b) != 32 {
		return nil, errors.New("geçersiz anahtar")
	}
	return b, nil
}

func hexKey(s string) (string, error) {
	b, err := decodeKey(s)
	return hex.EncodeToString(b), err
}

// ServerIP tünel içindeki server adresidir (alt ağın ilk adresi).
func (s *Store) ServerIP() netip.Addr { return s.Subnet.Masked().Addr().Next() }

func (s *Store) validate() error {
	if _, err := decodeKey(s.PrivateKey); err != nil {
		return err
	}
	if !s.Subnet.Addr().Is4() || s.Subnet.Bits() > 29 || s.Subnet.Bits() < 16 {
		return errors.New("subnet /16 ile /29 arasında bir IPv4 ağı olmalı")
	}
	if s.Port == 0 || s.Endpoint == "" {
		return errors.New("port ve endpoint zorunlu")
	}
	if s.MTU < 1280 || s.MTU > 1420 {
		return errors.New("mtu 1280-1420 arasında olmalı")
	}
	if len(s.DNS) == 0 {
		return errors.New("en az bir DNS sunucusu gerekli")
	}
	for _, d := range s.DNS {
		if _, err := netip.ParseAddrPort(d); err != nil {
			return fmt.Errorf("geçersiz DNS %q", d)
		}
	}
	names, addrs := map[string]bool{}, map[netip.Addr]bool{s.ServerIP(): true}
	for _, c := range s.Clients {
		if names[c.Name] || addrs[c.Address] || !s.Subnet.Contains(c.Address) {
			return fmt.Errorf("istemci %q: çakışan isim/adres ya da ağ dışı adres", c.Name)
		}
		names[c.Name], addrs[c.Address] = true, true
		if _, err := decodeKey(c.PublicKey); err != nil {
			return fmt.Errorf("istemci %q: %w", c.Name, err)
		}
		if _, err := decodeKey(c.PresharedKey); err != nil {
			return fmt.Errorf("istemci %q: %w", c.Name, err)
		}
	}
	return nil
}

func (s *Store) nextAddress() (netip.Addr, error) {
	used := map[netip.Addr]bool{s.ServerIP(): true}
	for _, c := range s.Clients {
		used[c.Address] = true
	}
	for a := s.ServerIP().Next(); s.Subnet.Contains(a); a = a.Next() {
		if !s.Subnet.Contains(a.Next()) { // yayın adresi
			break
		}
		if !used[a] {
			return a, nil
		}
	}
	return netip.Addr{}, errors.New("alt ağda boş adres kalmadı")
}

func loadStore(path string) (*Store, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	s := &Store{}
	if err := json.Unmarshal(b, s); err != nil {
		return nil, fmt.Errorf("%s okunamadı: %w", path, err)
	}
	return s, s.validate()
}

func (s *Store) save(path string) error {
	if err := s.validate(); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeSecret(path, append(b, '\n'))
}

// writeSecret dosyayı yalnızca yönetici okuyabilecek şekilde ve atomik yazar.
func writeSecret(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*") // 0600
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := restrictFile(tmp); err != nil {
		f.Close()
		return fmt.Errorf("dosya izinleri kısıtlanamadı: %w", err)
	}
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
