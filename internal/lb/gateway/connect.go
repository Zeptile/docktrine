package gateway

import (
	"context"
	"net"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
)

// connectTimeout is how long testing a route waits for each dial.
const connectTimeout = 3 * time.Second

// Connect tests a tcp route for real: it dials each backend from
// Docktrine, and for a route with TLS, does the handshake through the
// gateway's port as sni (the route's first hostname when empty), reading
// the certificate a client gets. UDP has nothing to connect to.
func (m *Manager) Connect(ctx context.Context, r *lb.Route, sni string) *lb.PortConnect {
	out := &lb.PortConnect{}
	if r.Kind != lb.KindTCP {
		out.Note = "UDP has no connection to open: send a packet to the port from outside"
		return out
	}
	out.Backends = make([]lb.BackendDial, len(r.Backends))
	var wg sync.WaitGroup
	for i, b := range r.Backends {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(ctx, connectTimeout)
			defer cancel()
			start := time.Now()
			d := lb.BackendDial{Address: b.Address}
			conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", b.Address)
			d.Millis = time.Since(start).Milliseconds()
			if err != nil {
				d.Error = err.Error()
			} else {
				d.OK = true
				conn.Close()
			}
			out.Backends[i] = d
		}()
	}
	wg.Wait()

	if r.TLS == lb.TLSNone || r.TLS == "" {
		return out
	}
	if s, err := m.db.GetLBSettings(); err == nil && !s.Active() {
		out.Note = "The load balancer is off: no TLS handshake through the gateway"
		return out
	}
	if sni == "" && len(r.Hostnames) > 0 {
		sni = lb.CheckName(r.Hostnames[0])
	}
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	now := time.Now()
	sc := lb.ServedCertificate{Hostname: sni, Port: r.ListenPort, CheckedAt: now.UTC()}
	leaf, err := HandshakeLeaf(ctx, m.PortAddress(r.ListenPort), sni, r.Options.StartTLS == lb.StartTLSPostgres)
	if err != nil {
		sc.Missing, sc.Error = true, err.Error()
	} else {
		certs, _ := m.db.ListLBCertificates(nil)
		sc = lb.Describe(sni, leaf, certs, now)
		sc.Port = r.ListenPort
	}
	out.Certificate = &sc
	return out
}
