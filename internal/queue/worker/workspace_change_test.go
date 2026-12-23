package worker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentd/internal/agent/acp"
	"agentd/internal/agent/acp/fakeagent"
	"agentd/internal/stage"

	acpsdk "github.com/coder/acp-go-sdk"
)

const elf = "\x7fELF\x02\x01\x01"

// B-123: what a run left in the workspace decides whether it changed it.
func TestWorkspaceWatchChanged(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		act  func(t *testing.T, dir string)
		want bool
	}{
		"nothing":            {func(*testing.T, string) {}, false},
		"edited":             {func(t *testing.T, d string) { put(t, d, "main.go", "package b", 0o644) }, true},
		"added":              {func(t *testing.T, d string) { put(t, d, "sub/new.go", "package b", 0o644) }, true},
		"added script":       {func(t *testing.T, d string) { put(t, d, "run.sh", "#!/bin/sh\n", 0o755) }, true},
		"deleted by command": {func(t *testing.T, d string) { rm(t, d, "main.go") }, true},
		"renamed":            {func(t *testing.T, d string) { mv(t, d, "main.go", "cmd.go") }, true},
		"made executable": {func(t *testing.T, d string) {
			if err := os.Chmod(filepath.Join(d, "main.go"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, true},
		"replaced, old time kept": {func(t *testing.T, d string) {
			put(t, d, "main.go", "package other", 0o644)
			old := time.Now().Add(-2 * time.Hour)
			if err := os.Chtimes(filepath.Join(d, "main.go"), old, old); err != nil {
				t.Fatal(err)
			}
		}, true},
		"tool cache":      {func(t *testing.T, d string) { put(t, d, "node_modules/.cache/a.json", "x", 0o644) }, false},
		"built a program": {func(t *testing.T, d string) { put(t, d, "cli_test", elf, 0o755) }, false},
		"test cache":      {func(t *testing.T, d string) { put(t, d, ".pytest_cache/README.md", "x", 0o644) }, false},
		"git status":      {func(t *testing.T, d string) { put(t, d, ".git/index", "DIRC", 0o644) }, false},
		"git commit":      {func(t *testing.T, d string) { put(t, d, ".git/refs/heads/main", "abc", 0o644) }, true},
		"removed a build": {func(t *testing.T, d string) { rm(t, d, "old_build") }, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			put(t, dir, "main.go", "package a", 0o644)
			put(t, dir, "old_build", elf, 0o755)
			start := time.Now()
			old := start.Add(-time.Hour)
			for _, f := range []string{"main.go", "old_build"} {
				if err := os.Chtimes(filepath.Join(dir, f), old, old); err != nil {
					t.Fatal(err)
				}
			}
			watch := watchWorkspace(dir, start.Add(-time.Minute))
			tc.act(t, dir)
			if got := watch.changed(); got != tc.want {
				t.Fatalf("changed = %t; want %t", got, tc.want)
			}
		})
	}
}

func put(t *testing.T, dir, name, content string, mode os.FileMode) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func rm(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.Remove(filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
}

func mv(t *testing.T, dir, from, to string) {
	t.Helper()
	if err := os.Rename(filepath.Join(dir, from), filepath.Join(dir, to)); err != nil {
		t.Fatal(err)
	}
}

// B-123: a finished command alone is no change; a file it wrote is, and so is
// one an earlier attempt of the task wrote.
func TestACommandIsEvidenceOnlyWithAChangedFile(t *testing.T) {
	t.Parallel()
	command := fakeagent.Step{Did: acpsdk.ToolKindExecute}
	wrote := fakeagent.Step{Did: acpsdk.ToolKindExecute, Touch: "main.go", Content: "package b"}
	for name, tc := range map[string]struct {
		step fakeagent.Step
		age  time.Duration // of main.go when the run starts; the task started an hour ago
		want error
	}{
		"command only":           {command, 2 * time.Hour, stage.ErrUnverifiedCompletion},
		"command wrote a file":   {wrote, 2 * time.Hour, nil},
		"done in an earlier try": {command, time.Minute, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := fakeACPAgent(t, func(context.Context, acp.Permission) (acp.Verdict, error) { return acp.Verdict{Allow: true}, nil })
			put(t, a.Workspace, "main.go", "package a", 0o644)
			at := time.Now().Add(-tc.age)
			if err := os.Chtimes(filepath.Join(a.Workspace, "main.go"), at, at); err != nil {
				t.Fatal(err)
			}
			a.Since = time.Now().Add(-time.Hour)
			if _, err := runACPStage(t, a, stage.AccessWrite, true, tc.step, validReport); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v; want %v", err, tc.want)
			}
		})
	}
}
