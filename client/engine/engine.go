// Package engine, tüneli kurar ve yönetir. İşletim sistemine özgü her şey
// platform arayüzünün arkasındadır; yeni bir platform eklemek için yalnızca
// platform_<os>.go yazmak yeterlidir.
package engine

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun"

	"gecit/client/config"
	"gecit/client/dnsproxy"
)

type platform interface {
	// bindUnderlay, şifreli UDP trafiğinin tünele geri girmesini engeller.
	bindUnderlay(dev *device.Device, full bool) error
	// enableKillSwitch, tünel dışı trafiği keser.
	enableKillSwitch(dns []netip.Addr) error
	// configure adresi, MTU'yu ve rotaları ayarlar.
	configure(cfg *config.Config, r config.Rules) error
	// setDNS sistemi vekile yönlendirir: full ise tüm adlar, değilse yalnızca domains.
	setDNS(server netip.Addr, r config.Rules, killSwitch bool) error
	addRoute(p netip.Prefix) error
	close()
}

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

type Options struct {
	StatusFile string
	Verbose    bool
	// Service, Windows servisi olarak çalışıldığını belirtir. Kill switch
	// filtreleri servis kimliğine (service SID) bağlıdır.
	Service bool
}

// Cleanup önceki, düzgün kapanmamış bir çalışmadan kalan sistem ayarlarını siler.
func Cleanup() error { return cleanupSystem() }

func hexKey(s string) string {
	b, _ := base64.StdEncoding.DecodeString(s) // Validate'te denetlendi
	return hex.EncodeToString(b)
}

func Run(ctx context.Context, cfg *config.Config, opt Options) error {
	rules, err := cfg.Rules()
	if err != nil {
		return err
	}
	if err := cleanupSystem(); err != nil {
		log.Printf("Uyarı: eski ayarlar temizlenemedi: %v", err)
	}
	endpoint, err := resolve(ctx, cfg.Server.Endpoint)
	if err != nil {
		return err
	}

	t, err := tun.CreateTUN(ifaceName, cfg.MTU)
	if err != nil {
		return fmt.Errorf("sanal ağ kartı oluşturulamadı (%s): %w", tunHint, err)
	}
	level := device.LogLevelError
	if opt.Verbose {
		level = device.LogLevelVerbose
	}
	dev := device.NewDevice(t, conn.NewDefaultBind(), device.NewLogger(level, "[wg] "))
	defer dev.Close()
	plat, err := newPlatform(t)
	if err != nil {
		return err
	}
	defer plat.close()

	// allowed_ip=0.0.0.0/0: neyin tünele gireceğine işletim sisteminin rota
	// tablosu karar verir, böylece alan adı kuralları çalışırken rota eklenebilir.
	uapi := fmt.Sprintf("private_key=%s\nreplace_peers=true\npublic_key=%s\npreshared_key=%s\nendpoint=%s\npersistent_keepalive_interval=25\nreplace_allowed_ips=true\nallowed_ip=0.0.0.0/0\n",
		hexKey(cfg.PrivateKey), hexKey(cfg.Server.PublicKey), hexKey(cfg.Server.PresharedKey), endpoint)
	if err := dev.IpcSet(uapi); err != nil {
		return fmt.Errorf("WireGuard ayarı: %w", err)
	}

	kill := rules.Full && cfg.Routing.KillSwitch
	if kill && killSwitchNeedsService && !opt.Service {
		log.Print("UYARI: kill switch yalnızca servis olarak çalışırken etkin olur; bu oturumda kapalı")
		kill = false
	}
	if kill {
		// Rotalardan önce: kurulum sırasında da sızıntı olmasın.
		if err := plat.enableKillSwitch([]netip.Addr{cfg.Address, cfg.DNS}); err != nil {
			return fmt.Errorf("kill switch etkinleştirilemedi: %w", err)
		}
	}
	if err := dev.Up(); err != nil {
		return err
	}
	if err := plat.bindUnderlay(dev, rules.Full); err != nil {
		return fmt.Errorf("fiziksel ağa bağlanılamadı: %w", err)
	}
	if err := plat.configure(cfg, rules); err != nil {
		return err
	}

	dr := &domainRoutes{plat: plat, seen: map[netip.Addr]bool{}}
	if rules.Full || len(rules.Domains) > 0 {
		px := &dnsproxy.Proxy{Upstream: netip.AddrPortFrom(cfg.DNS, 53).String(), Domains: rules.Domains, OnAddrs: dr.add}
		if err := retry(ctx, 10*time.Second, func() error {
			return px.Start(netip.AddrPortFrom(cfg.Address, 53).String())
		}); err != nil {
			return fmt.Errorf("DNS vekili başlatılamadı: %w", err)
		}
		defer px.Close()
		if err := plat.setDNS(cfg.Address, rules, kill); err != nil {
			return fmt.Errorf("DNS ayarlanamadı: %w", err)
		}
	}
	log.Printf("Tünel hazır: %s -> %s, mod=%s, %d rota, %d alan adı, kill switch=%v",
		cfg.Address, endpoint, cfg.Routing.Mode, len(rules.Prefixes), len(rules.Domains), kill)

	st := Status{Mode: cfg.Routing.Mode, Endpoint: endpoint.String(), Address: cfg.Address.String(), KillSwitch: kill}
	if opt.StatusFile != "" {
		defer os.Remove(opt.StatusFile)
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	connected := false
	for {
		readStats(dev, &st)
		st.DomainRoutes = dr.count()
		if up := time.Since(st.LastHandshake) < 3*time.Minute; up != connected {
			connected = up
			log.Printf("Server bağlantısı: %v", map[bool]string{true: "kuruldu", false: "koptu, yeniden deneniyor"}[up])
		}
		if opt.StatusFile != "" {
			st.Updated = time.Now()
			if b, err := json.MarshalIndent(st, "", "  "); err == nil {
				os.WriteFile(opt.StatusFile, b, 0o644)
			}
		}
		select {
		case <-ctx.Done():
			log.Print("Tünel kapatılıyor")
			return nil
		case <-dev.Wait():
			return fmt.Errorf("sanal ağ kartı beklenmedik şekilde kapandı")
		case <-tick.C:
		}
	}
}

// domainRoutes, DNS yanıtlarından öğrenilen IP'lere tünel rotası ekler.
// Uzun süren bağlantılar kopmasın diye rotalar oturum boyunca tutulur.
type domainRoutes struct {
	mu   sync.Mutex
	plat platform
	seen map[netip.Addr]bool
}

func (d *domainRoutes) add(ips []netip.Addr) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, ip := range ips {
		if d.seen[ip] {
			continue
		}
		if err := d.plat.addRoute(netip.PrefixFrom(ip, 32)); err != nil {
			log.Printf("Rota eklenemedi %s: %v", ip, err)
			continue
		}
		d.seen[ip] = true
	}
}

