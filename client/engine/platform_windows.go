package engine

import (
	"errors"
	"fmt"
	"log"
	"net/netip"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun"

	"gecit/client/config"
	"gecit/client/internal/thirdparty/firewall"
	"gecit/client/internal/thirdparty/winipcfg"
)

const (
	ifaceName              = "Gecit"
	tunHint                = "yönetici yetkisi ve exe'nin yanında wintun.dll gerekli"
	killSwitchNeedsService = true
	nrptComment            = "Gecit VPN"
)

func init() {
	tun.WintunTunnelType = "Gecit"
	// Sabit GUID: Windows her açılışta yeni bir ağ profili oluşturmasın.
	tun.WintunStaticRequestedGUID = &windows.GUID{Data1: 0x6b1f2c04, Data2: 0x93d7, Data3: 0x4e5a, Data4: [8]byte{0xa8, 0x21, 0x5d, 0x0e, 0x7c, 0x3b, 0x94, 0x16}}
}

type winPlatform struct {
	luid      winipcfg.LUID
	callbacks []winipcfg.ChangeCallback
	nrpt      bool
}

func newPlatform(t tun.Device) (platform, error) {
	nt, ok := t.(*tun.NativeTun)
	if !ok {
		return nil, errors.New("beklenmeyen TUN türü")
	}
	return &winPlatform{luid: winipcfg.LUID(nt.LUID())}, nil
}

// bindUnderlay UDP soketini fiziksel varsayılan karta bağlar ve Wi-Fi/kablo
// geçişlerinde günceller. Böylece 0.0.0.0/0 tünele giderken döngü oluşmaz.
func (p *winPlatform) bindUnderlay(dev *device.Device, full bool) error {
	b, ok := dev.Bind().(conn.BindSocketToInterface)
	if !ok {
		return errors.New("soket karta bağlanamıyor")
	}
	var mu sync.Mutex
	last := map[winipcfg.AddressFamily]uint32{windows.AF_INET: ^uint32(0), windows.AF_INET6: ^uint32(0)}
	update := func(f winipcfg.AddressFamily) error {
		mu.Lock()
		defer mu.Unlock()
		idx, err := p.defaultInterface(f)
		if err != nil {
			return err
		}
		if idx == last[f] {
			return nil
		}
		// Varsayılan ağ yoksa ve full moddaysak paketler tünele dönmesin.
		blackhole := full && idx == 0
		if f == windows.AF_INET {
			err = b.BindSocketToInterface4(idx, blackhole)
		} else {
			err = b.BindSocketToInterface6(idx, blackhole)
		}
		if err == nil {
			last[f] = idx
		}
		return err
	}
	if err := update(windows.AF_INET); err != nil {
		return err
	}
	if err := update(windows.AF_INET6); err != nil {
		log.Printf("IPv6 soketi bağlanamadı (IPv6 kapalı olabilir): %v", err)
	}
	both := func() {
		if err := update(windows.AF_INET); err != nil {
			log.Printf("Ağ değişikliği uygulanamadı: %v", err)
		}
		update(windows.AF_INET6)
	}
	cr, err := winipcfg.RegisterRouteChangeCallback(func(_ winipcfg.MibNotificationType, r *winipcfg.MibIPforwardRow2) {
		if r != nil && r.DestinationPrefix.PrefixLength == 0 {
			both()
		}
	})
	if err != nil {
		return err
	}
	p.callbacks = append(p.callbacks, cr)
	ci, err := winipcfg.RegisterInterfaceChangeCallback(func(t winipcfg.MibNotificationType, _ *winipcfg.MibIPInterfaceRow) {
		if t == winipcfg.MibParameterNotification {
			both()
		}
	})
	if err != nil {
		return err
	}
	p.callbacks = append(p.callbacks, ci)
	return nil
}

func (p *winPlatform) defaultInterface(f winipcfg.AddressFamily) (uint32, error) {
	rows, err := winipcfg.GetIPForwardTable2(f)
	if err != nil {
		return 0, err
	}
	best, index := ^uint64(0), uint32(0)
	for i := range rows {
		r := &rows[i]
		if r.DestinationPrefix.PrefixLength != 0 || r.InterfaceLUID == p.luid {
			continue
		}
		ifr, err := r.InterfaceLUID.Interface()
		if err != nil || ifr.OperStatus != winipcfg.IfOperStatusUp {
			continue
		}
		ipif, err := r.InterfaceLUID.IPInterface(f)
		if err != nil {
			continue
		}
		if m := uint64(r.Metric) + uint64(ipif.Metric); m < best {
			best, index = m, r.InterfaceIndex
		}
	}
	return index, nil
}

func (p *winPlatform) enableKillSwitch(dns []netip.Addr) error {
	return firewall.EnableFirewall(uint64(p.luid), false, dns)
}

