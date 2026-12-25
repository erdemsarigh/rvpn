// gecit-client: Geçit VPN istemcisi.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"gecit/client/config"
	"gecit/client/engine"
	"gecit/client/status"
	"gecit/client/svcctl"
)

const usage = `Geçit VPN client (yönetici olarak çalıştırın)

  gecit-client import DOSYA.json   server'dan gelen ayarı yükle
  gecit-client install             servis olarak kur ve bağlan
  gecit-client start | stop | restart | uninstall
  gecit-client status              bağlantı durumu
  gecit-client show                kuralları göster

Yönlendirme (servis çalışıyorsa değişiklik hemen uygulanır):
  gecit-client mode full           tüm trafik tünelden
  gecit-client mode split          yalnızca seçilen hedefler tünelden
  gecit-client add HEDEF...        split listesine ekle: 1.2.3.4, 10.0.0.0/8, ornek.com
  gecit-client remove HEDEF...
  gecit-client bypass-add AG...    full modda tünel dışında kalacak IP/ağ
  gecit-client bypass-remove AG...
  gecit-client killswitch on|off   full modda tünel koparsa interneti kes

Sorun giderme:
  gecit-client run [-v]            servis olmadan, ön planda çalıştır
  gecit-client cleanup             yarım kalan DNS kurallarını temizle

Tüm komutlar -config DOSYA kabul eder. Varsayılan: `

func main() {
	if len(os.Args) < 2 {
		fmt.Println(usage + svcctl.DefaultConfig())
		os.Exit(2)
	}
	if err := dispatch(os.Args[1], os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "Hata:", err)
		os.Exit(1)
	}
}

func start() error {
	if err := svcctl.Start(); err != nil {
		return err
	}
	fmt.Println("Başlatıldı. Durum için: gecit-client status")
	return nil
}

func apply() error {
	done, err := svcctl.ApplyIfRunning()
	if done && err == nil {
		fmt.Println("Değişiklik uygulandı.")
	}
	return err
}

func dispatch(cmd string, args []string) error {
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	path := fs.String("config", svcctl.DefaultConfig(), "ayar dosyası")
	verbose := fs.Bool("v", false, "ayrıntılı günlük")
	fs.Parse(args)
	args = fs.Args()

	switch cmd {
	case "import":
		if len(args) != 1 {
			return errors.New("kullanım: import DOSYA.json")
		}
		c, err := config.Load(args[0])
		if err != nil {
			return err
		}
		if err := c.Save(*path); err != nil {
			return err
		}
		fmt.Printf("Ayar yüklendi: %s\n%s özel anahtar içeriyor; artık silebilirsiniz.\n", *path, args[0])
		return apply()
	case "run":
		c, err := config.Load(*path)
		if err != nil {
			return err
		}
		opt := engine.Options{StatusFile: status.Path(*path), Verbose: *verbose}
		if handled, err := svcctl.RunAsService(*path, c, opt); handled {
			return err
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return engine.Run(ctx, c, opt)
	case "install":
		if _, err := config.Load(*path); err != nil {
			return fmt.Errorf("önce import çalıştırın: %w", err)
		}
		if err := svcctl.Install(*path, func(m string) { fmt.Println(m) }); err != nil {
			return err
		}
		fmt.Println("Kuruldu ve başlatıldı. Durum için: gecit-client status")
		return nil
	case "uninstall":
		if err := svcctl.Uninstall(); err != nil {
			return err
		}
		fmt.Println("Servis kaldırıldı. Ayar dosyası yerinde duruyor:", *path)
		return nil
	case "start":
		return start()
	case "stop":
		return svcctl.Stop()
	case "restart":
		if err := svcctl.Stop(); err != nil {
			return err
		}
		return start()
	case "status":
		return showStatus(*path)
	case "cleanup":
		return engine.Cleanup()
	}

	c, err := config.Load(*path)
	if err != nil {
		return err
	}
	r := &c.Routing
	one := func(opts ...string) (string, error) {
		if len(args) != 1 || !slices.Contains(opts, args[0]) {
			return "", fmt.Errorf("kullanım: %s %s", cmd, strings.Join(opts, "|"))
		}
		return args[0], nil
	}
	switch cmd {
	case "show":
		return show(c)
	case "mode":
		m, err := one(config.Full, config.Split)
		if err != nil {
			return err
		}
		r.Mode = m
	case "killswitch":
		v, err := one("on", "off")
		if err != nil {
			return err
		}
		r.KillSwitch = v == "on"
	case "add":
		err = edit(&r.Include, args, true)
	case "remove":
		err = edit(&r.Include, args, false)
	case "bypass-add":
		err = edit(&r.Bypass, args, true)
	case "bypass-remove":
		err = edit(&r.Bypass, args, false)
	default:
		return fmt.Errorf("bilinmeyen komut %q\n\n%s%s", cmd, usage, svcctl.DefaultConfig())
	}
	if err != nil {
		return err
	}
	if err := c.Save(*path); err != nil {
		return err
	}
	if err := show(c); err != nil {
		return err
	}
	return apply()
}

func edit(list *[]string, args []string, add bool) error {
	if len(args) == 0 {
		return errors.New("en az bir hedef verin")
	}
	op := config.Remove
	if add {
		op = config.Add
	}
	for _, a := range args {
		l, err := op(*list, a)
		if err != nil {
			return err
		}
		*list = l
	}
	return nil
}

func show(c *config.Config) error {
	r := c.Routing
	fmt.Printf("Server: %s\n", c.Server.Endpoint)
	if r.Mode == config.Full {
		fmt.Printf("Mod: full (tüm trafik tünelden)\nKill switch: %v\n", map[bool]string{true: "açık", false: "kapalı"}[r.KillSwitch])
		if len(r.Bypass) > 0 {
			fmt.Printf("Tünel dışı: %s\n", strings.Join(r.Bypass, ", "))
		}
		return nil
	}
	fmt.Println("Mod: split (yalnızca listedekiler tünelden)")
	if len(r.Include) == 0 {
		fmt.Println("Liste boş: hiçbir trafik tünele girmiyor. Eklemek için: gecit-client add HEDEF")
	}
	for _, i := range r.Include {
		fmt.Println("  ", i)
	}
	return nil
}

func showStatus(path string) error {
	s, ok := status.Read(path)
	if !ok {
		fmt.Println("Çalışmıyor")
		return nil
	}
	state := "BAĞLI"
	if !s.Connected() {
		state = "BAĞLANIYOR (server'dan yanıt yok)"
	}
	hs := "-"
	if !s.LastHandshake.IsZero() {
		hs = time.Since(s.LastHandshake).Round(time.Second).String() + " önce"
	}
	fmt.Printf("Durum: %s\nServer: %s\nTünel adresi: %s\nMod: %s\nKill switch: %v\nSon el sıkışma: %s\nAlınan / gönderilen: %.1f / %.1f MB\n",
		state, s.Endpoint, s.Address, s.Mode, map[bool]string{true: "etkin", false: "kapalı"}[s.KillSwitch], hs, float64(s.RX)/1e6, float64(s.TX)/1e6)
	if s.Mode == config.Split {
		fmt.Printf("Alan adlarından öğrenilen IP: %d\n", s.DomainRoutes)
	}
	return nil
}
