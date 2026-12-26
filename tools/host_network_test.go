package tools

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestHostNetworkEveryHop(t *testing.T) {
	for _, tc := range []struct {
		name, host, redirect string
		sends                int
		denied               bool
	}{
		{"public", "docs", "", 1, false},
		{"private", "internal", "", 0, true},
		{"mixed DNS", "mixed", "", 0, true},
		{"redirect denied", "docs", "http://internal/next", 1, true},
		{"credentials", "user@docs", "", 0, true},
		{"redirect scheme", "docs", "ftp://other/next", 1, true},
		{"redirect credentials", "docs", "http://user@other/next", 1, true},
		{"redirect allowed", "docs", "http://other/next", 2, false},
		{"same host rebind", "docs", "http://docs/next", 1, true},
		{"DNS failure", "unknown", "", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AXONCODE_WEB_PRIVATE_CIDRS", "")
			p := newHostNetwork()
			var lookups, sends, dials atomic.Int32
			public := netip.MustParseAddr("8.8.8.8")
			private := netip.MustParseAddr("10.1.2.3")
			p.lookup = func(_ context.Context, _, host string) ([]netip.Addr, error) {
				n := lookups.Add(1)
				switch host {
				case "mixed":
					return []netip.Addr{public, private}, nil
				case "internal":
					return []netip.Addr{private}, nil
				case "unknown":
					return nil, errors.New("offline")
				case "docs":
					if n > 1 {
						return []netip.Addr{private}, nil
					}
				}
				return []netip.Addr{public}, nil
			}
			p.dial = func(_ context.Context, _, addr string) (net.Conn, error) {
				dials.Add(1)
				if addr != "8.8.8.8:80" {
					return nil, fmt.Errorf("unexpected dial %s", addr)
				}
				client, server := net.Pipe()
				go func() {
					defer server.Close()
					req, err := http.ReadRequest(bufio.NewReader(server))
					if err != nil {
						return
					}
					if req.Host != "docs" && req.Host != "other" {
						return
					}
					if sends.Add(1) == 1 && tc.redirect != "" {
						fmt.Fprintf(server, "HTTP/1.1 302 Found\r\nLocation: %s\r\nContent-Length: 0\r\n\r\n", tc.redirect)
					} else {
						fmt.Fprint(server, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
					}
				}()
				return client, nil
			}
			client := http.Client{Transport: p, Timeout: 2 * time.Second}
			resp, err := client.Get("http://" + tc.host + "/")
			if resp != nil {
				resp.Body.Close()
			}
			if errors.Is(err, errNetworkDenied) != tc.denied || int(sends.Load()) != tc.sends || int(dials.Load()) != tc.sends {
				t.Fatalf("err=%v sends=%d dials=%d", err, sends.Load(), dials.Load())
			}
			if tc.host == "unknown" {
				if err == nil || !strings.Contains(err.Error(), "解析失败") {
					t.Fatal(err)
				}
			} else if !tc.denied && err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestHostNetworkPrivateScope(t *testing.T) {
	t.Setenv("AXONCODE_WEB_PRIVATE_CIDRS", "10.2.0.0/16, invalid, fd12::/32")
	p := newHostNetwork()
	for _, s := range []string{"10.2.3.4", "fd12::1", "2606:4700:4700::1111"} {
		if !p.allows(netip.MustParseAddr(s)) {
			t.Errorf("denied %s", s)
		}
	}
	for _, s := range []string{"127.0.0.1", "::1", "::", "169.254.169.254", "fe80::1", "100.64.0.1", "0.0.0.0", "192.168.2.1", "10.3.0.1", "fd13::1", "224.0.0.1", "64:ff9b::a00:1", "198.18.0.1", "::ffff:127.0.0.1"} {
		if p.allows(netip.MustParseAddr(s).Unmap()) {
			t.Errorf("allowed %s", s)
		}
	}
}

func TestWebToolErrors(t *testing.T) {
	client := getBingClient()
	t.Setenv("AXONCODE_WEB_PRIVATE_CIDRS", "bad,10.1.0.0/16")
	denied := WebFetch(map[string]any{"url": "http://127.0.0.1/"})
	if denied.Success || !strings.Contains(denied.Output, errNetworkDenied.Error()) || !strings.Contains(denied.Output, "AXONCODE_WEB_PRIVATE_CIDRS") {
		t.Fatal(denied.Output)
	}
	original, previousWarm := client.Transport, warmed
	t.Cleanup(func() { client.Transport = original; warmed = previousWarm })
	warmed = map[string]bool{"cn.bing.com": true, "www.bing.com": true}
	network := newHostNetwork()
	client.Transport = network
	network.lookup = func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	denied = WebSearch(map[string]any{"query": "docs"})
	if denied.Success || !strings.Contains(denied.Output, errNetworkDenied.Error()) {
		t.Fatal(denied.Output)
	}
	network.lookup = func(context.Context, string, string) ([]netip.Addr, error) { return nil, errors.New("offline") }
	failed := WebSearch(map[string]any{"query": "docs"})
	if failed.Success || !strings.Contains(failed.Output, "目标地址解析失败") || strings.Contains(failed.Output, errNetworkDenied.Error()) {
		t.Fatal(failed.Output)
	}
}
