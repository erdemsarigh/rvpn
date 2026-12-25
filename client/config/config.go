// Package config, istemci ayarını ve yönlendirme kurallarını platformdan
// bağımsız olarak tanımlar.
package config

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/idna"
)

const (
	Full  = "full"  // tüm trafik tünele girer (bypass hariç)
	Split = "split" // yalnızca include listesi tünele girer
)

type Server struct {
	Endpoint     string `json:"endpoint"`
	PublicKey    string `json:"public_key"`
	PresharedKey string `json:"preshared_key"`
}

type Routing struct {
	Mode       string   `json:"mode"`
	Include    []string `json:"include"`     // split: IP, CIDR ya da alan adı
	Bypass     []string `json:"bypass"`      // full: tünel dışında kalacak IP/CIDR
	KillSwitch bool     `json:"kill_switch"` // full: tünel yoksa trafik de yok
}

type Config struct {
	Name       string     `json:"name"`
	PrivateKey string     `json:"private_key"`
	Address    netip.Addr `json:"address"`
	DNS        netip.Addr `json:"dns"`
	MTU        int        `json:"mtu"`
	Server     Server     `json:"server"`
	Routing    Routing    `json:"routing"`
}

// Rules, metin kuralların ayrıştırılmış hâlidir.
type Rules struct {
	Full     bool
	Prefixes []netip.Prefix // tünele yönlenecek IPv4 ağları (tünel DNS'i dahil)
	Domains  []string       // tünele yönlenecek alan adları (alt alanlarıyla)
}

var domainRe = regexp.MustCompile(`^([a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?\.)+[a-z0-9-]{2,63}$`)

// ParseTarget tek bir kuralı IP ağı ya da alan adı olarak çözer.
func ParseTarget(s string) (netip.Prefix, string, error) {
	s = strings.TrimSpace(s)
	if a, err := netip.ParseAddr(s); err == nil {
		s = netip.PrefixFrom(a, a.BitLen()).String()
	}
	if p, err := netip.ParsePrefix(s); err == nil {
		if !p.Addr().Is4() {
			return netip.Prefix{}, "", fmt.Errorf("%s: tünel şimdilik yalnızca IPv4 taşıyor", s)
		}
		if p.Bits() == 0 {
			return netip.Prefix{}, "", errors.New("tüm trafik için 0.0.0.0/0 yerine full modunu kullanın")
		}
		return p.Masked(), "", nil
	}
	d := strings.TrimSuffix(strings.TrimPrefix(s, "*."), ".")
	d, err := idna.Lookup.ToASCII(d)
	if err != nil || len(d) > 253 || !domainRe.MatchString(d) || strings.Trim(d, "0123456789.") == "" {
		return netip.Prefix{}, "", fmt.Errorf("geçersiz IP, ağ ya da alan adı: %q", s)
	}
	return netip.Prefix{}, d, nil
}

// Normalize kuralı listelerde saklanan tek biçime getirir.
func Normalize(s string) (string, error) {
	p, d, err := ParseTarget(s)
	if d != "" || err != nil {
		return d, err
	}
	return strings.TrimSuffix(p.String(), "/32"), nil
}

func indexOf(list []string, n string) int {
	return slices.IndexFunc(list, func(x string) bool { m, _ := Normalize(x); return m == n })
}

// Add kuralı listeye ekler; zaten varsa listeyi değiştirmez.
func Add(list []string, target string) ([]string, error) {
	n, err := Normalize(target)
	if err != nil || indexOf(list, n) >= 0 {
		return list, err
	}
	return append(slices.Clone(list), n), nil
}

// Remove kuralı listeden çıkarır.
func Remove(list []string, target string) ([]string, error) {
	n, err := Normalize(target)
	if err != nil {
		return list, err
	}
	i := indexOf(list, n)
	if i < 0 {
		return list, fmt.Errorf("listede yok: %s", n)
	}
	return slices.Delete(slices.Clone(list), i, i+1), nil
}

