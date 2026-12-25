package main

import (
	"testing"
	"time"
)

func TestFormat(t *testing.T) {
	for n, want := range map[uint64]string{0: "0 B", 999: "999 B", 1500: "1,5 KB", 26_200_000: "26,2 MB"} {
		if got := humanBytes(n); got != want {
			t.Errorf("%d: %q", n, got)
		}
	}
	if humanAgo(-time.Second) != "0 sn önce" || humanAgo(125*time.Second) != "2 dk önce" {
		t.Error("süre")
	}
	if lastError("a\r\n2026/12/25 11:02:34 Hata: x: y\r\n") != "x: y" || lastError("Hata: eski\nTünel hazır\n") != "" || lastError("") != "" {
		t.Error("lastError")
	}
	if lastLine("a\n2026/12/25 11:02:34 ad çözülemedi\n") != "ad çözülemedi" || shorten("çğış", 3) != "çğ…" {
		t.Error("lastLine/shorten")
	}
}
