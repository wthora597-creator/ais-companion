//go:build mag

package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Mag1cFall/AIStudio2API/internal/aistudio"
	"github.com/Mag1cFall/AIStudio2API/internal/camoufoxnative"
	"github.com/Mag1cFall/AIStudio2API/internal/egress"
)

func TestMemoryStorageNeverWritesPlaintext(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, aistudio.StorageStateName)
	initial := aistudio.StorageState{
		Cookies: []aistudio.StateCookie{
			{Name: "__Secure-1PSID", Value: "canary-secret-psid", Domain: ".google.com", Path: "/", Expires: -1, Secure: true},
			{Name: "SAPISID", Value: "canary-secret-sapisid", Domain: ".google.com", Path: "/", Expires: -1, Secure: true},
		},
	}
	aistudio.CompanionRegisterMemoryStorage(path, initial)
	defer aistudio.CompanionUnregisterMemoryStorage(path)

	loaded, err := aistudio.LoadStorageState(path)
	if err != nil || len(loaded.Cookies) != 2 || loaded.Cookies[0].Value != "canary-secret-psid" {
		t.Fatalf("unexpected memory storage load: %v %#v", err, loaded)
	}
	loaded.Cookies = append(loaded.Cookies, aistudio.StateCookie{
		Name: "SIDCC", Value: "rotated-canary-sidcc", Domain: ".google.com", Path: "/", Expires: -1, Secure: true,
	})
	if err := aistudio.WriteStorageState(path, loaded); err != nil {
		t.Fatalf("memory storage write failed: %v", err)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatalf("plaintext storage-state.json must never be written to disk: %v", statErr)
	}
	reloaded, err := aistudio.LoadStorageState(path)
	if err != nil || len(reloaded.Cookies) != 3 || reloaded.Cookies[2].Value != "rotated-canary-sidcc" {
		t.Fatalf("rotated cookies not preserved in memory: %v %#v", err, reloaded)
	}
	aistudio.CompanionUnregisterMemoryStorage(path)
	if _, err := aistudio.LoadStorageState(path); err == nil {
		t.Fatal("unregistered storage should not load")
	}
}

func TestChatModelFilter(t *testing.T) {
	models := []aistudio.Model{
		{ID: "gemini-2.5-pro", Capabilities: map[string]bool{"chat_model": true}, Methods: []string{"generateContent"}},
		{ID: "gemini-2.5-flash", Capabilities: map[string]bool{"chat_model": true}, Methods: []string{"generateContent"}},
		{ID: "imagen-4.0-generate-001", Capabilities: map[string]bool{"image_route": true}, Methods: []string{"generateContent"}},
		{ID: "veo-3.0-generate", Capabilities: map[string]bool{"video_route": true}, Methods: []string{"generateContent"}},
		{ID: "gemini-2.5-flash-tts", Capabilities: map[string]bool{"speech_route": true}, Methods: []string{"generateContent"}},
		{ID: "gemini-old-retired", Stage: "RETIRED", Capabilities: map[string]bool{"chat_model": true}, Methods: []string{"generateContent"}},
	}
	filtered := aistudio.CompanionFilterChatModels(models)
	if len(filtered) != 2 || filtered[0].ID != "gemini-2.5-pro" || filtered[1].ID != "gemini-2.5-flash" {
		t.Fatalf("unexpected filtered chat models: %#v", filtered)
	}
}

