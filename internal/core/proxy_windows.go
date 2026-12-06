//go:build windows

package core

import (
	"os"
	"strings"
	"syscall"
	"unsafe"
)

var (
	advapi32            = syscall.NewLazyDLL("advapi32.dll")
	procRegOpenKeyExW   = advapi32.NewProc("RegOpenKeyExW")
	procRegQueryValueEx = advapi32.NewProc("RegQueryValueExW")
	procRegCloseKey     = advapi32.NewProc("RegCloseKey")
)

const (
	hkeyCurrentUser = uintptr(0x80000001)
	keyQueryValue   = 0x0001
	regSZ           = 1
	regExpandSZ     = 2
	regDword        = 4
)

func platformSystemProxy() string {
	return windowsSystemProxy()
}

func envProxyURL() string {
	for _, name := range []string{"HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy", "HTTP_PROXY", "http_proxy"} {
		if value := strings.TrimSpace(os.Getenv(name)); value != "" {
			if _, err := parseAndValidateProxyURL(value); err == nil {
				return value
			}
		}
	}
	return ""
}

func windowsSystemProxy() string {
	subkey, err := syscall.UTF16PtrFromString(`Software\Microsoft\Windows\CurrentVersion\Internet Settings`)
	if err != nil {
		return ""
	}
	var handle uintptr
	r1, _, _ := procRegOpenKeyExW.Call(hkeyCurrentUser, uintptr(unsafe.Pointer(subkey)), 0, keyQueryValue, uintptr(unsafe.Pointer(&handle)))
	if r1 != 0 {
		return ""
	}
	defer procRegCloseKey.Call(handle)

	enableName, _ := syscall.UTF16PtrFromString("ProxyEnable")
	var valType uint32
	var enabled uint32
	size := uint32(unsafe.Sizeof(enabled))
	r1, _, _ = procRegQueryValueEx.Call(handle, uintptr(unsafe.Pointer(enableName)), 0, uintptr(unsafe.Pointer(&valType)), uintptr(unsafe.Pointer(&enabled)), uintptr(unsafe.Pointer(&size)))
	if r1 != 0 || valType != regDword || enabled == 0 {
		return ""
	}

	serverName, _ := syscall.UTF16PtrFromString("ProxyServer")
	var bufBytes uint32
	r1, _, _ = procRegQueryValueEx.Call(handle, uintptr(unsafe.Pointer(serverName)), 0, uintptr(unsafe.Pointer(&valType)), 0, uintptr(unsafe.Pointer(&bufBytes)))
	if r1 != 0 || (valType != regSZ && valType != regExpandSZ) || bufBytes == 0 || bufBytes > 8192 {
		return ""
	}
	buf := make([]uint16, bufBytes/2+1)
	r1, _, _ = procRegQueryValueEx.Call(handle, uintptr(unsafe.Pointer(serverName)), 0, uintptr(unsafe.Pointer(&valType)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&bufBytes)))
	if r1 != 0 {
		return ""
	}
	return parseWindowsProxyServer(syscall.UTF16ToString(buf))
}

func parseWindowsProxyServer(server string) string {
	server = strings.TrimSpace(server)
	if server == "" {
		return ""
	}
	if _, err := parseAndValidateProxyURL(server); err == nil {
		return server
	}
	if !strings.Contains(server, "=") {
		return "http://" + server
	}
	entries := make(map[string]string)
	for _, item := range strings.Split(server, ";") {
		if name, address, ok := strings.Cut(strings.TrimSpace(item), "="); ok {
			entries[strings.ToLower(strings.TrimSpace(name))] = strings.TrimSpace(address)
		}
	}
	for _, name := range []string{"https", "http"} {
		if address := entries[name]; address != "" {
			candidate := address
			if !strings.Contains(candidate, "://") {
				candidate = "http://" + candidate
			}
			if _, err := parseAndValidateProxyURL(candidate); err == nil {
				return candidate
			}
		}
	}
	for _, name := range []string{"socks5", "socks"} {
		if address := entries[name]; address != "" {
			candidate := address
			if !strings.Contains(candidate, "://") {
				candidate = "socks5://" + candidate
			}
			if _, err := parseAndValidateProxyURL(candidate); err == nil {
				return candidate
			}
		}
	}
	return ""
}
