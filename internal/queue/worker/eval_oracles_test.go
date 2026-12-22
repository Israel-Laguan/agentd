package worker

import (
	"path/filepath"
	"strings"
	"testing"
)

// An oracle is evidence only if it accepts a right solution and rejects a
// wrong one. Every sample solution of every task is a package of one module, so
// a single jailed go test compiles and checks them all.
func TestEvalOraclesAcceptGoodAndRejectBadSolutions(t *testing.T) {
	t.Parallel()
	module := t.TempDir()
	writeGoFixture(t, module, "go.mod", "module wc\n\ngo 1.22\n")
	var packages []string
	for _, task := range loadEvalTasks(t, nil) {
		if task.Ambiguous {
			continue // the oracle is that no source file changed (checkWorkspace)
		}
		good, bad := evalSolutions(t, task.name, "good"), evalSolutions(t, task.name, "bad")
		if len(good) == 0 || len(bad) == 0 {
			t.Errorf("task %s has %d good and %d bad solutions; want at least one of each", task.name, len(good), len(bad))
		}
		for _, solution := range append(good, bad...) {
			pkg := task.name + "_" + filepath.Base(solution)
			dir := filepath.Join(module, pkg)
			writeEvalFiles(t, dir, withoutGoMod(task.seed))
			writeEvalFiles(t, dir, readEvalFiles(t, solution))
			writeGoFixture(t, dir, evalCheckFile, task.check)
			packages = append(packages, pkg)
		}
	}
	output := goTestOutput(t, module, "-run", "TestAgentdCheck", "./...")
	for _, pkg := range packages {
		passed := strings.Contains(output, "ok  \twc/"+pkg+"\t")
		failed := strings.Contains(output, "FAIL\twc/"+pkg+"\t")
		if strings.Contains(output, "FAIL\twc/"+pkg+" [build failed]") || passed == failed {
			t.Errorf("%s was not checked", pkg)
			continue
		}
		if wantPass := strings.Contains(pkg, "_good"); passed != wantPass {
			t.Errorf("%s: the oracle's pass = %v, want %v", pkg, passed, wantPass)
		}
	}
	if t.Failed() {
		t.Log(output)
	}
}

func evalSolutions(t *testing.T, task, kind string) []string {
	t.Helper()
	dirs, err := filepath.Glob(filepath.Join(evalDir, task, kind+"*"))
	if err != nil {
		t.Fatal(err)
	}
	return dirs
}

func withoutGoMod(files map[string]string) map[string]string {
	out := map[string]string{}
	for name, content := range files {
		if name != "go.mod" {
			out[name] = content
		}
	}
	return out
}