func (c *Config) Rules() (Rules, error) {
	r := Rules{Full: c.Routing.Mode == Full}
	dns := netip.PrefixFrom(c.DNS, 32)
	if r.Full {
		var holes []netip.Prefix
		for _, s := range c.Routing.Bypass {
			p, d, err := ParseTarget(s)
			if err != nil {
				return r, err
			}
			if d != "" {
				return r, fmt.Errorf("bypass listesi alan adı kabul etmiyor: %s", d)
			}
			holes = append(holes, p)
		}
		r.Prefixes = Subtract(netip.MustParsePrefix("0.0.0.0/0"), holes)
		if slices.ContainsFunc(holes, func(h netip.Prefix) bool { return h.Contains(c.DNS) }) {
			r.Prefixes = append(r.Prefixes, dns) // tünelin DNS'i her zaman tünelden
		}
		return r, nil
	}
	r.Prefixes = append(r.Prefixes, dns)
	for _, s := range c.Routing.Include {
		p, d, err := ParseTarget(s)
		if err != nil {
			return r, err
		}
		if d != "" {
			if !slices.Contains(r.Domains, d) {
				r.Domains = append(r.Domains, d)
			}
		} else if !slices.Contains(r.Prefixes, p) {
			r.Prefixes = append(r.Prefixes, p)
		}
	}
	return r, nil
}

// Subtract, whole ağından holes ağlarını çıkarıp kalanı en az sayıda CIDR ile verir.
func Subtract(whole netip.Prefix, holes []netip.Prefix) []netip.Prefix {
	hit := false
	for _, h := range holes {
		if h.Bits() <= whole.Bits() && h.Contains(whole.Addr()) {
			return nil
		}
		hit = hit || whole.Overlaps(h)
	}
	if !hit {
		return []netip.Prefix{whole}
	}
	bits := whole.Bits() + 1
	lo := netip.PrefixFrom(whole.Addr(), bits)
	b := whole.Addr().As4()
	b[(bits-1)/8] |= 1 << (7 - (bits-1)%8)
	hi := netip.PrefixFrom(netip.AddrFrom4(b), bits)
	return append(Subtract(lo, holes), Subtract(hi, holes)...)
}

func checkKey(s string) error {
	if b, err := base64.StdEncoding.DecodeString(s); err != nil || len(b) != 32 {
		return errors.New("geçersiz anahtar")
	}
	return nil
}

func (c *Config) Validate() error {
	for _, k := range []string{c.PrivateKey, c.Server.PublicKey, c.Server.PresharedKey} {
		if err := checkKey(k); err != nil {
			return err
		}
	}
	if !c.Address.Is4() || !c.DNS.Is4() {
		return errors.New("address ve dns IPv4 olmalı")
	}
	if c.MTU < 1280 || c.MTU > 1420 {
		return errors.New("mtu 1280-1420 arasında olmalı")
	}
	if h, p, err := net.SplitHostPort(c.Server.Endpoint); err != nil || h == "" || p == "" {
		return errors.New("server.endpoint host:port biçiminde olmalı")
	}
	switch c.Routing.Mode {
	case Full:
		if c.Routing.KillSwitch && len(c.Routing.Bypass) > 0 {
			return errors.New("kill switch tünel dışı tüm trafiği keser, tünel dışında kalacak ağlarla (bypass) birlikte kullanılamaz; önce birini kapatın")
		}
	case Split: // kill_switch split modunda dikkate alınmaz
	default:
		return errors.New("routing.mode full ya da split olmalı")
	}
	_, err := c.Rules()
	return err
}

func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c := &Config{}
	if err := json.Unmarshal(b, c); err != nil {
		return nil, fmt.Errorf("%s okunamadı: %w", path, err)
	}
	return c, c.Validate()
}

func (c *Config) Save(path string) error {
	if err := c.Validate(); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := restrictFile(tmp); err != nil { // özel anahtar yazılmadan önce kısıtla
		f.Close()
		return fmt.Errorf("dosya izinleri kısıtlanamadı: %w", err)
	}
	_, err = f.Write(append(b, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
