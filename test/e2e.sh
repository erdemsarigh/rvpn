#!/bin/bash
# Uçtan uca test (Linux, root, iproute2 + dnsutils + curl + tcpdump + python3).
# Üç ayrı ağ alanı kurar: c=istemci, s=server, w="internet".
# Kullanım: e2e.sh GECIT_SERVER GECIT_CLIENT
S=$(realpath "$1") C=$(realpath "$2") H=$(dirname "$(realpath "$0")") D=$(mktemp -d) F=0
E="ip netns exec gc"; VPN=203.0.113.1 DIR=10.50.0.2
stop() { [ -n "$CP" ] && kill $CP 2>/dev/null && wait $CP 2>/dev/null; CP=; }
clean() { stop; kill $SP $WP 2>/dev/null; for n in gc gs gw; do ip netns del $n 2>/dev/null; done; rm -rf "$D"; }
trap clean EXIT
ok() { if [ "$2" == "$3" ]; then echo "GEÇTİ  $1"; else echo "KALDI  $1: '$2' (beklenen '$3')"; F=1; fi; }
get() { $E curl -s -m 5 "$1"; }
client() { stop; mkdir -p $D/c; cp "$1" $D/c/client.json; [ -n "$2" ] && $2; $E $C run -config $D/c/client.json >$D/c.log 2>&1 & CP=$!; sleep 2; }

for n in gc gs gw; do ip netns add $n; ip -n $n link set lo up; done
ip link add c0 netns gc type veth peer name s0 netns gs; ip link add s1 netns gs type veth peer name w0 netns gw
ip -n gc addr add $DIR/24 dev c0; ip -n gs addr add 10.50.0.1/24 dev s0; ip -n gs addr add $VPN/24 dev s1; ip -n gw addr add 203.0.113.10/24 dev w0
for x in "gc c0" "gs s0" "gs s1" "gw w0"; do ip -n ${x% *} link set ${x#* } up; done
for a in 198.51.100.20 198.51.100.21 198.51.100.30 192.168.9.9; do ip -n gw addr add $a/32 dev lo; done
ip -n gc route add default via 10.50.0.1; ip -n gw route add default via $VPN
for r in 198.51.100.0/24 192.168.9.0/24; do ip -n gs route add $r via 203.0.113.10; done
ip netns exec gs sysctl -qw net.ipv4.ip_forward=1
ip netns exec gw python3 $H/internet.py >/dev/null 2>&1 & WP=$!

$S init -config $D/server.json -endpoint 10.50.0.1 -dns 203.0.113.10 >/dev/null
$S add-client -config $D/server.json -out $D tam >/dev/null; $C killswitch -config $D/tam.json off >/dev/null
$S add-client -config $D/server.json -out $D -mode split -include 198.51.100.30,ornek.com bolunmus >/dev/null
ip netns exec gs $S run -config $D/server.json >$D/s.log 2>&1 & SP=$!
sleep 1; ok "tünelsiz: doğrudan çıkış" "$(get 198.51.100.20)" $DIR

client $D/tam.json
ok "full: TCP tünelden" "$(get 198.51.100.20)" $VPN
ok "full: DNS (UDP)" "$($E dig +short @10.77.0.2 ornek.com)" 198.51.100.20
ok "full: DNS (TCP)" "$($E dig +short +tcp @10.77.0.2 ornek.com)" 198.51.100.20
ok "full: UDP 8000 bayt" "$($E python3 -c "
import socket;s=socket.socket(2,2);s.settimeout(3);s.sendto(b'x'*8000,('203.0.113.10',7777));print(s.recvfrom(99)[0].decode())")" "$VPN 8000"
get 192.168.9.9 >/dev/null; ok "server LAN'ı kapalı" $? 7
get 169.254.169.254 >/dev/null; ok "metadata kapalı" $? 7
head -c 20000000 /dev/urandom >$D/r; ok "20 MB yükleme bütünlüğü" "$($E curl -s -m 30 --data-binary @$D/r 198.51.100.20/)" "$(sha256sum $D/r | cut -c1-64)"
echo "       indirme: $($E curl -s -o /dev/null -w '%{speed_download}' 198.51.100.20/big | awk '{printf "%.0f Mbit/s",$1*8/1e6}')"
if ip netns exec gs tc qdisc add dev s0 root netem delay 40ms loss 0.5% limit 20000 2>/dev/null; then
  echo "       40 ms + %0,5 kayıpla: $($E curl -s -m 20 -o /dev/null -w '%{speed_download}' 198.51.100.20/big | awk '{printf "%.1f Mbit/s",$1*8/1e6}')"
  ip netns exec gs tc qdisc del dev s0 root
fi
ip netns exec gs tcpdump -ni s0 -w $D/w.pcap >/dev/null 2>&1 & TP=$!; sleep 1
get 198.51.100.20 >/dev/null; $E dig +short @10.77.0.2 ornek.com >/dev/null; sleep 1; kill $TP; wait $TP 2>/dev/null
ok "hatta yalnızca WireGuard UDP var" "$(tcpdump -nr $D/w.pcap 'not arp and not udp port 51820' 2>/dev/null | wc -l)" 0
kill $SP; sleep 1; get 198.51.100.20 >/dev/null; ok "server düşünce tünel dışına sızmıyor" $? 28
ip netns exec gs $S run -config $D/server.json >$D/s.log 2>&1 & SP=$!
for i in $(seq 30); do r=$($E curl -s -m 1 198.51.100.20) && break; done; ok "kendiliğinden yeniden bağlanıyor" "$r" $VPN

byp() { $C bypass-add -config $D/c/client.json 198.51.100.30 10.0.0.0/8 >/dev/null; }
client $D/tam.json byp
ok "bypass: listedeki doğrudan" "$(get 198.51.100.30)" $DIR; ok "bypass: diğerleri tünelden" "$(get 198.51.100.20)" $VPN

client $D/bolunmus.json
ok "split: IP kuralı tünelden" "$(get 198.51.100.30)" $VPN; ok "split: listede olmayan doğrudan" "$(get 203.0.113.10)" $DIR
$E dig +short @10.77.0.3 api.ornek.com >/dev/null; ok "split: alan adı (alt alan) tünelden" "$(get 198.51.100.21)" $VPN
$S remove-client -config $D/server.json bolunmus >/dev/null; sleep 3
get 198.51.100.30 >/dev/null; ok "iptal edilen istemci kesildi" $? 28
stop; ok "kapanınca ağ eski hâline döndü" "$(get 198.51.100.30)" $DIR
exit $F
