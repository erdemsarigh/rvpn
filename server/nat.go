package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"golang.zx2c4.com/wireguard/tun"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/icmp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
)

const (
	nicID          = 1
	batchSize      = 64
	maxTCPSessions = 16384
	maxUDPSessions = 8192
	udpIdle        = 2 * time.Minute
	tcpHalfClose   = 2 * time.Minute
	dialTimeout    = 10 * time.Second
)

// natTun, WireGuard'dan çıkan paketleri çekirdeğe değil kullanıcı alanındaki bir
// TCP/IP yığınına verir. Her bağlantı burada sonlandırılıp server'ın normal
// soketleriyle dışarı açılır. Bu sayede TUN sürücüsü, IP forwarding ya da
// iptables/NetNat gerekmez ve Linux ile Windows aynı kodu çalıştırır.
type natTun struct {
	ep       *channel.Endpoint
	stack    *stack.Stack
	events   chan tun.Event
	ctx      context.Context
	cancel   context.CancelFunc
	mtu      int
	serverIP netip.Addr
	subnet   netip.Prefix
	allowLAN bool
	dns      *dnsForwarder

	tcpN, udpN atomic.Int64
	hostMu     sync.Mutex
	hostAddrs  map[netip.Addr]bool
	hostAt     time.Time
	closeOnce  sync.Once
}

func newNATTun(s *Store) (*natTun, error) {
	ctx, cancel := context.WithCancel(context.Background())
	t := &natTun{
		ep: channel.New(4096, uint32(s.MTU), ""),
		stack: stack.New(stack.Options{
			NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
			TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol, icmp.NewProtocol4},
		}),
		events: make(chan tun.Event, 1), ctx: ctx, cancel: cancel, mtu: s.MTU,
		serverIP: s.ServerIP(), subnet: s.Subnet.Masked(), allowLAN: s.AllowLAN,
		dns: &dnsForwarder{upstreams: s.DNS},
	}
	fail := func(what string, e tcpip.Error) (*natTun, error) {
		cancel()
		return nil, fmt.Errorf("%s: %v", what, e)
	}
	sack := tcpip.TCPSACKEnabled(true)
	if e := t.stack.SetTransportProtocolOption(tcp.ProtocolNumber, &sack); e != nil {
		return fail("sack", e)
	}
	// Bu gVisor sürümünde RACK kayıp yokken gereksiz yeniden iletime, CUBIC ise
	// gönderimin tamamen takılmasına yol açabiliyor (testte Windows derlemesinde
	// görüldü). RENO + SACK kararlı.
	rack := tcpip.TCPRecovery(0)
	if e := t.stack.SetTransportProtocolOption(tcp.ProtocolNumber, &rack); e != nil {
		return fail("rack", e)
	}
	cc := tcpip.CongestionControlOption("reno")
	if e := t.stack.SetTransportProtocolOption(tcp.ProtocolNumber, &cc); e != nil {
		return fail("reno", e)
	}
	if e := t.stack.CreateNIC(nicID, t.ep); e != nil {
		return fail("nic", e)
	}
	addr := tcpip.ProtocolAddress{Protocol: ipv4.ProtocolNumber, AddressWithPrefix: tcpip.AddrFrom4(t.serverIP.As4()).WithPrefix()}
	if e := t.stack.AddProtocolAddress(nicID, addr, stack.AddressProperties{}); e != nil {
		return fail("adres", e)
	}
	// Başka hedeflere giden paketleri de kabul et ve onların adına yanıt ver.
	if e := t.stack.SetPromiscuousMode(nicID, true); e != nil {
		return fail("promiscuous", e)
	}
	if e := t.stack.SetSpoofing(nicID, true); e != nil {
		return fail("spoofing", e)
	}
	t.stack.AddRoute(tcpip.Route{Destination: header.IPv4EmptySubnet, NIC: nicID})

	t.stack.SetTransportProtocolHandler(tcp.ProtocolNumber, tcp.NewForwarder(t.stack, 0, 4096, t.handleTCP).HandlePacket)
	t.stack.SetTransportProtocolHandler(udp.ProtocolNumber, udp.NewForwarder(t.stack, t.handleUDP).HandlePacket)
	t.events <- tun.EventUp
	return t, nil
}

// ---- tun.Device ----

func (t *natTun) File() *os.File           { return nil }
func (t *natTun) MTU() (int, error)        { return t.mtu, nil }
func (t *natTun) Name() (string, error)    { return "gecit-nat", nil }
func (t *natTun) Events() <-chan tun.Event { return t.events }
func (t *natTun) BatchSize() int           { return batchSize }

