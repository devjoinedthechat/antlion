package collector

import (
	"context"
	"errors"
	"net"
	"strings"
	"time"

	"github.com/miekg/dns"

	"github.com/devjoinedthechat/antlion/internal/domain"
	"github.com/devjoinedthechat/antlion/internal/token"
)

// DNS is the authoritative name server for the trap zone. A lookup of any
// name that contains a trap token is a bite, which works even where outbound
// web traffic is blocked.
type DNS struct {
	Pipeline *Pipeline
	// Zones are the zones answered for, such as "t.example.com.".
	Zones []string
	// A and AAAA are the addresses returned for trap names, normally the
	// collector itself so that a follow-up web request is caught too.
	A    net.IP
	AAAA net.IP
	// NS is the name server host given in SOA and NS answers.
	NS string
}

const dnsTTL = 1 // seconds: keep resolvers asking, so repeat lookups show up

// zoneOf returns the configured zone that name falls under, or "".
func (d *DNS) zoneOf(name string) string {
	for _, z := range d.Zones {
		if z = dns.Fqdn(strings.ToLower(z)); dns.IsSubDomain(z, name) {
			return z
		}
	}
	return ""
}

func (d *DNS) soa(z string) dns.RR {
	ns := d.NS
	if ns == "" {
		ns = "ns." + z
	}
	return &dns.SOA{
		Hdr: dns.RR_Header{Name: z, Rrtype: dns.TypeSOA, Class: dns.ClassINET, Ttl: 60},
		Ns:  dns.Fqdn(ns), Mbox: "hostmaster." + z,
		Serial: 1, Refresh: 3600, Retry: 600, Expire: 86400, Minttl: dnsTTL,
	}
}

// ServeDNS answers one query.
func (d *DNS) ServeDNS(w dns.ResponseWriter, req *dns.Msg) {
	m := new(dns.Msg)
	m.SetReply(req)
	m.Authoritative = true
	m.RecursionAvailable = false
	defer func() { w.WriteMsg(m) }()

	if req.Opcode != dns.OpcodeQuery || len(req.Question) != 1 {
		m.Rcode = dns.RcodeFormatError
		return
	}
	q := req.Question[0]
	name := strings.ToLower(q.Name)
	z := d.zoneOf(name)
	if q.Qclass != dns.ClassINET || z == "" {
		m.Authoritative = false
		m.Rcode = dns.RcodeRefused
		return
	}
	if name == z {
		switch q.Qtype {
		case dns.TypeSOA:
			m.Answer = append(m.Answer, d.soa(z))
		case dns.TypeNS:
			m.Answer = append(m.Answer, &dns.NS{Hdr: dns.RR_Header{Name: z, Rrtype: dns.TypeNS, Class: dns.ClassINET, Ttl: 60}, Ns: d.soa(z).(*dns.SOA).Ns})
		default:
			m.Ns = append(m.Ns, d.soa(z))
		}
		return
	}

	tok := token.FromHost(strings.TrimSuffix(name, "."+z))
	if tok == "" {
		m.Rcode = dns.RcodeNameError
		m.Ns = append(m.Ns, d.soa(z))
		return
	}
	b := domain.Bite{
		Channel: domain.ChannelDNS,
		DNSName: strings.TrimSuffix(name, "."),
		DNSType: dns.TypeToString[q.Qtype],
		Detail:  map[string]any{},
	}
	if host, _, err := net.SplitHostPort(w.RemoteAddr().String()); err == nil {
		// This is the resolver, not the machine that asked it.
		b.SourceIP = host
	}
	if opt := req.IsEdns0(); opt != nil {
		for _, o := range opt.Option {
			if ecs, ok := o.(*dns.EDNS0_SUBNET); ok {
				b.Detail["client_subnet"] = ecs.Address.String()
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, _, err := d.Pipeline.Bite(ctx, tok, b); errors.Is(err, ErrUnknownToken) {
		m.Rcode = dns.RcodeNameError
		m.Ns = append(m.Ns, d.soa(z))
		return
	} else if err != nil {
		d.Pipeline.Log.Error("record bite", "err", err)
	}

	hdr := dns.RR_Header{Name: q.Name, Class: dns.ClassINET, Ttl: dnsTTL}
	switch {
	case q.Qtype == dns.TypeA && d.A != nil:
		hdr.Rrtype = dns.TypeA
		m.Answer = append(m.Answer, &dns.A{Hdr: hdr, A: d.A.To4()})
	case q.Qtype == dns.TypeAAAA && d.AAAA != nil:
		hdr.Rrtype = dns.TypeAAAA
		m.Answer = append(m.Answer, &dns.AAAA{Hdr: hdr, AAAA: d.AAAA})
	default:
		m.Ns = append(m.Ns, d.soa(z))
	}
}

// ListenAndServe answers on UDP and TCP at addr until ctx ends.
func (d *DNS) ListenAndServe(ctx context.Context, addr string) error {
	mux := dns.NewServeMux()
	mux.Handle(".", d)
	udp := &dns.Server{Addr: addr, Net: "udp", Handler: mux, UDPSize: 1232}
	tcp := &dns.Server{Addr: addr, Net: "tcp", Handler: mux, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second}
	errc := make(chan error, 2)
	go func() { errc <- udp.ListenAndServe() }()
	go func() { errc <- tcp.ListenAndServe() }()
	select {
	case err := <-errc:
		udp.Shutdown()
		tcp.Shutdown()
		return err
	case <-ctx.Done():
		udp.Shutdown()
		tcp.Shutdown()
		return nil
	}
}