func (p *winPlatform) configure(cfg *config.Config, r config.Rules) error {
	// Kart oluşturulduktan hemen sonra IP yığını hazır olmayabilir.
	end := time.Now().Add(15 * time.Second)
	for {
		err := p.configureOnce(cfg, r)
		if err == nil || !errors.Is(err, windows.ERROR_NOT_FOUND) || time.Now().After(end) {
			return err
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func (p *winPlatform) configureOnce(cfg *config.Config, r config.Rules) error {
	routes := make([]*winipcfg.RouteData, 0, len(r.Prefixes))
	for _, x := range r.Prefixes {
		routes = append(routes, &winipcfg.RouteData{Destination: x, NextHop: netip.IPv4Unspecified()})
	}
	if err := p.luid.SetIPAddressesForFamily(windows.AF_INET, []netip.Prefix{netip.PrefixFrom(cfg.Address, 32)}); err != nil {
		return fmt.Errorf("adres ayarlanamadı: %w", err)
	}
	if err := p.luid.SetRoutesForFamily(windows.AF_INET, routes); err != nil {
		return fmt.Errorf("rotalar ayarlanamadı: %w", err)
	}
	if err := p.tuneInterface(windows.AF_INET, cfg.MTU, r.Full); err != nil {
		return fmt.Errorf("MTU/metrik ayarlanamadı: %w", err)
	}
	if r.Full {
		// Tünel IPv4 taşıyor; IPv6'yı da tünele çekip orada düşürerek sızıntıyı
		// önle. IPv6 sistemde kapalıysa sızacak bir şey de yoktur.
		err := p.luid.SetRoutesForFamily(windows.AF_INET6, []*winipcfg.RouteData{{Destination: netip.MustParsePrefix("::/0"), NextHop: netip.IPv6Unspecified()}})
		if err == nil {
			err = p.tuneInterface(windows.AF_INET6, cfg.MTU, true)
		}
		if err != nil {
			log.Printf("UYARI: IPv6 tünele yönlendirilemedi (IPv6 kapalıysa sorun değil): %v", err)
		}
	}
	return nil
}

func (p *winPlatform) tuneInterface(f winipcfg.AddressFamily, mtu int, full bool) error {
	i, err := p.luid.IPInterface(f)
	if err != nil {
		return err
	}
	i.RouterDiscoveryBehavior = winipcfg.RouterDiscoveryDisabled
	i.DadTransmits = 0
	i.ManagedAddressConfigurationSupported = false
	i.OtherStatefulConfigurationSupported = false
	i.NLMTU = uint32(mtu)
	if full {
		i.UseAutomaticMetric = false
		i.Metric = 0
	}
	return i.Set()
}

func (p *winPlatform) addRoute(x netip.Prefix) error {
	err := p.luid.AddRoute(x, netip.IPv4Unspecified(), 0)
	if errors.Is(err, windows.ERROR_OBJECT_ALREADY_EXISTS) {
		return nil
	}
	return err
}

func (p *winPlatform) setDNS(server netip.Addr, r config.Rules, killSwitch bool) error {
	var ns []string
	if r.Full {
		if err := p.luid.SetDNS(windows.AF_INET, []netip.Addr{server}, nil); err != nil {
			return err
		}
		if killSwitch {
			flushDNS()
			return nil // diğer kartlardan DNS zaten engelli
		}
		// Windows sorguları tüm kartlara paralel gönderebilir; "." kuralı bunu önler.
		ns = []string{"."}
	} else {
		for _, d := range r.Domains {
			ns = append(ns, d, "."+d)
		}
	}
	p.nrpt = true
	// Alan adları config'te katı bir desenle doğrulanır; tırnak içeremez.
	err := powershell(fmt.Sprintf("Add-DnsClientNrptRule -Namespace @('%s') -NameServers '%s' -Comment '%s'",
		strings.Join(ns, "','"), server, nrptComment))
	flushDNS()
	return err
}

func (p *winPlatform) close() {
	for _, c := range p.callbacks {
		c.Unregister()
	}
	if p.nrpt {
		if err := cleanupSystem(); err != nil {
			log.Printf("DNS kuralları silinemedi: %v", err)
		}
	}
	for _, f := range []winipcfg.AddressFamily{windows.AF_INET, windows.AF_INET6} {
		p.luid.FlushRoutes(f)
		p.luid.FlushIPAddresses(f)
		p.luid.FlushDNS(f)
	}
	firewall.DisableFirewall()
	flushDNS()
}

func cleanupSystem() error {
	return powershell(fmt.Sprintf("Get-DnsClientNrptRule | Where-Object { $_.Comment -eq '%s' } | Remove-DnsClientNrptRule -Force", nrptComment))
}

func systemTool(parts ...string) string {
	d, err := windows.GetSystemDirectory()
	if err != nil {
		d = `C:\Windows\System32`
	}
	return filepath.Join(append([]string{d}, parts...)...)
}

func hidden(name string, args ...string) *exec.Cmd {
	c := exec.Command(name, args...)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return c
}

func powershell(script string) error {
	out, err := hidden(systemTool("WindowsPowerShell", "v1.0", "powershell.exe"), "-NoProfile", "-NonInteractive",
		"-ExecutionPolicy", "Bypass", "-Command", "$ErrorActionPreference='Stop'; "+script).CombinedOutput()
	if err != nil {
		return fmt.Errorf("powershell: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func flushDNS() { hidden(systemTool("ipconfig.exe"), "/flushdns").Run() }