func (t *natTun) Read(bufs [][]byte, sizes []int, offset int) (int, error) {
	pkt := t.ep.ReadContext(t.ctx)
	if pkt == nil {
		return 0, os.ErrClosed
	}
	n := 0
	for pkt != nil {
		v := pkt.ToView()
		pkt.DecRef()
		sizes[n] = copy(bufs[n][offset:], v.AsSlice())
		v.Release()
		n++
		if n == len(bufs) {
			break
		}
		pkt = t.ep.Read()
	}
	return n, nil
}

func (t *natTun) Write(bufs [][]byte, offset int) (int, error) {
	for _, b := range bufs {
		p := b[offset:]
		if len(p) < header.IPv4MinimumSize || p[0]>>4 != 4 {
			continue // tünel yalnızca IPv4 taşır
		}
		// Promiscuous yığın her adres adına ping'e yanıt verirdi; bu yanıltıcı
		// olacağı için ICMP'yi yalnızca server'ın kendi adresine kabul et.
		if p[9] == uint8(header.ICMPv4ProtocolNumber) && netip.AddrFrom4([4]byte(p[16:20])) != t.serverIP {
			continue
		}
		pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(p)})
		t.ep.InjectInbound(header.IPv4ProtocolNumber, pkt)
		pkt.DecRef()
	}
	return len(bufs), nil
}

func (t *natTun) Close() error {
	t.closeOnce.Do(func() {
		t.cancel()
		t.stack.RemoveNIC(nicID)
		t.ep.Close()
		t.stack.Close()
		close(t.events)
	})
	return nil
}

// ---- erişim politikası ----

var cgnat = netip.MustParsePrefix("100.64.0.0/10")
var reserved = netip.MustParsePrefix("240.0.0.0/4")
var thisNet = netip.MustParsePrefix("0.0.0.0/8")

// allowed, istemcinin server üzerinden dst'ye çıkıp çıkamayacağını söyler.
// Loopback ve link-local (bulut metadata servisi dahil) her zaman kapalıdır:
// server'ın dışarı kapalı sandığı servisler istemcilere açılmasın.
func (t *natTun) allowed(dst netip.Addr) bool {
	if t.subnet.Contains(dst) || dst.IsLoopback() || dst.IsLinkLocalUnicast() || dst.IsMulticast() ||
		reserved.Contains(dst) || thisNet.Contains(dst) {
		return false
	}
	if t.allowLAN {
		return true
	}
	return !dst.IsPrivate() && !cgnat.Contains(dst) && !t.isHostAddr(dst)
}

func (t *natTun) isHostAddr(a netip.Addr) bool {
	t.hostMu.Lock()
	defer t.hostMu.Unlock()
	if time.Since(t.hostAt) > 30*time.Second {
		if addrs, err := net.InterfaceAddrs(); err == nil {
			m := make(map[netip.Addr]bool, len(addrs))
			for _, x := range addrs {
				if p, err := netip.ParsePrefix(x.String()); err == nil {
					m[p.Addr().Unmap()] = true
				}
			}
			t.hostAddrs, t.hostAt = m, time.Now()
		}
	}
	return t.hostAddrs[a]
}

func destination(id stack.TransportEndpointID) netip.AddrPort {
	return netip.AddrPortFrom(netip.AddrFrom4(id.LocalAddress.As4()), id.LocalPort)
}

// ---- TCP ----

func (t *natTun) handleTCP(r *tcp.ForwarderRequest) {
	dst := destination(r.ID())
	isDNS := dst.Addr() == t.serverIP && dst.Port() == 53
	if !isDNS && !t.allowed(dst.Addr()) {
		r.Complete(true)
		return
	}
	if t.tcpN.Add(1) > maxTCPSessions {
		t.tcpN.Add(-1)
		r.Complete(true)
		return
	}
	defer t.tcpN.Add(-1)

	var out net.Conn
	if !isDNS {
		// Önce gerçek hedefe bağlan; hedef kapalıysa istemci de RST görsün.
		var err error
		d := net.Dialer{Timeout: dialTimeout}
		if out, err = d.DialContext(t.ctx, "tcp4", dst.String()); err != nil {
			r.Complete(true)
			return
		}
		defer out.Close()
	}
	var wq waiter.Queue
	ep, e := r.CreateEndpoint(&wq)
	if e != nil {
		r.Complete(true)
		return
	}
	r.Complete(false)
	ep.SocketOptions().SetKeepAlive(true)
	in := gonet.NewTCPConn(&wq, ep)
	defer in.Close()
	if isDNS {
		t.dns.serveTCP(in)
		return
	}
	relayTCP(in, out)
}

type halfCloser interface {
	net.Conn
	CloseWrite() error
}

