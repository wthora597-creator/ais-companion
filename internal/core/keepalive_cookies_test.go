package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestComputeSessionAnchorAndNormalizeExtensionCookies(t *testing.T) {
	items := []ExtensionCookieItem{
		{Domain: ".google.com", Name: "SAPISID", Value: "ais-canary-sapisid-alpha", Path: "/", Secure: true},
		{Domain: ".google.com", Name: "__Secure-1PSID", Value: "ais-canary-1psid-alpha", Path: "/", Secure: true, HTTPOnly: true},
		{Domain: ".google.com", Name: "__Secure-1PSIDTS", Value: "ais-canary-1psidts-v1", Path: "/", Secure: true, HTTPOnly: true},
		{Domain: ".google.com", Name: "__Secure-1PSIDRTS", Value: "ais-canary-bound-rts", Path: "/", Secure: true, HTTPOnly: true},
		{Domain: ".google.com", Name: "_ga", Value: "GA1.1.noise", Path: "/"},
		{Domain: ".google.com", Name: "1P_JAR", Value: "2026-12-30", Path: "/"},
		{Domain: "example.com", Name: "OTHER", Value: "ignored", Path: "/"},
	}

	normJSON, anchor, bound, ok := NormalizeExtensionCookies(items)
	if !ok || anchor == "" {
		t.Fatalf("expected valid normalized cookies, got ok=%v anchor=%q", ok, anchor)
	}
	if !bound {
		t.Fatalf("expected deviceBound=true when __Secure-1PSIDRTS is present")
	}
	str := string(normJSON)
	if strings.Contains(str, `"_ga"`) || strings.Contains(str, `"1P_JAR"`) || strings.Contains(str, `"OTHER"`) {
		t.Fatalf("expected telemetry and non-Google cookies stripped, got %s", str)
	}

	// Verify ComputeSessionAnchor matches across Cookie-Editor JSON, StorageState JSON, and Header text
	if got := ComputeSessionAnchor(normJSON); got != anchor {
		t.Fatalf("Cookie-Editor JSON anchor mismatch: got %q want %q", got, anchor)
	}
	storageObj := []byte(`{"cookies":[{"domain":".google.com","name":"SAPISID","value":"ais-canary-sapisid-alpha"}]}`)
	if got := ComputeSessionAnchor(storageObj); got != anchor {
		t.Fatalf("StorageState JSON anchor mismatch: got %q want %q", got, anchor)
	}
	header := []byte(`Cookie: SID=ais-canary-sid; SAPISID=` + items[0].Value + `; SIDCC=ais-canary-sidcc`)
	if got := ComputeSessionAnchor(header); got != anchor {
		t.Fatalf("Header anchor mismatch: got %q want %q", got, anchor)
	}

	fp1 := ComputeCookieFingerprint(items)
	items[2].Value = "ais-canary-1psidts-v2"
	fp2 := ComputeCookieFingerprint(items)
	if fp1 == fp2 {
		t.Fatalf("expected rotating __Secure-1PSIDTS change to produce a new fingerprint")
	}
}

func TestProbeGoogleSubAccountsSplitsMultiLoginAndSkips403(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/u/0/widget/account"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`
				<div data-au="0" data-email="Alice&#64;gmail.com"></div>
				<div data-email="org-blocked@company.com" data-au="1"></div>
				<div data-au="2" data-email="bob@gmail.com"></div>
			`))
		case strings.HasSuffix(r.URL.Path, "/ListModels"):
			switch r.Header.Get("X-Goog-AuthUser") {
			case "0":
				if !strings.HasPrefix(r.Header.Get("Authorization"), "SAPISIDHASH ") {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`[]`))
			case "1":
				// Workspace account without AI Studio access -> 403 skipped
				w.WriteHeader(http.StatusForbidden)
			case "2":
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`[]`))
			default:
				w.WriteHeader(http.StatusUnauthorized)
			}
		case strings.HasSuffix(r.URL.Path, "/GetAiStudioBenefitTier"):
			if r.Header.Get("X-Goog-AuthUser") == "2" {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`)]}'` + "\n" + `[1,,0]`)) // Pro (trial)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`[0]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	raw := []byte(`[{"domain":".google.com","name":"SAPISID","value":"ais-canary-sapisid-multi"},{"domain":".google.com","name":"__Secure-1PSID","value":"ais-canary-psid-multi"}]`)
	got, err := ProbeGoogleSubAccounts(context.Background(), raw, ProbeSubAccountsOptions{
		OGSBaseURL:        srv.URL,
		AIStudioOrigin:    srv.URL,
		MakerSuiteRPCBase: srv.URL,
		MaxConsecutive401: 1,
	})
	if err != nil {
		t.Fatalf("ProbeGoogleSubAccounts returned error: %v", err)
	}
	if !got.ProbeReachable || got.Skipped403 != 1 {
		t.Fatalf("unexpected probe telemetry: reachable=%v skipped403=%d", got.ProbeReachable, got.Skipped403)
	}
	if len(got.SubAccounts) != 2 {
		t.Fatalf("expected 2 valid sub-accounts (u/0 and u/2), got %+v", got.SubAccounts)
	}
	if got.SubAccounts[0].AuthUser != 0 || got.SubAccounts[0].Email != "alice@gmail.com" || got.SubAccounts[0].BenefitTier != "Free" {
		t.Fatalf("unexpected sub-account[0]: %+v", got.SubAccounts[0])
	}
	if got.SubAccounts[1].AuthUser != 2 || got.SubAccounts[1].Email != "bob@gmail.com" || got.SubAccounts[1].BenefitTier != "Pro" || !got.SubAccounts[1].IsTrial {
		t.Fatalf("unexpected sub-account[1]: %+v", got.SubAccounts[1])
	}
}
