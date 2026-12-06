package core

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type ProxyMode string

const (
	ProxyModeSystem ProxyMode = "system"
	ProxyModeDirect ProxyMode = "direct"
	ProxyModeHTTP   ProxyMode = "http"
	ProxyModeSOCKS5 ProxyMode = "socks5"
)

// ProxyConfig describes application-layer outbound proxy settings.
// Username and Password must only be stored in platform encrypted storage
// and must never be written to logs or exported diagnostics.
type ProxyConfig struct {
	Mode            ProxyMode `json:"mode"`
	Scheme          string    `json:"scheme,omitempty"`
	Host            string    `json:"host,omitempty"`
	Port            int       `json:"port,omitempty"`
	Username        string    `json:"username,omitempty"`
	Password        string    `json:"password,omitempty"`
	SystemProxyHint string    `json:"system_proxy_hint,omitempty"`
}

// RedactedProxyConfig is safe to expose to UI status views and diagnostics.
type RedactedProxyConfig struct {
	Mode             ProxyMode `json:"mode"`
	Scheme           string    `json:"scheme,omitempty"`
	Host             string    `json:"host,omitempty"`
	Port             int       `json:"port,omitempty"`
	HasAuth          bool      `json:"has_auth"`
	EffectiveMode    string    `json:"effective_mode"`
	RedactedEndpoint string    `json:"redacted_endpoint,omitempty"`
}

// ProxyCheckResult describes the outcome of a manual connectivity test.
type ProxyCheckResult struct {
	OK               bool   `json:"ok"`
	EffectiveMode    string `json:"effective_mode"`
	RedactedEndpoint string `json:"redacted_endpoint,omitempty"`
	LatencyMs        int64  `json:"latency_ms"`
	ErrorCode        string `json:"error_code,omitempty"`
	Message          string `json:"message"`
}

// DefaultProxyConfig returns the default follow-system proxy configuration.
func DefaultProxyConfig() ProxyConfig {
	return ProxyConfig{Mode: ProxyModeSystem}
}

// Normalized returns a copy with canonical lower-case mode/scheme and trimmed host.
func (c ProxyConfig) Normalized() ProxyConfig {
	out := c
	mode := ProxyMode(strings.ToLower(strings.TrimSpace(string(c.Mode))))
	if mode == "https" {
		mode = ProxyModeHTTP
		out.Scheme = "https"
	}
	if mode == "" {
		mode = ProxyModeSystem
	}
	out.Mode = mode
	out.Scheme = strings.ToLower(strings.TrimSpace(out.Scheme))
	out.Host = strings.TrimSpace(out.Host)
	out.SystemProxyHint = strings.TrimSpace(out.SystemProxyHint)
	if out.Mode == ProxyModeHTTP && out.Scheme == "" {
		out.Scheme = "http"
	}
	if out.Mode == ProxyModeSOCKS5 {
		out.Scheme = "socks5"
	}
	return out
}

// ValidateProxyConfig checks proxy configuration syntax and supported schemes.
func ValidateProxyConfig(cfg ProxyConfig) error {
	c := cfg.Normalized()
	switch c.Mode {
	case ProxyModeSystem:
		if c.SystemProxyHint != "" {
			if _, err := parseAndValidateProxyURL(c.SystemProxyHint); err != nil {
				return fmt.Errorf("%w: invalid system proxy hint", ErrProxyConfig)
			}
		}
		return nil
	case ProxyModeDirect:
		return nil
	case ProxyModeHTTP:
		if c.Scheme != "http" && c.Scheme != "https" {
			return fmt.Errorf("%w: HTTP proxy scheme must be http or https", ErrProxyConfig)
		}
	case ProxyModeSOCKS5:
		if c.Scheme != "socks5" {
			return fmt.Errorf("%w: SOCKS5 proxy scheme must be socks5", ErrProxyConfig)
		}
	default:
		return fmt.Errorf("%w: unsupported proxy mode", ErrProxyConfig)
	}
	if c.Host == "" || strings.ContainsAny(c.Host, " \t\r\n/@?#[]\\") {
		return fmt.Errorf("%w: invalid proxy host", ErrProxyConfig)
	}
	if strings.Contains(c.Host, ":") {
		addr, err := netip.ParseAddr(c.Host)
		if err != nil || !addr.Is6() {
			return fmt.Errorf("%w: proxy host must not include a port", ErrProxyConfig)
		}
	}
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("%w: proxy port must be between 1 and 65535", ErrProxyConfig)
	}
	endpoint := url.URL{Scheme: c.Scheme, Host: net.JoinHostPort(c.Host, strconv.Itoa(c.Port))}
	if _, err := parseAndValidateProxyURL(endpoint.String()); err != nil {
		return err
	}
	if strings.ContainsAny(c.Username, "\r\n") || strings.ContainsAny(c.Password, "\r\n") {
		return fmt.Errorf("%w: proxy credentials contain control characters", ErrProxyConfig)
	}
	return nil
}

