# Geçit VPN

WireGuard protokolü üzerinde çalışan, server'ı ve client'ı ayrı bir VPN. Şifreleme hazır ve denetlenmiş
WireGuard'dır (Curve25519, ChaCha20-Poly1305, istemci başına ek ön paylaşımlı anahtar).

| Parça | Platform | Durum |
|---|---|---|
| `server/` | Linux, Windows | Linux'ta uçtan uca test edildi; Windows derlemesi Wine altında denendi |
| `client/` | Windows 10/11 x64 | Derlendi; **gerçek Windows'ta henüz denenmedi** |
| `client/` | Linux | Deneysel (yalnızca `run`, kill switch yok) |
| iOS, Android, macOS | | Resmî WireGuard uygulaması + üretilen `.conf` dosyası |

## 1. Server

UDP 51820 dışarıdan erişilebilir olmalı (bulut güvenlik grubu / modem yönlendirmesi).

Linux:

    sudo ./gecit-server init -endpoint vpn.ornek.com
    sudo ./gecit-server add-client laptop
    sudo ./gecit-server install

Windows (yönetici PowerShell): aynı komutlar, `.\gecit-server.exe` ile.

- `add-client`, `laptop.json` (Geçit client) ve `laptop.conf` (WireGuard uygulamaları) üretir. `-qr` telefonda
  okutmak için QR gösterir. Dosyalar özel anahtar içerir.
- `remove-client laptop` erişimi birkaç saniyede keser; server'ı yeniden başlatmak gerekmez.
- `list` bağlı istemcileri gösterir.
- Şirket içi ağa erişim için `init` sırasında `-allow-lan`, iç DNS için `-dns 10.0.0.53` verin. Varsayılan olarak
  istemciler server'ın özel ağına, kendi adreslerine ve bulut metadata servisine erişemez.

## 2. Windows client

Yönetici PowerShell'de, `gecit-client.exe` ile `install.ps1` aynı klasördeyken:

    powershell -ExecutionPolicy Bypass -File .\install.ps1 -Config .\laptop.json

Betik `wintun.dll`'i resmî siteden indirip SHA-256 ile doğrular, client'ı `C:\Program Files\Gecit Client` altına
servis olarak kurar. Sonrası (`cd "C:\Program Files\Gecit Client"`):

    .\gecit-client.exe status
    .\gecit-client.exe mode split
    .\gecit-client.exe add 10.0.0.0/8 1.2.3.4 ornek.com
    .\gecit-client.exe remove 1.2.3.4
    .\gecit-client.exe mode full
    .\gecit-client.exe stop | start | uninstall

Değişiklikler çalışan servise hemen uygulanır.

## Yönlendirme

- **full**: tüm IPv4 tünelden geçer, IPv6 sızmasın diye engellenir. `killswitch on` (varsayılan) iken tünel koparsa
  internet de kesilir; bu sırada yerel yazıcı/NAS gibi LAN cihazlarına da erişilemez.
- **full + bypass**: `killswitch off`, sonra `bypass-add 192.168.0.0/16`. Listedeki ağlar tünel dışında kalır.
- **split**: yalnızca `add` ile eklenen IP, ağ ve alan adları tünelden geçer. `ornek.com` tüm alt alanlarını kapsar.

Alan adı kuralı DNS üzerinden çalışır: Windows bu adların sorgusunu client'taki küçük DNS vekiline yollar, vekil
yanıttaki IP'lere rota ekler ve yanıtı ondan sonra döner. Sonuçları:

- Tarayıcıda "Güvenli DNS" (DoH) açıksa alan adı kuralı atlanır; tarayıcıda kapatın.
- Aynı CDN IP'sini paylaşan başka siteler de tünele girebilir.
- Grup ilkesiyle dağıtılan NRPT kuralları varsa yerel kuralları geçersiz kılar.

## Mimari

    uygulama -> Windows rota tablosu -> Wintun kartı -> WireGuard ==UDP 51820==> WireGuard -> kullanıcı alanı NAT -> internet

- Server, paketleri gVisor TCP/IP yığınında sonlandırıp normal soketlerle dışarı açar (`server/nat.go`). Sürücü, IP
  forwarding ve iptables/NetNat gerekmez; root yetkisi de yalnızca kurulum ve ayar dosyası içindir.
- Client'ta işletim sistemine özgü kod `client/engine/platform_*.go` dosyalarındadır; `config`, `dnsproxy` ve
  `engine.go` ortaktır.

## Sınırlar

- Tünel IPv4 taşır. Dışarıya ping (ICMP) iletilmez; yalnızca server'ın tünel adresi ping'e yanıt verir.
- İstemciler birbirini göremez, dışarıdan istemciye bağlantı açılamaz.
- WireGuard trafiği içeriği gizler ama VPN olduğu derin paket incelemesiyle anlaşılabilir; engelleyen ağlarda çalışmaz.
- Server'ın IP'si değişirse client servisini yeniden başlatmak gerekir.
- `.conf` dosyasında alan adı kuralı yoktur; WireGuard formatı yalnızca IP destekler.
- Exe'ler imzalı değildir, SmartScreen uyarısı çıkar.

## Derleme ve test

    ./build.sh
    (cd client && go test ./config)
    sudo test/e2e.sh dist/linux-amd64/gecit-server dist/linux-amd64/gecit-client
    ./release.sh v0.1.0     # yayın paketleri: dist/release/

## Lisanslar

wireguard-go, wireguard-windows (MIT), gVisor (Apache-2.0), golang.org/x (BSD), go-qrcode (MIT). Wintun kendi lisansıyla
ayrıca indirilir.
