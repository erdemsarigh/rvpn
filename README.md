# Geçit VPN

WireGuard protokolü üzerinde çalışan, server'ı ve client'ı ayrı bir VPN. Şifreleme hazır ve denetlenmiş
WireGuard'dır (Curve25519, ChaCha20-Poly1305, istemci başına ek ön paylaşımlı anahtar).

| Parça | Platform | Durum |
|---|---|---|
| `server/` | Linux, Windows | Linux'ta uçtan uca test edildi; Windows derlemesi Wine altında denendi |
| `client/` | Windows 10/11 x64 | Arayüz Wine altında denendi; tünel **gerçek Windows'ta henüz denenmedi** |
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

Zip'i bir klasöre açın, `gecit-ui.exe`'yi çalıştırın, **Kur ve bağlan**'a basıp `laptop.json` dosyasını seçin.
Program Wintun sürücüsünü wintun.net'ten indirip SHA-256 ile doğrular, `C:\Program Files\Gecit Client` altına kurulur,
Başlat menüsüne "Gecit VPN" kısayolunu ekler ve bağlanır. İnternetsiz kurulum için `wintun-0.14.1.zip`'i
programın yanına koyun.

- Pencere durumu gösterir, bağlanıp keser ve yönlendirme kurallarını düzenler. Değişiklikler **Uygula** ile geçerli olur.
- Kapatınca sistem tepsisine iner: yeşil bağlı, turuncu bağlanıyor, gri kapalı.
- VPN bir Windows servisidir; arayüz kapalıyken de çalışır. Arayüz her açılışta yönetici onayı (UAC) ister.

Komut satırı (yönetici PowerShell):

    powershell -ExecutionPolicy Bypass -File .\install.ps1 -Config .\laptop.json
    cd "C:\Program Files\Gecit Client"
    .\gecit-client.exe status
    .\gecit-client.exe mode split
    .\gecit-client.exe add 10.0.0.0/8 1.2.3.4 ornek.com
    .\gecit-client.exe remove 1.2.3.4
    .\gecit-client.exe mode full
    .\gecit-client.exe stop | start | uninstall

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
- Arayüz (`client/ui`) tüneli kurmaz; `client/svcctl` ile servisi yönetir, durumu `client-status.json`'dan okur.

## Sınırlar

- Tünel IPv4 taşır. Dışarıya ping (ICMP) iletilmez; yalnızca server'ın tünel adresi ping'e yanıt verir.
- İstemciler birbirini göremez, dışarıdan istemciye bağlantı açılamaz.
- WireGuard trafiği içeriği gizler ama VPN olduğu derin paket incelemesiyle anlaşılabilir; engelleyen ağlarda çalışmaz.
- Server'ın IP'si değişirse client servisini yeniden başlatmak gerekir.
- `.conf` dosyasında alan adı kuralı yoktur; WireGuard formatı yalnızca IP destekler.
- Exe'ler imzalı değildir, SmartScreen uyarısı çıkar.

## Derleme ve test

    ./build.sh
    (cd client && go test ./config ./ui)
    sudo test/e2e.sh dist/linux-amd64/gecit-server dist/linux-amd64/gecit-client
    ./release.sh v0.2.0     # yayın paketleri: dist/release/

## Lisanslar

wireguard-go, wireguard-windows (MIT), walk ve win (BSD), gVisor (Apache-2.0), golang.org/x (BSD), go-qrcode (MIT). Wintun kendi lisansıyla
ayrıca indirilir.