// ParseProxyURL converts a legacy proxy URL string into a ProxyConfig.
func ParseProxyURL(raw string) (ProxyConfig, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return DefaultProxyConfig(), nil
	}
	u, err := parseAndValidateProxyURL(trimmed)
	if err != nil {
		return ProxyConfig{}, err
	}
	scheme := strings.ToLower(u.Scheme)
	port, _ := strconv.Atoi(u.Port()) // parseAndValidateProxyURL checks explicit ports.
	if port == 0 {
		switch scheme {
		case "http":
			port = 80
		case "https":
			port = 443
		case "socks5":
			port = 1080
		}
	}
	mode := ProxyModeHTTP
	if scheme == "socks5" {
		mode = ProxyModeSOCKS5
	}
	cfg := ProxyConfig{
		Mode:   mode,
		Scheme: scheme,
		Host:   u.Hostname(),
		Port:   port,
	}
	if u.User != nil {
		cfg.Username = u.User.Username()
		cfg.Password, _ = u.User.Password()
	}
	return cfg, ValidateProxyConfig(cfg)
}

func parseAndValidateProxyURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return nil, fmt.Errorf("%w: malformed proxy URL", ErrProxyConfig)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" && scheme != "socks5" {
		return nil, fmt.Errorf("%w: proxy scheme must be http, https, or socks5", ErrProxyConfig)
	}
	if u.Port() != "" {
		port, err := strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			return nil, fmt.Errorf("%w: proxy port out of range", ErrProxyConfig)
		}
	}
	return u, nil
}

// ResolveRuntimeProxy determines the effective proxy URL for a RuntimeConfig,
// preserving clear precedence with zero double-proxying:
//  1. Explicit ProxyConfig (direct -> "", manual -> manual URL, system -> platform/env)
//  2. Legacy RuntimeConfig.Proxy string (if ProxyConfig.Mode is empty)
func ResolveRuntimeProxy(cfg RuntimeConfig) (string, error) {
	if cfg.ProxyConfig.Mode != "" || cfg.ProxyConfig.Scheme != "" || cfg.ProxyConfig.Host != "" ||
		cfg.ProxyConfig.Port != 0 || cfg.ProxyConfig.Username != "" || cfg.ProxyConfig.Password != "" ||
		cfg.ProxyConfig.SystemProxyHint != "" {
		return ResolveProxyConfig(cfg.ProxyConfig)
	}
	if trimmed := strings.TrimSpace(cfg.Proxy); trimmed != "" {
		if strings.EqualFold(trimmed, "direct") {
			return "", nil
		}
		proxy, err := ParseProxyURL(trimmed)
		if err != nil {
			return "", err
		}
		return ResolveProxyConfig(proxy)
	}
	return ResolveProxyConfig(DefaultProxyConfig())
}

