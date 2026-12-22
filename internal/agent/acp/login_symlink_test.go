package acp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// US-011 design rule 3: a login is copied from a regular file only, so a link
// planted at its path cannot carry another file into the agent's home.
func TestASymlinkedLoginIsRefused(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "real.json"), `{"opencode": {"key": "OC-KEY"}, "providers": {"cline": {"key": "CL-KEY"}}}`)
	link := filepath.Join(dir, "login.json")
	if err := os.Symlink(filepath.Join(dir, "real.json"), link); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"opencode", "cline"} {
		home := t.TempDir()
		_, err := Presets[name].Home(Launch{Home: home, Model: "opencode/free", Credentials: link, MCPURL: "http://jail/mcp/x"})
		if err == nil || !strings.Contains(err.Error(), "symlink") || !strings.Contains(err.Error(), "credentials") || len(files(t, home)) != 0 {
			t.Errorf("%s: err = %v, home = %q; want a refusal that says how to fix it, and nothing copied", name, err, files(t, home))
		}
	}
	if !Presets["cline"].MCPFromHome {
		t.Error("cline reads agentd's MCP url from its home, so its preset must say so")
	}
}
