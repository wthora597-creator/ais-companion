package core

import (
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestProxyConfigValidationAndPrecedence(t *testing.T) {
	// Default system mode is valid.
	if err := ValidateProxyConfig(DefaultProxyConfig()); err != nil {
		t.Fatalf("default proxy invalid: %v", err)
	}
	// Direct mode ignores env proxy and returns empty string.
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:9999")
	got, err := ResolveProxyConfig(ProxyConfig{Mode: ProxyModeDirect})
	if err != nil || got != "" {
		t.Fatalf("direct mode should bypass env proxy, got %q err=%v", got, err)
	}

	// Manual HTTP proxy with auth takes precedence and redacts cleanly.
	manualHTTP := ProxyConfig{
		Mode:     ProxyModeHTTP,
		Scheme:   "http",
		Host:     "127.0.0.1",
		Port:     7890,
		Username: "alice",
		Password: "super-secret-password",
	}
	resolved, err := ResolveProxyConfig(manualHTTP)
	if err != nil {
		t.Fatalf("manual HTTP proxy failed: %v", err)
	}
	if resolved != "http://alice:super-secret-password@127.0.0.1:7890" {
		t.Fatalf("unexpected resolved URL: %q", resolved)
	}
	redacted := RedactProxyConfig(manualHTTP)
	if !redacted.HasAuth || redacted.EffectiveMode != "http" || redacted.RedactedEndpoint != "http://127.0.0.1:7890" {
		t.Fatalf("unexpected redacted snapshot: %#v", redacted)
	}
	if strings.Contains(redacted.RedactedEndpoint, "alice") || strings.Contains(redacted.RedactedEndpoint, "super-secret") {
		t.Fatal("proxy credentials leaked into redacted endpoint")
	}

	// Manual SOCKS5 proxy.
	manualSocks := ProxyConfig{
		Mode: ProxyModeSOCKS5,
		Host: "127.0.0.1",
		Port: 1080,
	}
	resolved, err = ResolveProxyConfig(manualSocks)
	if err != nil || resolved != "socks5://127.0.0.1:1080" {
		t.Fatalf("unexpected socks5 resolved URL: %q err=%v", resolved, err)
	}

	// SystemProxyHint takes precedence over env in system mode.
	resolved, err = ResolveProxyConfig(ProxyConfig{
		Mode:            ProxyModeSystem,
		SystemProxyHint: "http://127.0.0.1:8888",
	})
	if err != nil || resolved != "http://127.0.0.1:8888" {
		t.Fatalf("system hint precedence failed: %q err=%v", resolved, err)
	}

	// Invalid configurations rejected.
	for _, bad := range []ProxyConfig{
		{Mode: ProxyModeHTTP, Host: "", Port: 8080},
		{Mode: ProxyModeHTTP, Host: "127.0.0.1", Port: 0},
		{Mode: ProxyModeHTTP, Host: "127.0.0.1", Port: 70000},
		{Mode: ProxyModeHTTP, Scheme: "ftp", Host: "127.0.0.1", Port: 8080},
		{Mode: ProxyModeSOCKS5, Host: "bad host", Port: 1080},
		{Mode: ProxyModeHTTP, Host: "127.0.0.1", Port: 8080, Username: "bad\r\nuser"},
		{Mode: "unknown", Host: "127.0.0.1", Port: 8080},
	} {
		if err := ValidateProxyConfig(bad); err == nil {
			t.Fatalf("expected invalid proxy error for %#v", bad)
		}
	}
}

func TestSOCKS5ProxyConnectivityCheck(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	// Minimal RFC 1928 + RFC 1929 SOCKS5 test responder requiring user/pass.
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				var head [2]byte
				if _, err := io.ReadFull(c, head[:]); err != nil || head[0] != 0x05 {
					return
				}
				methods := make([]byte, head[1])
				if _, err := io.ReadFull(c, methods); err != nil {
					return
				}
				hasUserPass := false
				for _, m := range methods {
					if m == 0x02 {
						hasUserPass = true
					}
				}
				if !hasUserPass {
					_, _ = c.Write([]byte{0x05, 0xFF})
					return
				}
				_, _ = c.Write([]byte{0x05, 0x02})
				var verLen [2]byte
				if _, err := io.ReadFull(c, verLen[:]); err != nil {
					return
				}
				user := make([]byte, verLen[1])
				if _, err := io.ReadFull(c, user); err != nil {
					return
				}
				var pLen [1]byte
				if _, err := io.ReadFull(c, pLen[:]); err != nil {
					return
				}
				pass := make([]byte, pLen[0])
				if _, err := io.ReadFull(c, pass); err != nil {
					return
				}
				if string(user) == "demo" && string(pass) == "secret123" {
					_, _ = c.Write([]byte{0x01, 0x00})
				} else {
					_, _ = c.Write([]byte{0x01, 0x01})
				}
			}(conn)
		}
	}()

	port := ln.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// Valid credentials succeed and never leak secret in result.
	okRes := TestProxyConnection(ctx, ProxyConfig{
		Mode:     ProxyModeSOCKS5,
		Host:     "127.0.0.1",
		Port:     port,
		Username: "demo",
		Password: "secret123",
	})
	if !okRes.OK || okRes.EffectiveMode != "socks5" || strings.Contains(okRes.RedactedEndpoint, "secret123") {
		t.Fatalf("expected valid socks5 check, got %#v", okRes)
	}

	// Wrong credentials fail with proxy_connect_error.
	badRes := TestProxyConnection(ctx, ProxyConfig{
		Mode:     ProxyModeSOCKS5,
		Host:     "127.0.0.1",
		Port:     port,
		Username: "demo",
		Password: "wrong",
	})
	if badRes.OK || badRes.ErrorCode != "proxy_connect_error" {
		t.Fatalf("expected socks5 auth failure, got %#v", badRes)
	}
}
