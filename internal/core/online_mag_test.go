//go:build mag

package core

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Mag1cFall/AIStudio2API/internal/aistudio"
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