// ResolveProxyConfig returns the normalized outbound proxy URL (including
// credentials if set) or "" for direct connections.
func ResolveProxyConfig(cfg ProxyConfig) (string, error) {
	if err := ValidateProxyConfig(cfg); err != nil {
		return "", err
	}
	c := cfg.Normalized()
	switch c.Mode {
	case ProxyModeDirect:
		return "", nil
	case ProxyModeHTTP, ProxyModeSOCKS5:
		u := &url.URL{
			Scheme: c.Scheme,
			Host:   net.JoinHostPort(c.Host, strconv.Itoa(c.Port)),
		}
		if c.Username != "" || c.Password != "" {
			u.User = url.UserPassword(c.Username, c.Password)
		}
		return u.String(), nil
	default:
		// ProxyModeSystem precedence:
		// 1. Platform system proxy hint (e.g. Android system HTTP proxy)
		// 2. OS system proxy (Windows WinINet registry)
		// 3. Process environment proxy (HTTPS_PROXY / ALL_PROXY / HTTP_PROXY)
		if c.SystemProxyHint != "" {
			parsed, err := ParseProxyURL(c.SystemProxyHint)
			if err != nil {
				return "", err
			}
			return ResolveProxyConfig(parsed)
		}
		if sys := platformSystemProxy(); sys != "" {
			if parsed, err := ParseProxyURL(sys); err == nil {
				if resolved, err := ResolveProxyConfig(parsed); err == nil {
					return resolved, nil
				}
			}
		}
		if env := envProxyURL(); env != "" {
			if parsed, err := ParseProxyURL(env); err == nil {
				if resolved, err := ResolveProxyConfig(parsed); err == nil {
					return resolved, nil
				}
			}
		}
		return "", nil
	}
}

// RedactProxyURL strips any embedded credentials from a proxy URL.
func RedactProxyURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	clean := &url.URL{
		Scheme: strings.ToLower(u.Scheme),
		Host:   u.Host,
	}
	return clean.String()
}

// RedactProxyConfig produces a credential-free snapshot of ProxyConfig.
func RedactProxyConfig(cfg ProxyConfig) RedactedProxyConfig {
	c := cfg.Normalized()
	out := RedactedProxyConfig{
		Mode:    c.Mode,
		Scheme:  c.Scheme,
		Host:    c.Host,
		Port:    c.Port,
		HasAuth: c.Username != "" || c.Password != "",
	}
	resolved, err := ResolveProxyConfig(c)
	if err != nil {
		out.EffectiveMode = "invalid"
		return out
	}
	if resolved == "" {
		out.EffectiveMode = "direct"
		return out
	}
	u, err := url.Parse(resolved)
	if err == nil {
		out.EffectiveMode = strings.ToLower(u.Scheme)
	} else {
		out.EffectiveMode = string(c.Mode)
	}
	out.RedactedEndpoint = RedactProxyURL(resolved)
	return out
}

