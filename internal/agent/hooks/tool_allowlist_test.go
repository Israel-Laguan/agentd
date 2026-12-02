package hooks

import "testing"

func TestProfileAllowlistBlankEntriesAllowNothing(t *testing.T) {
	if ProfileAllowlist(nil) != nil {
		t.Fatal("empty input must allow every tool")
	}
	allowed := ProfileAllowlist([]string{" ", ""})
	if allowed == nil || AllowsTool(allowed, "bash") {
		t.Fatalf("blank-only list must allow no tool, got %v", allowed)
	}
	if !AllowsTool(ProfileAllowlist([]string{" Bash "}), "bash") {
		t.Fatal("names are trimmed and lowercased")
	}
}
