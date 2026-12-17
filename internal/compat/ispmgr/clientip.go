package ispmgr

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// LoopbackProxies trusts only a reverse proxy on the same host (nginx in front of the
// panel), the default.
var LoopbackProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}

// ParseProxies reads a comma-separated list of addresses and networks.
func ParseProxies(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, f := range strings.Split(s, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		if !strings.Contains(f, "/") {
			a, err := netip.ParseAddr(f)
			if err != nil {
				return nil, err
			}
			out = append(out, netip.PrefixFrom(a, a.BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(f)
		if err != nil {
			return nil, err
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

// clientIP is the address a request comes from. Behind a trusted proxy that is what the
// proxy says (X-Real-IP, else the last X-Forwarded-For entry, the one it added);
// anyone else's headers are ignored, so they cannot pose as another address.
func clientIP(r *http.Request, trusted []netip.Prefix) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	peer = peer.Unmap()
	for _, p := range trusted {
		if !p.Contains(peer) {
			continue
		}
		v := strings.TrimSpace(r.Header.Get("X-Real-IP"))
		if v == "" {
			if xff := r.Header.Values("X-Forwarded-For"); len(xff) > 0 {
				parts := strings.Split(xff[len(xff)-1], ",")
				v = strings.TrimSpace(parts[len(parts)-1])
			}
		}
		if a, err := netip.ParseAddr(v); err == nil {
			return a.Unmap().String()
		}
		break
	}
	return peer.String()
}

type ipKey struct{}

// WithClientIP returns ctx carrying the caller's address.
func WithClientIP(ctx context.Context, ip string) context.Context {
	return context.WithValue(ctx, ipKey{}, ip)
}

// ClientIP is the caller's address ("" outside a request).
func ClientIP(ctx context.Context) string {
	ip, _ := ctx.Value(ipKey{}).(string)
	return ip
}
