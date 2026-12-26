package tools

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
)

var errNetworkDenied = errors.New("网络访问权限拒绝")

// IsGlobalUnicast also includes shared, documentation and reserved space.
var globalIPv6 = netip.MustParsePrefix("2000::/3")
var specialNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

type hostNetwork struct {
	private      []netip.Prefix
	invalidCIDRs int
	lookup       func(context.Context, string, string) ([]netip.Addr, error)
	dial         func(context.Context, string, string) (net.Conn, error)
}

func newHostNetwork() *hostNetwork {
	p := &hostNetwork{lookup: net.DefaultResolver.LookupNetIP, dial: (&net.Dialer{Timeout: fetchTimeout}).DialContext}
	for s := range strings.SplitSeq(os.Getenv("AXONCODE_WEB_PRIVATE_CIDRS"), ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(s)
		if err != nil {
			p.invalidCIDRs++
			continue
		}
		p.private = append(p.private, prefix)
	}
	return p
}

func (p *hostNetwork) allows(ip netip.Addr) bool {
	if !ip.IsGlobalUnicast() || ip.Zone() != "" {
		return false
	}
	if ip.IsPrivate() {
		for _, prefix := range p.private {
			if prefix.Contains(ip) {
				return true
			}
		}
		return false
	}
	if ip.Is6() && !globalIPv6.Contains(ip) {
		return false
	}
	for _, prefix := range specialNetworks {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

// RoundTrip runs for every hop. Keep the original URL for Host and TLS,
// but only dial the checked addresses. Never delegate DNS to a proxy.
func (p *hostNetwork) RoundTrip(req *http.Request) (*http.Response, error) {
	u := req.URL
	if (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Hostname() == "" {
		return nil, fmt.Errorf("%w: 仅允许不含凭据的 HTTP(S) URL", errNetworkDenied)
	}
	ips, err := p.lookup(req.Context(), "ip", u.Hostname())
	if err != nil {
		return nil, fmt.Errorf("目标地址解析失败: %w", err)
	}
	if len(ips) == 0 {
		return nil, errors.New("目标地址解析失败: 无地址")
	}
	for _, ip := range ips {
		if !p.allows(ip.Unmap()) {
			if p.invalidCIDRs > 0 {
				return nil, fmt.Errorf("%w: %s；AXONCODE_WEB_PRIVATE_CIDRS 含 %d 个无效网段，请检查 CIDR 格式", errNetworkDenied, u.Hostname(), p.invalidCIDRs)
			}
			return nil, fmt.Errorf("%w: %s", errNetworkDenied, u.Hostname())
		}
	}
	tr := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		_, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		for _, ip := range ips {
			var c net.Conn
			c, err = p.dial(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
			if err == nil {
				return c, nil
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
		}
		return nil, err
	}}
	return tr.RoundTrip(req)
}
