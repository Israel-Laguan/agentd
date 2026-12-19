package acp

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// B-105, rejected write-back: a token cline refreshes into the run's copy is
// discarded with the run, and nothing done in the run home reaches the
// user's login file. The next run copies the original again.
func TestClineRunHomeChangesNeverReachTheSourceLogin(t *testing.T) {
	creds := filepath.Join(t.TempDir(), "providers.json")
	source := `{"version": 1, "lastUsedProvider": "anthropic", "account": {"id": "acct-1"}, "providers": {
		"cline": {"settings": {"provider": "cline", "auth": {"accessToken": "SOURCE-TOKEN", "refreshToken": "SOURCE-REFRESH"}}},
		"anthropic": {"settings": {"provider": "anthropic", "apiKey": "OTHER-KEY"}}}}`
	writeFile(t, creds, source)
	run := t.TempDir()
	home := filepath.Join(run, "home")
	launch := Launch{Home: home, Model: "vendor/free:free", Credentials: creds, MCPURL: "http://127.0.0.1:3129/mcp/abc"}
	if _, err := Presets["cline"].Home(launch); err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(home, ".cline/data/settings/providers.json")
	// The run rotates the token, then an untrusted edit swaps the copy for a
	// link to the source and writes through the settings directory.
	writeFile(t, copied, `{"providers": {"cline": {"settings": {"auth": {"accessToken": "ROTATED"}}}}}`)
	if err := os.Remove(copied); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(creds, copied); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(run); err != nil { // EgressRun.Close
		t.Fatal(err)
	}

	got, err := os.ReadFile(creds)
	if err != nil || !bytes.Equal(got, []byte(source)) {
		t.Fatalf("source login after the run = %q, %v; want it byte-for-byte unchanged", got, err)
	}
	next := filepath.Join(t.TempDir(), "home")
	launch.Home = next
	if _, err := Presets["cline"].Home(launch); err != nil {
		t.Fatal(err)
	}
	again, err := os.ReadFile(filepath.Join(next, ".cline/data/settings/providers.json"))
	if err != nil || !strings.Contains(string(again), "SOURCE-TOKEN") || strings.Contains(string(again), "ROTATED") {
		t.Fatalf("next run's copy = %q, %v; want the source token, not the discarded refresh", again, err)
	}
}
