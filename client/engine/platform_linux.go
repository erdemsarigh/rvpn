package engine

// Linux desteği deneyseldir: ortak çekirdeği gerçek bir tünelle test etmek ve
// ileride tam Linux istemcisine temel olmak için var.

import (
	"errors"
	"fmt"
	"log"
	"net/netip"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun"

	"gecit/client/config"
)

const (
	ifaceName              = "gecit0"
	tunHint                = "root yetkisi gerekli"
	killSwitchNeedsService = false
	mark                   = "26469"
)

type linuxPlatform struct{ dns bool }

func newPlatform(tun.Device) (platform, error) { return &linuxPlatform{}, nil }

func run(args ...string) error {
	out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (p *linuxPlatform) bindUnderlay(dev *device.Device, _ bool) error {
	return dev.IpcSet("fwmark=" + mark + "\n")
}

func (p *linuxPlatform) enableKillSwitch([]netip.Addr) error {
	return errors.New("Linux'ta henüz desteklenmiyor (killswitch off ile kapatın)")
}

func (p *linuxPlatform) configure(cfg *config.Config, r config.Rules) error {
	os.WriteFile("/proc/sys/net/ipv4/conf/all/src_valid_mark", []byte("1"), 0o644)
	cmds := [][]string{
		{"ip", "addr", "replace", cfg.Address.String() + "/32", "dev", ifaceName},
		{"ip", "link", "set", ifaceName, "mtu", strconv.Itoa(cfg.MTU), "up"},
		{"ip", "rule", "add", "pref", "5209", "lookup", "main", "suppress_prefixlength", "0"},
		{"ip", "rule", "add", "pref", "5210", "not", "fwmark", mark, "lookup", mark},
	}
	for _, x := range r.Prefixes {
		cmds = append(cmds, []string{"ip", "route", "replace", x.String(), "dev", ifaceName, "table", mark})
	}
	for _, c := range cmds {
		if err := run(c...); err != nil {
			return err
		}
	}
	if r.Full {
		for _, c := range [][]string{
			{"ip", "-6", "rule", "add", "pref", "5209", "lookup", "main", "suppress_prefixlength", "0"},
			{"ip", "-6", "rule", "add", "pref", "5210", "not", "fwmark", mark, "lookup", mark},
			{"ip", "-6", "route", "replace", "unreachable", "default", "table", mark},
		} {
			if err := run(c...); err != nil {
				log.Printf("UYARI: IPv6 engellenemedi (IPv6 kapalıysa sorun değil): %v", err)
				break
			}
		}
	}
	return nil
}

func (p *linuxPlatform) addRoute(x netip.Prefix) error {
	return run("ip", "route", "replace", x.String(), "dev", ifaceName, "table", mark)
}

func (p *linuxPlatform) setDNS(server netip.Addr, r config.Rules, _ bool) error {
	if _, err := exec.LookPath("resolvectl"); err != nil {
		log.Printf("UYARI: resolvectl yok; DNS'i elle %s yapın", server)
		return nil
	}
	if err := run("resolvectl", "dns", ifaceName, server.String()); err != nil {
		return err
	}
	args := []string{"resolvectl", "domain", ifaceName}
	if r.Full {
		args = append(args, "~.")
	}
	for _, d := range r.Domains {
		args = append(args, "~"+d)
	}
	return run(args...)
}

func (p *linuxPlatform) close() { cleanupSystem() }

func cleanupSystem() error {
	for _, f := range []string{"-4", "-6"} {
		for _, pref := range []string{"5209", "5210"} {
			for run("ip", f, "rule", "del", "pref", pref) == nil {
			}
		}
		run("ip", f, "route", "flush", "table", mark)
	}
	return nil
}
