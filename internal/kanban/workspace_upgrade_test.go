package kanban

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"agentd/internal/kanban/migrations"
)

func TestWorkspaceValidationOnUpgrade(t *testing.T) {
	for _, version := range []string{"29", "30", "31"} {
		for _, duplicate := range []bool{false, true} {
			name := version + map[bool]string{false: "-valid", true: "-duplicate"}[duplicate]
			t.Run(name, func(t *testing.T) {
				root := t.TempDir()
				db, err := Open(filepath.Join(t.TempDir(), "db"), root)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = db.Close() }()
				second := filepath.Join(root, "p2")
				if duplicate {
					second = filepath.Join(root, "dir") + "/../p1"
				}
				for _, p := range []struct{ id, path string }{{"p1", filepath.Join(root, "p1")}, {"p2", second}} {
					if _, err := db.Exec(`INSERT INTO projects(id,name,original_input,workspace_path,created_at,updated_at) VALUES(?,?, '', ?, datetime('now'),datetime('now'))`, p.id, p.id, p.path); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := db.Exec(`UPDATE settings SET value=? WHERE key='schema_version'`, version); err != nil {
					t.Fatal(err)
				}
				err = migrations.Run(context.Background(), db, root)
				if duplicate && (err == nil || !strings.Contains(err.Error(), "share workspace path")) {
					t.Fatalf("expected duplicate validation error, got %v", err)
				}
				if !duplicate && err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}
