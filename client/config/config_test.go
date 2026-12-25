package config

import (
	"net/netip"
	"testing"
)

func TestParseTarget(t *testing.T) {
	ok := map[string]string{
		"8.8.8.8": "8.8.8.8/32", "10.1.2.3/8": "10.0.0.0/8", "Ornek.COM": "ornek.com",
		"*.ornek.com": "ornek.com", "örnek.com": "xn--rnek-4qa.com", "a-b.co.uk.": "a-b.co.uk",
	}
	for in, want := range ok {
		p, d, err := ParseTarget(in)
		got := d
		if d == "" {
			got = p.String()
		}
		if err != nil || got != want {
			t.Errorf("%q: %q, %v (beklenen %q)", in, got, err, want)
		}
	}
	for _, in := range []string{"", "0.0.0.0/0", "::1", "fd00::/8", "localhost", "a b.com", "x';calc;'.com", "1.2.3", "1.2.3.4.5", "http://a.com"} {
		if p, d, err := ParseTarget(in); err == nil {
			t.Errorf("%q kabul edildi: %v %q", in, p, d)
		}
	}
}

func TestSubtract(t *testing.T) {
	holes := []netip.Prefix{netip.MustParsePrefix("192.168.0.0/16"), netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("1.2.3.4/32")}
	rest := Subtract(netip.MustParsePrefix("0.0.0.0/0"), holes)
	var total uint64
	for _, p := range rest {
		total += 1 << (32 - p.Bits())
		for _, h := range holes {
			if p.Overlaps(h) {
				t.Errorf("%s, %s ile çakışıyor", p, h)
			}
		}
	}
	if want := uint64(1)<<32 - 1<<16 - 1<<24 - 1; total != want {
		t.Errorf("kapsam %d, beklenen %d", total, want)
	}
	if len(Subtract(netip.MustParsePrefix("0.0.0.0/0"), nil)) != 1 {
		t.Error("bypass yokken tek rota beklenir")
	}
}

func TestAddRemove(t *testing.T) {
	l, err := Add([]string{"10.0.0.0/8"}, "*.Ornek.com")
	if err != nil || len(l) != 2 || l[1] != "ornek.com" {
		t.Fatal(l, err)
	}
	if l, err = Add(l, "10.1.1.1/8"); err != nil || len(l) != 2 {
		t.Fatal("tekrar eklendi", l, err)
	}
	if l, err = Remove(l, "10.0.0.0/8"); err != nil || len(l) != 1 {
		t.Fatal(l, err)
	}
	if _, err = Remove(l, "1.1.1.1"); err == nil {
		t.Fatal("olmayan kural silindi")
	}
}
