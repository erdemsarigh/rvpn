// gen, app.ico dosyasını üretir: go run ./ui/icon/gen ui/app.ico
package main

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"os"

	"gecit/client/ui/icon"
)

func main() {
	sizes := []int{16, 20, 24, 32, 48, 64, 256}
	var head, data bytes.Buffer
	binary.Write(&head, binary.LittleEndian, []uint16{0, 1, uint16(len(sizes))})
	for _, s := range sizes {
		var p bytes.Buffer
		if err := png.Encode(&p, icon.Draw(s, icon.Brand)); err != nil {
			panic(err)
		}
		head.Write([]byte{byte(s), byte(s), 0, 0}) // 256, 0 olarak yazılır
		binary.Write(&head, binary.LittleEndian, []uint16{1, 32})
		binary.Write(&head, binary.LittleEndian, []uint32{uint32(p.Len()), uint32(6 + 16*len(sizes) + data.Len())})
		data.Write(p.Bytes())
	}
	if err := os.WriteFile(os.Args[1], append(head.Bytes(), data.Bytes()...), 0o644); err != nil {
		panic(err)
	}
}
