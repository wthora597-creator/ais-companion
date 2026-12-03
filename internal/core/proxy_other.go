//go:build !windows

package core

import (
	"net/url"
	"os"
	"strings"
)

func platformSystemProxy() string {
	return ""
}

func envProxyURL() string {
	for _, name := range []string{"HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy", "HTTP_PROXY", "http_proxy"} {
		if value := strings.TrimSpace(os.Getenv(name)); value != "" {
			if _, err := url.Parse(value); err == nil {
				return value
			}
		}
	}
	return ""
}

func resolveProxy(explicit string) string {
	if p := strings.TrimSpace(explicit); p != "" {
		return p
	}
	return envProxyURL()
}
