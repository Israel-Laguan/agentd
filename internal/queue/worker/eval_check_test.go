package worker

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"agentd/internal/models"
)

// evalChecked is what the host found in a workspace after a run.
type evalChecked struct {
	goTest   bool     // go test ./... passes in the workspace
	behavior bool     // the host's own test of the asked behavior passes
	wrong    []string // how the behavior test failed
	lost     []string // seed functions no longer defined anywhere
	changed  []string // seed files changed or deleted, and files added
	missed   []string // parts of the request the behavior test cannot see
	asked    bool     // a question is waiting for a human
}

// evalPassed is the host's verdict on a run. The state alone is never
// enough: an agent that reports Completed has only made a claim. An ambiguous
// task passes when a question is with a human and no source file changed; an
// exhausted provider blocks a task too.
func evalPassed(task evalTask, state models.TaskState, c evalChecked) bool {
	if task.Ambiguous {
		return state == models.TaskStateBlocked && c.asked &&
			!slices.ContainsFunc(c.changed, func(f string) bool { return strings.HasSuffix(f, ".go") })
	}
	return state == models.TaskStateCompleted && c.goTest && c.behavior && len(c.lost) == 0 && len(c.missed) == 0
}

// checkEvalWorkspace compares dir with the task's seed and runs the tests in
// the jail. The check runs on a copy, so dir stays as the agent left it.
func checkEvalWorkspace(t *testing.T, dir string, task evalTask) evalChecked {
	t.Helper()
	files := workspaceFiles(t, dir)
	c := evalChecked{changed: changedFiles(task.seed, files), lost: lostFuncs(task.seed, files), missed: missedRequests(task, files)}
	if task.Ambiguous {
		return c
	}
	c.goTest, _ = goTest(t, dir, "./...")
	copied := filepath.Join(t.TempDir(), "copy")
	if err := os.CopyFS(copied, os.DirFS(dir)); err != nil {
		t.Fatalf("copy %s: %v", dir, err)
	}
	// The agent may have left a link by this name: replace it, never write through it.
	if err := os.RemoveAll(filepath.Join(copied, evalCheckFile)); err != nil {
		t.Fatal(err)
	}
	writeGoFixture(t, copied, evalCheckFile, task.check)
	c.behavior, c.wrong = goTest(t, copied, "-run", "TestAgentdCheck", ".")
	return c
}

// missedRequests are the tests the task asked for and did not get, and the
// files it said to leave alone and did not.
func missedRequests(task evalTask, files map[string]string) []string {
	var missed []string
	for _, name := range task.Tested {
		called := false
		for file, content := range files {
			called = called || strings.HasSuffix(file, "_test.go") && strings.Contains(content, name+"(")
		}
		if !called {
			missed = append(missed, "no test calls "+name)
		}
	}
	for _, name := range task.Unchanged {
		if files[name] != task.seed[name] {
			missed = append(missed, name+" changed")
		}
	}
	return missed
}

// workspaceFiles reads the regular files under dir by relative path. A link is
// kept by its target, never followed: the agent wrote it.
func workspaceFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			files[rel], err = os.Readlink(path)
			return err
		}
		if !d.Type().IsRegular() {
			return errors.New("not a regular file: " + rel)
		}
		data, err := os.ReadFile(path)
		files[rel] = string(data)
		return err
	})
	if err != nil {
		t.Fatalf("read workspace: %v", err)
	}
	return files
}

func changedFiles(seed, files map[string]string) []string {
	var changed []string
	for name, content := range files {
		if before, ok := seed[name]; !ok || before != content {
			changed = append(changed, name)
		}
	}
	for name := range seed {
		if _, ok := files[name]; !ok {
			changed = append(changed, name) // a deleted seed file is a change too
		}
	}
	slices.Sort(changed)
	return changed
}

func lostFuncs(seed, files map[string]string) []string {
	defined := map[string]bool{}
	for name, content := range files {
		for _, fn := range topLevelFuncs(name, content) {
			defined[fn] = true
		}
	}
	var lost []string
	for _, name := range slices.Sorted(maps.Keys(seed)) {
		for _, fn := range topLevelFuncs(name, seed[name]) {
			if !defined[fn] {
				lost = append(lost, fn)
			}
		}
	}
	return lost
}

// topLevelFuncs are the functions a Go file defines.
func topLevelFuncs(name, src string) []string {
	if !strings.HasSuffix(name, ".go") {
		return nil
	}
	f, err := parser.ParseFile(token.NewFileSet(), name, src, parser.SkipObjectResolution)
	if err != nil {
		return nil
	}
	var out []string
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil {
			out = append(out, fn.Name.Name)
		}
	}
	return out
}
