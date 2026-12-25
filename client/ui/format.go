package main

import (
	"fmt"
	"strings"
	"time"
)

func humanBytes(n uint64) string {
	f, units := float64(n), []string{"B", "KB", "MB", "GB", "TB"}
	i := 0
	for f >= 1000 && i < len(units)-1 {
		f, i = f/1000, i+1
	}
	if i == 0 {
		return fmt.Sprintf("%d B", n)
	}
	return strings.Replace(fmt.Sprintf("%.1f %s", f, units[i]), ".", ",", 1)
}

func humanAgo(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d sn önce", max(0, int(d.Seconds())))
	case d < time.Hour:
		return fmt.Sprintf("%d dk önce", int(d.Minutes()))
	}
	return fmt.Sprintf("%d sa önce", int(d.Hours()))
}

// lastLine, günlüğün son satırını tarih damgası olmadan verir.
func lastLine(log string) string {
	lines := strings.Split(strings.TrimRight(log, "\r\n"), "\n")
	l := strings.TrimSpace(lines[len(lines)-1])
	if len(l) > 20 && l[4] == '/' && l[13] == ':' {
		l = l[20:]
	}
	return l
}

// lastError, günlüğün son satırı bir hataysa onu döndürür. Servis başlayıp
// hemen kapandığında kullanıcı nedeni pencerede görsün diye kullanılır.
func lastError(log string) string {
	msg, ok := strings.CutPrefix(lastLine(log), "Hata: ")
	if !ok {
		return ""
	}
	return msg
}

func shorten(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
