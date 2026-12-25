// Package dnsproxy, istemcide çalışan küçük DNS vekilidir. Sorguları tünel
// içinden server'ın DNS'ine iletir ve seçili alan adlarının IP'leri uygulamaya
// dönmeden önce bildirir; böylece rota ilk bağlantıdan önce hazır olur.
package dnsproxy

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

const timeout = 5 * time.Second

type Proxy struct {
	Upstream string             // ip:port
	Domains  []string           // boşsa yalnızca iletir
	OnAddrs  func([]netip.Addr) // eşleşen adın A kayıtları; dönene dek yanıt bekletilir
	udp      *net.UDPConn
	tcp      net.Listener
}

func (p *Proxy) Start(addr string) error {
	ua, err := net.ResolveUDPAddr("udp4", addr)
	if err != nil {
		return err
	}
	if p.udp, err = net.ListenUDP("udp4", ua); err != nil {
		return err
	}
	if p.tcp, err = net.Listen("tcp4", addr); err != nil {
		p.udp.Close()
		return err
	}
	go p.loopUDP()
	go p.loopTCP()
	return nil
}

func (p *Proxy) Close() {
	if p.udp != nil {
		p.udp.Close()
	}
	if p.tcp != nil {
		p.tcp.Close()
	}
}

func (p *Proxy) loopUDP() {
	sem := make(chan struct{}, 512)
	buf := make([]byte, 65535)
	for {
		n, from, err := p.udp.ReadFromUDPAddrPort(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue // Windows, kapalı porta giden yanıttan sonra hata döndürebilir
		}
		q := append([]byte(nil), buf[:n]...)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem }()
			if r := p.handle("udp4", q); r != nil {
				p.udp.WriteToUDPAddrPort(r, from)
			}
		}()
	}
}

func (p *Proxy) loopTCP() {
	for {
		c, err := p.tcp.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}
		go func() {
			defer c.Close()
			for {
				c.SetDeadline(time.Now().Add(2 * timeout))
				q, err := readFrame(c)
				if err != nil {
					return
				}
				r := p.handle("tcp4", q)
				if r == nil || writeFrame(c, r) != nil {
					return
				}
			}
		}()
	}
}

func (p *Proxy) match(name string) bool {
	name = strings.ToLower(strings.TrimSuffix(name, "."))
	for _, d := range p.Domains {
		if name == d || strings.HasSuffix(name, "."+d) {
			return true
		}
	}
	return false
}

func (p *Proxy) handle(network string, q []byte) []byte {
	var ps dnsmessage.Parser
	h, err := ps.Start(q)
	if err != nil || h.Response {
		return nil
	}
	qu, err := ps.Question()
	if err != nil {
		return nil
	}
	// Tünel IPv4 taşıyor. AAAA ile HTTPS/SVCB kayıtları (içlerindeki IP
	// ipuçlarıyla) uygulamayı tünel dışına yöneltebileceği için boş dönülür.
	if qu.Type == dnsmessage.TypeAAAA || qu.Type == 64 || qu.Type == 65 {
		return reply(h, qu, dnsmessage.RCodeSuccess)
	}
	r, err := exchange(network, p.Upstream, q)
	if err != nil {
		return reply(h, qu, dnsmessage.RCodeServerFailure)
	}
	if p.OnAddrs != nil && p.match(qu.Name.String()) {
		if a := answers(r); len(a) > 0 {
			p.OnAddrs(a)
		}
	}
	return r
}

func reply(h dnsmessage.Header, q dnsmessage.Question, rc dnsmessage.RCode) []byte {
	m := dnsmessage.Message{
		Header: dnsmessage.Header{ID: h.ID, Response: true, OpCode: h.OpCode, RecursionDesired: h.RecursionDesired,
			RecursionAvailable: true, RCode: rc},
		Questions: []dnsmessage.Question{q},
	}
	b, _ := m.Pack()
	return b
}

func answers(r []byte) (out []netip.Addr) {
	var ps dnsmessage.Parser
	if _, err := ps.Start(r); err != nil || ps.SkipAllQuestions() != nil {
		return nil
	}
	for {
		h, err := ps.AnswerHeader()
		if err != nil {
			return out
		}
		if h.Type != dnsmessage.TypeA {
			if ps.SkipAnswer() != nil {
				return out
			}
			continue
		}
		a, err := ps.AResource()
		if err != nil {
			return out
		}
		ip := netip.AddrFrom4(a.A)
		if !ip.IsLoopback() && !ip.IsUnspecified() && !ip.IsMulticast() && !ip.IsLinkLocalUnicast() {
			out = append(out, ip)
		}
	}
}

func exchange(network, up string, q []byte) ([]byte, error) {
	c, err := net.DialTimeout(network, up, timeout)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(timeout))
	if network == "tcp4" {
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
