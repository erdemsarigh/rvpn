package svcctl

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

func TestExtractWintun(t *testing.T) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, _ := z.Create(wintunDLL)
	w.Write([]byte("dll"))
	z.Close()
	h := sha256.Sum256(b.Bytes())
	if d, err := extractWintun(b.Bytes(), hex.EncodeToString(h[:])); err != nil || string(d) != "dll" {
		t.Fatal(d, err)
	}
	if _, err := extractWintun(b.Bytes(), wintunHash); err == nil {
		t.Fatal("yanlış hash kabul edildi")
	}
}
