// gecit-server: WireGuard tabanlı VPN server'ı (Linux ve Windows).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

const usage = `Geçit VPN server

  gecit-server init -endpoint vpn.ornek.com [-port 51820] [-subnet 10.77.0.0/24]
                    [-dns 1.1.1.1,9.9.9.9] [-allow-lan]
  gecit-server add-client [-mode full|split] [-include 10.0.0.0/8,ornek.com] [-out DIZIN] [-qr] AD
  gecit-server remove-client AD
  gecit-server list
  gecit-server run [-v]          ön planda çalıştır
  gecit-server install           servis olarak kur ve başlat
  gecit-server uninstall         servisi kaldır (ayarlar kalır)

Tüm komutlar -config DOSYA kabul eder. Varsayılan: `

func main() {
	if len(os.Args) < 2 {
		fmt.Println(usage + defaultConfig())
		os.Exit(2)
	}
	if err := dispatch(os.Args[1], os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "Hata:", err)
		os.Exit(1)
	}
}

func dispatch(cmd string, args []string) error {
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	path := fs.String("config", defaultConfig(), "ayar dosyası")
	switch cmd {
	case "init":
		return cmdInit(fs, path, args)
	case "add-client":
		return cmdAdd(fs, path, args)
	case "remove-client":
		fs.Parse(args)
		s, err := loadStore(*path)
		if err != nil {
			return err
		}
		for i, c := range s.Clients {
			if c.Name == fs.Arg(0) {
				s.Clients = append(s.Clients[:i], s.Clients[i+1:]...)
				if err := s.save(*path); err != nil {
					return err
				}
				fmt.Printf("%s kaldırıldı. Çalışan server birkaç saniye içinde bağlantısını keser.\n", c.Name)
				return nil
			}
		}
		return fmt.Errorf("istemci bulunamadı: %q", fs.Arg(0))
	case "list":
		fs.Parse(args)
		return cmdList(*path)
	case "run":
		v := fs.Bool("v", false, "ayrıntılı günlük")
		fs.Parse(args)
		if handled, err := runAsService(*path, *v); handled {
			return err
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return runServer(ctx, *path, *v)
	case "install":
		fs.Parse(args)
		s, err := loadStore(*path)
		if err != nil {
			return fmt.Errorf("önce init çalıştırın: %w", err)
		}
		return installService(*path, s.Port)
	case "uninstall":
		fs.Parse(args)
		return uninstallService()
	}
	return fmt.Errorf("bilinmeyen komut %q\n\n%s%s", cmd, usage, defaultConfig())
}

func cmdInit(fs *flag.FlagSet, path *string, args []string) error {
	endpoint := fs.String("endpoint", "", "istemcilerin bağlanacağı alan adı ya da IP (zorunlu)")
	port := fs.Uint("port", 51820, "UDP portu")
	subnet := fs.String("subnet", "10.77.0.0/24", "tünel alt ağı")
	dns := fs.String("dns", "1.1.1.1,9.9.9.9", "server'ın kullanacağı DNS sunucuları")
	lan := fs.Bool("allow-lan", false, "istemciler server'ın özel ağına (10/8, 192.168/16...) erişebilsin")
	fs.Parse(args)
	if _, err := os.Stat(*path); err == nil {
		return fmt.Errorf("%s zaten var; üzerine yazılmadı", *path)
	}
	if *endpoint == "" {
		return errors.New("-endpoint zorunlu")
	}
	if strings.ContainsAny(*endpoint, " \t\r\n/[]") || (strings.Contains(*endpoint, ":") && net.ParseIP(*endpoint) == nil) {
		return errors.New("-endpoint yalnızca alan adı ya da IP olmalı; portu -port ile verin")
	}
	if *port == 0 || *port > 65535 {
		return errors.New("geçersiz port")
	}
	p, err := netip.ParsePrefix(*subnet)
	if err != nil {
		return err
	}
	key, err := newKey()
	if err != nil {
		return err
	}
	s := &Store{PrivateKey: key, Endpoint: *endpoint, Port: uint16(*port), Subnet: p.Masked(), AllowLAN: *lan, MTU: 1380, Clients: []Client{}}
	for _, d := range strings.Split(*dns, ",") {
		d = strings.TrimSpace(d)
		if a, err := netip.ParseAddr(d); err == nil {
			d = netip.AddrPortFrom(a, 53).String()
		}
		s.DNS = append(s.DNS, d)
	}
	if err := s.save(*path); err != nil {
		return err
	}
	fmt.Printf("Ayar oluşturuldu: %s\nSıradaki: gecit-server add-client AD\n", *path)
	return nil
}

func cmdAdd(fs *flag.FlagSet, path *string, args []string) error {
	mode := fs.String("mode", "full", "full: tüm trafik, split: yalnızca -include")
	include := fs.String("include", "", "split modunda tünele girecek IP/CIDR/alan adları (virgüllü)")
	out := fs.String("out", ".", "istemci dosyalarının yazılacağı dizin")
	qr := fs.Bool("qr", false, "WireGuard mobil uygulaması için QR kod göster")
	fs.Parse(args)
	name := fs.Arg(0)
	if fs.NArg() > 1 {
		return errors.New("seçenekler addan önce gelmeli: add-client -mode split AD")
	}
	if !nameRe.MatchString(name) {
		return errors.New("istemci adı harf, rakam, - ve _ içerebilir (en çok 32)")
	}
	s, err := loadStore(*path)
	if err != nil {
		return err
	}
	for _, c := range s.Clients {
		if strings.EqualFold(c.Name, name) {
			return fmt.Errorf("%q zaten var", name)
		}
	}
	inc := []string{}
	for _, i := range strings.Split(*include, ",") {
		if i = strings.TrimSpace(i); i != "" {
			inc = append(inc, i)
		}
	}
	if *mode != "full" && *mode != "split" {
		return errors.New("-mode full ya da split olmalı")
	}
	if *mode == "full" && len(inc) > 0 {
		return errors.New("-include yalnızca -mode split ile kullanılır")
	}
	addr, err := s.nextAddress()
	if err != nil {
		return err
	}
	priv, err := newKey()
	if err != nil {
		return err
	}
	pub, err := publicKey(priv)
	if err != nil {
		return err
	}
	psk, err := newPSK()
	if err != nil {
		return err
	}
	c := Client{Name: name, PublicKey: pub, PresharedKey: psk, Address: addr, CreatedAt: time.Now().UTC().Truncate(time.Second)}
	js, conf, err := exportClient(s, c, priv, *mode, inc)
	if err != nil {
		return err
	}
	jp, cp := filepath.Join(*out, name+".json"), filepath.Join(*out, name+".conf")
	if err := writeSecret(jp, js); err != nil {
		return err
	}
	if err := writeSecret(cp, conf); err != nil {
		return err
	}
	s.Clients = append(s.Clients, c)
	if err := s.save(*path); err != nil {
		return err
	}
	fmt.Printf("%s eklendi (%s)\n  %s  -> Geçit client\n  %s  -> resmî WireGuard uygulamaları (iOS, Android, Linux, macOS)\n", name, addr, jp, cp)
	fmt.Println("Bu dosyalar özel anahtar içerir: güvenli bir yolla iletin, sonra server'dan silin.")
	if *qr {
		q, err := qrcode.New(string(conf), qrcode.Low)
		if err != nil {
			return err
		}
		fmt.Println(q.ToSmallString(false))
	}
	return nil
}

func exportClient(s *Store, c Client, priv, mode string, include []string) (js, conf []byte, err error) {
	pub, err := publicKey(s.PrivateKey)
	if err != nil {
		return nil, nil, err
	}
	endpoint := net.JoinHostPort(s.Endpoint, fmt.Sprint(s.Port))
	js, err = json.MarshalIndent(map[string]any{
		"name": c.Name, "private_key": priv, "address": c.Address, "dns": s.ServerIP(), "mtu": s.MTU,
		"server":  map[string]any{"endpoint": endpoint, "public_key": pub, "preshared_key": c.PresharedKey},
		"routing": map[string]any{"mode": mode, "include": include, "bypass": []string{}, "kill_switch": mode == "full"},
	}, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	allowed, note := "0.0.0.0/0, ::/0", ""
	if mode == "split" {
		ips := []string{s.ServerIP().String() + "/32"}
		for _, i := range include {
			if a, err := netip.ParseAddr(i); err == nil && a.Is4() {
				ips = append(ips, i+"/32")
			} else if p, err := netip.ParsePrefix(i); err == nil && p.Addr().Is4() {
				ips = append(ips, p.Masked().String())
			} else {
				note = "# Not: alan adı kuralları WireGuard formatında yok, yalnızca IP kuralları aktarıldı.\n"
			}
		}
		allowed = strings.Join(ips, ", ")
	}
	conf = fmt.Appendf(nil, "%s[Interface]\nPrivateKey = %s\nAddress = %s/32\nDNS = %s\nMTU = %d\n\n[Peer]\nPublicKey = %s\nPresharedKey = %s\nEndpoint = %s\nAllowedIPs = %s\nPersistentKeepalive = 25\n",
		note, priv, c.Address, s.ServerIP(), s.MTU, pub, c.PresharedKey, endpoint, allowed)
	return js, conf, nil
}

func cmdList(path string) error {
	s, err := loadStore(path)
	if err != nil {
		return err
	}
	st := map[string]*PeerStatus{}
	if fi, err := os.Stat(statusPath(path)); err == nil && time.Since(fi.ModTime()) < 30*time.Second {
		if b, err := os.ReadFile(statusPath(path)); err == nil {
			json.Unmarshal(b, &st)
		}
	} else {
		fmt.Println("(server çalışmıyor; bağlantı bilgisi yok)")
	}
	fmt.Printf("%-24s %-16s %-22s %12s %12s\n", "AD", "ADRES", "SON EL SIKIŞMA", "ALINAN", "GÖNDERİLEN")
	for _, c := range s.Clients {
		hs, rx, tx := "-", uint64(0), uint64(0)
		if p := st[c.Name]; p != nil {
			rx, tx = p.RX, p.TX
			if !p.LastHandshake.IsZero() {
				hs = time.Since(p.LastHandshake).Round(time.Second).String() + " önce"
			}
		}
		fmt.Printf("%-24s %-16s %-22s %9.1f MB %9.1f MB\n", c.Name, c.Address, hs, float64(rx)/1e6, float64(tx)/1e6)
	}
	return nil
}
