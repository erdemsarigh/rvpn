#!/bin/bash
# Simge, manifest ya da sürüm değişince çalıştırın (gerekli: binutils-mingw-w64-x86-64).
# Çıktısı depoda durur; normal derleme için gerekmez.
set -e; cd "$(dirname "$0")"
go run ./icon/gen app.ico
x86_64-w64-mingw32-windres -O coff --no-use-temp-file --preprocessor=cat --preprocessor-arg= -i app.rc -o rsrc_windows_amd64.syso 2>/dev/null ||
  x86_64-w64-mingw32-windres --preprocessor=/bin/cat -O coff -i app.rc -o rsrc_windows_amd64.syso