func TestResolveAccountEnvironmentNeverFallsBackToBareUTC(t *testing.T) {
	orig := egressEnvironmentFunc
	t.Cleanup(func() { egressEnvironmentFunc = orig })

	// 1. Live egress lookup wins over host fallback.
	egressEnvironmentFunc = func(_ context.Context, _ string, _ string, _ string) (egress.Exit, error) {
		return egress.Exit{IP: "203.0.113.10", Country: "JP", Timezone: "Asia/Tokyo", Locale: "ja-JP"}, nil
	}
	loc, tz := resolveAccountEnvironment(context.Background(), "http://127.0.0.1:7890", RuntimeConfig{
		Locale:   "zh-Hans-CN",
		Timezone: "Asia/Shanghai",
	})
	if loc != "ja-JP" || tz != "Asia/Tokyo" {
		t.Fatalf("egress win mismatch: got locale=%q timezone=%q", loc, tz)
	}

	// 2. When egress lookup fails, host Android/Windows hints take priority over OS UTC fallback.
	egressEnvironmentFunc = func(_ context.Context, _ string, _ string, _ string) (egress.Exit, error) {
		return egress.Exit{Locale: "en-US", Timezone: "UTC"}, errors.New("lookup unavailable")
	}
	loc, tz = resolveAccountEnvironment(context.Background(), "", RuntimeConfig{
		Locale:   "zh-Hans-CN",
		Timezone: "Asia/Shanghai",
	})
	if loc != "zh-CN" || tz != "Asia/Shanghai" {
		t.Fatalf("host fallback mismatch: got locale=%q timezone=%q", loc, tz)
	}

	// 3. When egress lookup fails and host hints are empty, valid OS fallback is used.
	egressEnvironmentFunc = func(_ context.Context, _ string, _ string, _ string) (egress.Exit, error) {
		return egress.Exit{Locale: "zh-CN", Timezone: "Asia/Shanghai"}, errors.New("lookup unavailable")
	}
	loc, tz = resolveAccountEnvironment(context.Background(), "", RuntimeConfig{})
	if loc != "zh-CN" || tz != "Asia/Shanghai" {
		t.Fatalf("OS fallback mismatch: got locale=%q timezone=%q", loc, tz)
	}

	// 4. Bare UTC/GMT aliases are rejected at every layer so WAA never runs in UTC.
	for _, bare := range []string{"UTC", "Etc/UTC", "GMT", "Etc/GMT+0", "Local", "Invalid/Zone"} {
		egressEnvironmentFunc = func(_ context.Context, _ string, _ string, _ string) (egress.Exit, error) {
			return egress.Exit{Locale: "C", Timezone: bare}, nil
		}
		loc, tz = resolveAccountEnvironment(context.Background(), "", RuntimeConfig{Locale: "und", Timezone: bare})
		if loc != defaultFallbackLocale || tz != defaultFallbackTimezone {
			t.Fatalf("bare zone %q should fall back to regional default, got locale=%q timezone=%q", bare, loc, tz)
		}
	}

	// 5. Regional UTC+0 timezones (e.g. Europe/London) are preserved.
	egressEnvironmentFunc = func(_ context.Context, _ string, _ string, _ string) (egress.Exit, error) {
		return egress.Exit{IP: "203.0.113.20", Country: "GB", Timezone: "Europe/London", Locale: "en-GB"}, nil
	}
	snap := resolveAccountEnvironmentDetail(context.Background(), "", RuntimeConfig{})
	if snap.Locale != "en-GB" || snap.Timezone != "Europe/London" ||
		snap.LocaleSource != "egress" || snap.TimezoneSource != "egress" {
		t.Fatalf("regional UTC+0 detail mismatch: %+v", snap)
	}

	// 6. Source attribution accurately distinguishes host, os, and fallback paths.
	egressEnvironmentFunc = func(_ context.Context, _ string, _ string, _ string) (egress.Exit, error) {
		return egress.Exit{Locale: "zh-CN", Timezone: "Asia/Shanghai"}, errors.New("offline")
	}
	hostSnap := resolveAccountEnvironmentDetail(context.Background(), "", RuntimeConfig{
		Locale:   "ja-JP",
		Timezone: "Asia/Tokyo",
	})
	if hostSnap.LocaleSource != "host" || hostSnap.TimezoneSource != "host" {
		t.Fatalf("expected host sources, got %+v", hostSnap)
	}
	osSnap := resolveAccountEnvironmentDetail(context.Background(), "", RuntimeConfig{})
	if osSnap.LocaleSource != "os" || osSnap.TimezoneSource != "os" {
		t.Fatalf("expected os sources, got %+v", osSnap)
	}
	egressEnvironmentFunc = func(_ context.Context, _ string, _ string, _ string) (egress.Exit, error) {
		return egress.Exit{Locale: "C", Timezone: "UTC"}, errors.New("offline")
	}
	fbSnap := resolveAccountEnvironmentDetail(context.Background(), "", RuntimeConfig{Locale: "und", Timezone: "GMT"})
	if fbSnap.LocaleSource != "fallback" || fbSnap.TimezoneSource != "fallback" ||
		fbSnap.Timezone != defaultFallbackTimezone || fbSnap.Locale != defaultFallbackLocale {
		t.Fatalf("expected fallback sources, got %+v", fbSnap)
	}
}