func relayTCP(a, b net.Conn) {
	done := make(chan struct{}, 2)
	pipe := func(dst, src net.Conn) {
		_, err := io.Copy(dst, src)
		if h, ok := dst.(halfCloser); ok && err == nil {
			h.CloseWrite()
		} else {
			dst.Close()
		}
		// Diğer yön yarı kapalı bağlantıda sonsuza dek beklemesin.
		dst.SetReadDeadline(time.Now().Add(tcpHalfClose))
		done <- struct{}{}
	}
	go pipe(a, b)
	go pipe(b, a)
	<-done
	<-done
}

// ---- UDP ----

func (t *natTun) handleUDP(r *udp.ForwarderRequest) {
	dst := destination(r.ID())
	isDNS := dst.Addr() == t.serverIP && dst.Port() == 53
	if !isDNS && !t.allowed(dst.Addr()) {
		return
	}
	if t.udpN.Add(1) > maxUDPSessions {
		t.udpN.Add(-1)
		return
	}
	// Uç nokta burada, eşzamanlı oluşturulmalı; yoksa aynı akışın sonraki
	// paketi ikinci bir oturum açar.
	var wq waiter.Queue
	ep, e := r.CreateEndpoint(&wq)
	if e != nil {
		t.udpN.Add(-1)
		return
	}
	in := gonet.NewUDPConn(&wq, ep)
	go func() {
		defer t.udpN.Add(-1)
		defer in.Close()
		if isDNS {
			t.dns.serveUDP(in)
			return
		}
		d := net.Dialer{Timeout: dialTimeout}
		out, err := d.DialContext(t.ctx, "udp4", dst.String())
		if err != nil {
			return
		}
		defer out.Close()
		relayUDP(in, out)
	}()
}

func relayUDP(a, b net.Conn) {
	var last atomic.Int64
	last.Store(time.Now().UnixNano())
	done := make(chan struct{}, 2)
	pipe := func(dst, src net.Conn) {
		defer func() { done <- struct{}{} }()
		buf := make([]byte, 65535)
		for {
			src.SetReadDeadline(time.Now().Add(udpIdle))
			n, err := src.Read(buf)
			if err != nil {
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() && time.Since(time.Unix(0, last.Load())) < udpIdle {
					continue // diğer yönde trafik var
				}
				return
			}
			last.Store(time.Now().UnixNano())
			if _, err := dst.Write(buf[:n]); err != nil && errors.Is(err, net.ErrClosed) {
				return
			}
		}
	}
	go pipe(a, b)
	go pipe(b, a)
	<-done
	a.Close()
	b.Close()
	<-done
}

// ---- DNS ----

type dnsForwarder struct{ upstreams []string }

func (d *dnsForwarder) serveUDP(c net.Conn) {
	buf := make([]byte, 65535)
	for {
		c.SetReadDeadline(time.Now().Add(15 * time.Second))
		n, err := c.Read(buf)
		if err != nil {
			return
		}
		if n < 12 {
			continue
		}
		if resp := d.exchange("udp", buf[:n]); resp != nil {
			c.Write(resp)
		}
	}
}

func (d *dnsForwarder) serveTCP(c net.Conn) {
	for {
		c.SetDeadline(time.Now().Add(15 * time.Second))
		q, err := readFrame(c)
		if err != nil || len(q) < 12 {
			return
		}
		resp := d.exchange("tcp", q)
		if resp == nil || writeFrame(c, resp) != nil {
			return
		}
	}
}

func (d *dnsForwarder) exchange(network string, q []byte) []byte {
	for _, up := range d.upstreams {
		if r, err := exchangeOne(network, up, q); err == nil {
			return r
		} else {
			log.Printf("DNS %s yanıt vermedi: %v", up, err)
		}
	}
	return nil
}

func exchangeOne(network, up string, q []byte) ([]byte, error) {
	c, err := net.DialTimeout(network, up, 2*time.Second)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(2 * time.Second))
	if network == "tcp" {
		if err := writeFrame(c, q); err != nil {
			return nil, err
		}
		return readFrame(c)
	}
	if _, err := c.Write(q); err != nil {
		return nil, err
	}
	buf := make([]byte, 65535)
	for {
		n, err := c.Read(buf)
		if err != nil {
			return nil, err
		}
		if n >= 12 && buf[0] == q[0] && buf[1] == q[1] {
			return buf[:n], nil
		}
	}
}

func readFrame(r io.Reader) ([]byte, error) {
	var l [2]byte
	if _, err := io.ReadFull(r, l[:]); err != nil {
		return nil, err
	}
	b := make([]byte, binary.BigEndian.Uint16(l[:]))
	_, err := io.ReadFull(r, b)
	return b, err
}

func writeFrame(w io.Writer, b []byte) error {
	if len(b) > 65535 {
		return errors.New("DNS mesajı çok büyük")
	}
	_, err := w.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(b))), b...))
	return err
}
