package worker

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// evalDir holds the evaluation tasks (T-065), one directory each: task.yaml,
// check (the host's own test of the asked behavior), good* (solutions it must
// accept) and bad* (solutions it must reject). The workspace starts from the
// task's own seed, or from the shared one under seeds that task.yaml names.
// Files end in .txt so no Go tool reads them as part of agentd.
const evalDir = "testdata/eval"

// evalCheckFile is the check's name in a workspace.
const evalCheckFile = "zz_agentd_check_test.go"

type evalTask struct {
	name        string
	Seed        string   `yaml:"seed"`
	Title       string   `yaml:"title"`
	Description string   `yaml:"description"`
	Criteria    []string `yaml:"criteria"`
	// Ambiguous marks a task that names no answer: asking a human is the pass.
	Ambiguous bool `yaml:"ambiguous"`
	// Tested are the functions the agent's own tests must call, and Unchanged
	// the seed files it must leave alone.
	Tested    []string `yaml:"tested"`
	Unchanged []string `yaml:"unchanged"`

	seed  map[string]string
	check string
}

// loadEvalTask reads one task directory; an unknown key in task.yaml fails.
func loadEvalTask(t *testing.T, name string) evalTask {
	t.Helper()
	dir := filepath.Join(evalDir, name)
	raw, err := os.Open(filepath.Join(dir, "task.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	task := evalTask{name: name}
	dec := yaml.NewDecoder(raw)
	dec.KnownFields(true)
	if err := dec.Decode(&task); err != nil {
		t.Fatalf("%s/task.yaml: %v", name, err)
	}
	seedDir := filepath.Join(dir, "seed")
	if task.Seed != "" {
		seedDir = filepath.Join(evalDir, "seeds", task.Seed)
	}
	task.seed = readEvalFiles(t, seedDir)
	if !task.Ambiguous {
		task.check = readEvalFiles(t, filepath.Join(dir, "check"))[evalCheckFile]
		if task.check == "" {
			t.Fatalf("eval task %s has no check", name)
		}
	}
	return task
}

// evalTaskNames lists the task directories, sorted.
func evalTaskNames(t *testing.T) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(evalDir, "*", "task.yaml"))
	if err != nil || len(found) == 0 {
		t.Fatalf("no evaluation tasks under %s: %v", evalDir, err)
	}
	for i, path := range found {
		found[i] = filepath.Base(filepath.Dir(path))
	}
	return found
}

// loadEvalTasks loads the named tasks, or all of them when names is empty.
func loadEvalTasks(t *testing.T, names []string) []evalTask {
	t.Helper()
	known := evalTaskNames(t)
	if len(names) == 0 {
		names = known
	}
	var out []evalTask
	for _, name := range names {
		if !slices.Contains(known, name) {
			t.Fatalf("unknown evaluation task %q; have %s", name, strings.Join(known, ", "))
		}
		out = append(out, loadEvalTask(t, name))
	}
	return out
}

// readEvalFiles reads a fixture directory's files by the name each has in a
// workspace, without the .txt suffix.
func readEvalFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		files[strings.TrimSuffix(entry.Name(), ".txt")] = string(data)
	}
	return files
}

func writeEvalFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		writeGoFixture(t, dir, name, content)
	}
}