func TestOnlineRuntimeRefreshEnvironmentOnChange(t *testing.T) {
	origEgress := egressEnvironmentFunc
	origWorker := newSpiderMonkeyWorkerFunc
	t.Cleanup(func() {
		egressEnvironmentFunc = origEgress
		newSpiderMonkeyWorkerFunc = origWorker
	})

	var rebuildCalls []camoufoxnative.Options
	var workerErr error
	newSpiderMonkeyWorkerFunc = func(_ context.Context, _ string, opts camoufoxnative.Options) (*aistudio.NativeWorker, error) {
		rebuildCalls = append(rebuildCalls, opts)
		return nil, workerErr
	}

	acct := &aistudio.Account{
		ID:     "acct-env-test",
		Config: aistudio.DefaultAccountConfig("acct-env-test"),
	}
	acct.Config.Locale = "ja-JP"
	acct.Config.Timezone = "Asia/Tokyo"
	rt := &onlineAccountRuntime{
		account: acct,
		provider: &singleWorkerProvider{
			accountID:   acct.ID,
			storagePath: "/mem/storage.json",
			proxy:       "http://127.0.0.1:7890",
			locale:      "ja-JP",
			timezone:    "Asia/Tokyo",
		},
		runtimeCfg: RuntimeConfig{Locale: "zh-Hans-CN", Timezone: "Asia/Shanghai"},
		env: EnvironmentSnapshot{
			Locale:         "ja-JP",
			Timezone:       "Asia/Tokyo",
			LocaleSource:   "egress",
			TimezoneSource: "egress",
		},
	}

	// 1. Same egress -> no rebuild.
	egressEnvironmentFunc = func(_ context.Context, _ string, _ string, _ string) (egress.Exit, error) {
		return egress.Exit{Country: "JP", Timezone: "Asia/Tokyo", Locale: "ja-JP"}, nil
	}
	_, rebuilt, err := rt.refreshEnvironmentOnChange(context.Background(), time.Second, time.Second)
	if err != nil || rebuilt || len(rebuildCalls) != 0 {
		t.Fatalf("expected no rebuild when egress unchanged, rebuilt=%v err=%v calls=%d", rebuilt, err, len(rebuildCalls))
	}

	// 2. Temporary geoip failure -> must NOT downgrade active egress env to host fallback.
	egressEnvironmentFunc = func(_ context.Context, _ string, _ string, _ string) (egress.Exit, error) {
		return egress.Exit{Locale: "en-US", Timezone: "UTC"}, errors.New("geoip timeout")
	}
	_, rebuilt, err = rt.refreshEnvironmentOnChange(context.Background(), time.Second, time.Second)
	if err != nil || rebuilt || len(rebuildCalls) != 0 {
		t.Fatalf("geoip outage must not rebuild/downgrade worker, rebuilt=%v err=%v calls=%d", rebuilt, err, len(rebuildCalls))
	}
	if got := rt.RuntimeEnvironment(); got.Timezone != "Asia/Tokyo" || got.TimezoneSource != "egress" {
		t.Fatalf("active egress env mutated on outage: %+v", got)
	}

	// 3. Hot-switch VPN node to US -> rebuilds worker with America/Los_Angeles & updates env/account.
	egressEnvironmentFunc = func(_ context.Context, _ string, _ string, _ string) (egress.Exit, error) {
		return egress.Exit{Country: "US", Timezone: "America/Los_Angeles", Locale: "en-US"}, nil
	}
	_, rebuilt, err = rt.refreshEnvironmentOnChange(context.Background(), time.Second, time.Second)
	if err != nil || !rebuilt || len(rebuildCalls) != 1 {
		t.Fatalf("expected rebuild on VPN country change, rebuilt=%v err=%v calls=%d", rebuilt, err, len(rebuildCalls))
	}
	if rebuildCalls[0].Timezone != "America/Los_Angeles" || rebuildCalls[0].Locale != "en-US" {
		t.Fatalf("unexpected rebuild options: %+v", rebuildCalls[0])
	}
	if got := rt.RuntimeEnvironment(); got.Timezone != "America/Los_Angeles" || got.Locale != "en-US" || got.TimezoneSource != "egress" {
		t.Fatalf("runtime env not updated after rebuild: %+v", got)
	}
	if acct.Config.Timezone != "America/Los_Angeles" || acct.Config.Locale != "en-US" {
		t.Fatalf("account config not updated after rebuild: %+v", acct.Config)
	}

	// 4. Rebuild failure preserves previous working environment untouched.
	workerErr = errors.New("boot failed")
	egressEnvironmentFunc = func(_ context.Context, _ string, _ string, _ string) (egress.Exit, error) {
		return egress.Exit{Country: "SG", Timezone: "Asia/Singapore", Locale: "en-SG"}, nil
	}
	_, rebuilt, err = rt.refreshEnvironmentOnChange(context.Background(), time.Second, time.Second)
	if err == nil || rebuilt {
		t.Fatalf("expected error on worker rebuild failure, rebuilt=%v err=%v", rebuilt, err)
	}
	if got := rt.RuntimeEnvironment(); got.Timezone != "America/Los_Angeles" || got.Locale != "en-US" {
		t.Fatalf("env should remain unchanged after failed rebuild: %+v", got)
	}
}
