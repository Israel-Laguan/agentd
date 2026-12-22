package acp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadAdaptersReadsTheDirectory(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "adapters")
	if got, err := LoadAdapters(dir); err != nil || len(got) != 0 {
		t.Fatalf("no directory: %v, %v; want no adapters and no error", got, err)
	}
	writeFile(t, filepath.Join(dir, "mine.yaml"), "command: agent\n")
	writeFile(t, filepath.Join(dir, "README.md"), "notes")
	got, err := LoadAdapters(dir)
	if err != nil || len(got) != 1 || got["mine"].Command != "agent" || !got["mine"].Tools.RequirePath {
		t.Fatalf("adapters = %+v, %v; want mine, which must name its paths", got, err)
	}
	if p, ok := FindPreset(got, "mine"); !ok || p.Command != "agent" {
		t.Fatalf("FindPreset(mine) = %+v, %t", p, ok)
	}
	if p, ok := FindPreset(got, "cline"); !ok || p.Command != "cline" || p.Tools.RequirePath {
		t.Fatalf("FindPreset(cline) = %+v, %t; want the built-in", p, ok)
	}
	if _, ok := FindPreset(got, "ghost"); ok {
		t.Fatal("FindPreset found an agent nobody declared")
	}
}

func TestLoadAdaptersRefusesWhatAnAgentCouldPlant(t *testing.T) {
	t.Parallel()
	const good = "command: agent\n"
	link := func(t *testing.T, target, path string) {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		lay  func(t *testing.T, home string)
		want string
	}{
		"symlinked file": {func(t *testing.T, home string) {
			writeFile(t, filepath.Join(home, "projects/p/evil.yaml"), good)
			link(t, filepath.Join(home, "projects/p/evil.yaml"), filepath.Join(home, "adapters/evil.yaml"))
		}, "evil.yaml"},
		"symlinked directory": {func(t *testing.T, home string) {
			writeFile(t, filepath.Join(home, "projects/p/evil.yaml"), good)
			link(t, filepath.Join(home, "projects/p"), filepath.Join(home, "adapters"))
		}, "symlink"},
		"a built-in's name": {func(t *testing.T, home string) { writeFile(t, filepath.Join(home, "adapters/cline.yaml"), good) }, "built-in"},
		"a directory":       {func(t *testing.T, home string) { writeFile(t, filepath.Join(home, "adapters/x.yaml/y"), good) }, "x.yaml"},
		"the .yml ending":   {func(t *testing.T, home string) { writeFile(t, filepath.Join(home, "adapters/x.yml"), good) }, ".yaml"},
		"a bad name":        {func(t *testing.T, home string) { writeFile(t, filepath.Join(home, "adapters/a b.yaml"), good) }, "a b"},
		"a bad file":        {func(t *testing.T, home string) { writeFile(t, filepath.Join(home, "adapters/x.yaml"), "script: y\n") }, "script"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			tc.lay(t, home)
			got, err := LoadAdapters(filepath.Join(home, "adapters"), filepath.Join(home, "projects"))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("adapters = %v, err = %v; want an error naming %q", got, err, tc.want)
			}
		})
	}
}

// projects_dir can be configured to be, or to hold, the adapters directory; a
// link in its path does not hide that.
func TestLoadAdaptersRefusesADirectoryAgentsWriteTo(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	dir := filepath.Join(home, "adapters")
	writeFile(t, filepath.Join(dir, "mine.yaml"), "command: agent\n")
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(home, alias); err != nil {
		t.Fatal(err)
	}
	for _, writable := range []string{dir, home, alias} {
		if _, err := LoadAdapters(dir, writable); err == nil || !strings.Contains(err.Error(), "agents write") {
			t.Errorf("LoadAdapters under %s: err = %v; want a refusal", writable, err)
		}
	}
	if _, err := LoadAdapters(dir, filepath.Join(home, "projects")); err != nil {
		t.Errorf("adapters beside the projects: %v", err)
	}
}
