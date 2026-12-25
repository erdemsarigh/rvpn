#!/bin/bash
# Yayın paketlerini dist/release altına üretir. Kullanım: ./release.sh v0.2.0
set -e; cd "$(dirname "$0")"; V=${1:?sürüm gerekli, örn. v0.2.0}
rm -rf dist; ./build.sh; R=$PWD/dist/release; mkdir -p "$R"
D="README.md THIRD_PARTY_LICENSES.txt"
for a in amd64 arm64; do
  tar --owner=0 --group=0 -czf "$R/gecit-server-$V-linux-$a.tar.gz" $D -C dist/linux-$a gecit-server
  tar --owner=0 --group=0 -czf "$R/gecit-client-$V-linux-$a-deneysel.tar.gz" $D -C dist/linux-$a gecit-client
done
zip -qj "$R/gecit-server-$V-windows-amd64.zip" $D dist/windows/gecit-server.exe
zip -qj "$R/gecit-client-$V-windows-amd64.zip" $D dist/windows/gecit-ui.exe dist/windows/gecit-client.exe client/install.ps1
cd "$R"; sha256sum gecit-* > SHA256SUMS.txt; cat SHA256SUMS.txt