// TestProxyConnection validates cfg and probes TCP (+ SOCKS5 greeting/auth or
// HTTPS proxy TLS) reachability without leaking credentials.
func TestProxyConnection(ctx context.Context, cfg ProxyConfig) ProxyCheckResult {
	start := time.Now()
	if err := ValidateProxyConfig(cfg); err != nil {
		return ProxyCheckResult{
			OK:        false,
			ErrorCode: "proxy_config_error",
			Message:   "代理配置格式无效，请检查协议类型、主机地址与端口（1-65535）。",
		}
	}
	resolved, err := ResolveProxyConfig(cfg)
	if err != nil {
		return ProxyCheckResult{
			OK:        false,
			ErrorCode: "proxy_config_error",
			Message:   "代理配置解析失败，请检查代理设置。",
		}
	}
	if resolved == "" {
		return ProxyCheckResult{
			OK:            true,
			EffectiveMode: "direct",
			LatencyMs:     time.Since(start).Milliseconds(),
			Message:       "当前为直连模式（不使用应用层代理）。",
		}
	}
	u, err := url.Parse(resolved)
	if err != nil || u.Hostname() == "" {
		return ProxyCheckResult{
			OK:        false,
			ErrorCode: "proxy_config_error",
			Message:   "代理地址格式无效。",
		}
	}
	port := u.Port()
	if port == "" {
		switch strings.ToLower(u.Scheme) {
		case "https":
			port = "443"
		case "socks5":
			port = "1080"
		default:
			port = "80"
		}
	}
	target := net.JoinHostPort(u.Hostname(), port)
	redacted := RedactProxyURL(resolved)
	dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	var d net.Dialer
	conn, err := d.DialContext(dialCtx, "tcp", target)
	if err != nil {
		return ProxyCheckResult{
			OK:               false,
			EffectiveMode:    strings.ToLower(u.Scheme),
			RedactedEndpoint: redacted,
			LatencyMs:        time.Since(start).Milliseconds(),
			ErrorCode:        "proxy_connect_error",
			Message:          "无法连接到代理服务器，请确认代理已启动且地址端口正确。",
		}
	}
	defer conn.Close()
	stopOnCancel := context.AfterFunc(dialCtx, func() { _ = conn.Close() })
	defer stopOnCancel()
	if deadline, ok := dialCtx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}

	switch strings.ToLower(u.Scheme) {
	case "socks5":
		if err := probeSOCKS5Handshake(conn, u.User); err != nil {
			code := "proxy_connect_error"
			msg := "SOCKS5 代理握手失败，请确认目标端口为 SOCKS5 服务。"
			if errors.Is(err, errProxyAuthFailed) {
				msg = "SOCKS5 代理认证失败，请检查用户名与密码。"
			}
			return ProxyCheckResult{
				OK:               false,
				EffectiveMode:    "socks5",
				RedactedEndpoint: redacted,
				LatencyMs:        time.Since(start).Milliseconds(),
				ErrorCode:        code,
				Message:          msg,
			}
		}
	case "https":
		tlsConn := tls.Client(conn, &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12})
		if err := tlsConn.HandshakeContext(dialCtx); err != nil {
			return ProxyCheckResult{
				OK:               false,
				EffectiveMode:    "https",
				RedactedEndpoint: redacted,
				LatencyMs:        time.Since(start).Milliseconds(),
				ErrorCode:        "proxy_connect_error",
				Message:          "HTTPS 代理 TLS 握手失败，请确认协议类型（普通代理通常为 HTTP 而非 HTTPS）。",
			}
		}
	}

	message := "代理服务器连接正常。"
	if u.Scheme == "http" || u.Scheme == "https" {
		message = "代理端口可连接。此检查未验证 HTTP 代理转发。"
	}
	return ProxyCheckResult{
		OK:               true,
		EffectiveMode:    strings.ToLower(u.Scheme),
		RedactedEndpoint: redacted,
		LatencyMs:        time.Since(start).Milliseconds(),
		Message:          message,
	}
}

var errProxyAuthFailed = errors.New("proxy authentication failed")

func probeSOCKS5Handshake(conn net.Conn, user *url.Userinfo) error {
	methods := []byte{0x00}
	var username, password string
	if user != nil {
		username = user.Username()
		password, _ = user.Password()
		if username != "" || password != "" {
			methods = []byte{0x02, 0x00}
		}
	}
	greeting := append([]byte{0x05, byte(len(methods))}, methods...)
	if _, err := conn.Write(greeting); err != nil {
		return err
	}
	var reply [2]byte
	if _, err := io.ReadFull(conn, reply[:]); err != nil {
		return err
	}
	if reply[0] != 0x05 {
		return errors.New("not socks5")
	}
	switch reply[1] {
	case 0x00:
		return nil
	case 0x02:
		if len(username) > 255 || len(password) > 255 {
			return errProxyAuthFailed
		}
		buf := make([]byte, 0, 3+len(username)+len(password))
		buf = append(buf, 0x01, byte(len(username)))
		buf = append(buf, username...)
		buf = append(buf, byte(len(password)))
		buf = append(buf, password...)
		if _, err := conn.Write(buf); err != nil {
			return err
		}
		var authReply [2]byte
		if _, err := io.ReadFull(conn, authReply[:]); err != nil {
			return err
		}
		if authReply[1] != 0x00 {
			return errProxyAuthFailed
		}
		return nil
	default:
		return errProxyAuthFailed
	}
}