func (d *domainRoutes) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.seen)
}

// resolve server adını çözer; açılışta ağ henüz hazır olmayabileceği için bekler.
func resolve(ctx context.Context, hostport string) (netip.AddrPort, error) {
	host, portS, err := net.SplitHostPort(hostport)
	if err != nil {
		return netip.AddrPort{}, err
	}
	port, err := strconv.ParseUint(portS, 10, 16)
	if err != nil {
		return netip.AddrPort{}, err
	}
	for wait := time.Second; ; wait = min(wait*2, 30*time.Second) {
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err == nil && len(ips) > 0 {
			best := ips[0].Unmap()
			for _, ip := range ips {
				if ip.Unmap().Is4() {
					best = ip.Unmap()
					break
				}
			}
			return netip.AddrPortFrom(best, uint16(port)), nil
		}
		log.Printf("%s çözülemedi, %v sonra tekrar: %v", host, wait, err)
		select {
		case <-ctx.Done():
			return netip.AddrPort{}, ctx.Err()
		case <-time.After(wait):
		}
	}
}

func retry(ctx context.Context, limit time.Duration, f func() error) error {
	end := time.Now().Add(limit)
	for {
		err := f()
		if err == nil || time.Now().After(end) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func readStats(dev *device.Device, st *Status) {
	raw, err := dev.IpcGet()
	if err != nil {
		return
	}
	sc := bufio.NewScanner(strings.NewReader(raw))
	for sc.Scan() {
		k, v, _ := strings.Cut(sc.Text(), "=")
		n, _ := strconv.ParseUint(v, 10, 64)
		switch k {
		case "last_handshake_time_sec":
			if n > 0 {
				st.LastHandshake = time.Unix(int64(n), 0)
			}
		case "rx_bytes":
			st.RX = n
		case "tx_bytes":
			st.TX = n
		}
	}
}
