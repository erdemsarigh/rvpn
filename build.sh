#!/bin/bash
# Tüm hedefleri dist/ altına derler. Gerekli: Go 1.26+
set -e; cd "$(dirname "$0")"; export CGO_ENABLED=0
b() { (cd $1 && GOOS=$2 GOARCH=$3 go build -trimpath -ldflags="-s -w" -o ../dist/$4 .); }
b server linux amd64 linux-amd64/gecit-server
b server linux arm64 linux-arm64/gecit-server
b client linux amd64 linux-amd64/gecit-client
b client linux arm64 linux-arm64/gecit-client
b server windows amd64 windows/gecit-server.exe
b client windows amd64 windows/gecit-client.exe
(cd client && GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-s -w -H windowsgui" -o ../dist/windows/gecit-ui.exe ./ui)
cp client/install.ps1 dist/windows/
