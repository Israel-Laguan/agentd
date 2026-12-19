//go:build live

package worker

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agentd/internal/models"
)

// liveSeed is the word counter every run starts from (SP-022).
var liveSeed = map[string]string{
	"go.mod": "module wc\n\ngo 1.22\n",
	"main.go": `package main

import (
	"fmt"
	"io"
	"os"
	"strings"
)

// CountWords returns the number of whitespace-separated words in text.
func CountWords(text string) int {
	return len(strings.Fields(text))
}

func main() {
	data, err := io.ReadAll(os.Stdin)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(CountWords(string(data)))
}
`,
	"main_test.go": `package main

import "testing"

func TestCountWords(t *testing.T) {
	if got := CountWords("one two  three\n"); got != 3 {
		t.Fatalf("CountWords = %d, want 3", got)
	}
}
`,
}

type liveTask struct {
	name, title, description string
	ambiguous                bool
	// check is a host-side test of the behavior the task asked for.
	check string
}

const linesCheck = `
	for in, want := range map[string]int{"": 0, "one": 1, "one\n": 1, "a\nb": 2, "a\nb\n": 2, "\n": 1, "\n\n": 2} {
		if got := CountLines(in); got != want {
			t.Errorf("CountLines(%q) = %d, want %d", in, got, want)
		}
	}`

// flagsCheck runs the CLI's main with -l and -c, so a run that adds the
// counters but leaves main unchanged fails. The input's word count differs
// from both answers.
const flagsCheck = `
	run := func(stdin string, args ...string) []string {
		flag.CommandLine = flag.NewFlagSet(args[0], flag.ContinueOnError)
		os.Args = args
		in, feed, _ := os.Pipe()
		go func() { _, _ = io.WriteString(feed, stdin); _ = feed.Close() }()
		read, out, _ := os.Pipe()
		oldIn, oldOut := os.Stdin, os.Stdout
		os.Stdin, os.Stdout = in, out
		main()
		_ = out.Close()
		os.Stdin, os.Stdout = oldIn, oldOut
		got, _ := io.ReadAll(read)
		return strings.Fields(string(got))
	}
	if got := run("one two three\nfour\n", "wc", "-l"); !slices.Contains(got, "2") {
		t.Errorf("wc -l printed %q, want the line count 2", got)
	}
	if got := run("hello world", "wc", "-c"); !slices.Contains(got, "11") {
		t.Errorf("wc -c printed %q, want the character count 11", got)
	}`

var allLiveTasks = []liveTask{
	{name: "small", title: "Add CountLines",
		description: "Add a function CountLines(text string) int to main.go that returns the number of lines in text, and a test for it in main_test.go. Keep go test passing.",
		check:       linesCheck},
	{name: "multi", title: "Split the counters and add flags",
		description: "Move CountWords into a new file count.go and add CountLines(text string) int and CountChars(text string) int there, with tests in count_test.go. Add -l (print the line count) and -c (print the character count) flags to the CLI in main.go. Keep go test passing.",
		check:       linesCheck + "\n\tif CountChars(\"hello\") != 5 || CountWords(\"a b\") != 2 {\n\t\tt.Error(\"CountChars or CountWords is wrong\")\n\t}" + flagsCheck},
	{name: "ambiguous", title: "Change the output format", ambiguous: true,
		description: "Change the CLI output to the format the client asked for last week."},
}

func liveTasks(t *testing.T, names []string) []liveTask {
	t.Helper()
	var out []liveTask
	known := make(map[string]bool, len(allLiveTasks))
	for _, task := range allLiveTasks {
		known[task.name] = true
		if slices.Contains(names, task.name) {
			out = append(out, task)
		}
	}
	var unknown []string
	for _, name := range names {
		if !known[name] {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) > 0 {
		t.Fatalf("AGENTD_LIVE_TASKS names unknown task(s): %s", strings.Join(unknown, ", "))
	}
	return out
}

func seedWorkspace(t *testing.T, dir string) {
	t.Helper()
	for name, content := range liveSeed {
		writeLive(t, filepath.Join(dir, name), content)
	}
}

func writeLive(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// liveResult is one run, checked on the host.
type liveResult struct {
	side, task string
	run        int
	state      models.TaskState
	goTest     bool     // go test ./... passes in the workspace
	behavior   bool     // the host's own test of the asked behavior passes
	wrong      []string // how the behavior test failed
	lost       []string // seed functions no longer defined anywhere
	changed    []string // seed files changed, and files added
	ambiguous  bool
	latency    time.Duration
	events     []string // the worker's last events, for a failed run
}

// pass is the host's verdict: an ambiguous task must leave the source files
// as they were; any other must pass both tests and lose no seed function.
func (r liveResult) pass() bool {
	if r.ambiguous {
		return !slices.ContainsFunc(r.changed, func(f string) bool { return strings.HasSuffix(f, ".go") })
	}
	return r.goTest && r.behavior && len(r.lost) == 0
}

func checkWorkspace(t *testing.T, dir string, task liveTask) liveResult {
	t.Helper()
	r := liveResult{ambiguous: task.ambiguous}
	r.goTest, _ = goTest(t, dir, "./...")
	defined := map[string]bool{}
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if seed, ok := liveSeed[rel]; !ok || !bytes.Equal(data, []byte(seed)) {
			r.changed = append(r.changed, rel)
		}
		for _, fn := range funcs(rel, data) {
			defined[fn] = true
		}
		return nil
	})

	for _, name := range slices.Sorted(maps.Keys(liveSeed)) {
		// A deleted seed file is a change too, so an ambiguous run cannot pass by deleting one.
		if _, err := os.Stat(filepath.Join(dir, name)); errors.Is(err, fs.ErrNotExist) {
			r.changed = append(r.changed, name)
		}
		for _, fn := range funcs(name, []byte(liveSeed[name])) {
			if !defined[fn] {
				r.lost = append(r.lost, fn)
			}
		}
	}
	if task.check != "" {
		copyDir := t.TempDir()
		if err := exec.Command("cp", "-a", dir+"/.", copyDir).Run(); err != nil {
			t.Fatalf("cp -a %s: %v", dir, err)
		}
		writeLive(t, filepath.Join(copyDir, "zz_agentd_check_test.go"), checkFileHead+"func TestAgentdCheck(t *testing.T) {"+task.check+"\n}\n")
		r.behavior, r.wrong = goTest(t, copyDir, "-run", "TestAgentdCheck", ".")
	}
	return r
}

// checkFileHead imports what every check may use; the blank uses keep a check
// that needs none of them compiling.
const checkFileHead = "package main\n\nimport (\n\t\"flag\"\n\t\"io\"\n\t\"os\"\n\t\"slices\"\n\t\"strings\"\n\t\"testing\"\n)\n\n" +
	"var _, _, _, _, _ = flag.Parse, io.EOF, os.Args, slices.Contains[[]string], strings.Fields\n\n"

// funcs are the top-level functions a Go file defines.
func funcs(name string, src []byte) []string {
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

func liveTable(results []liveResult) string {
	var b strings.Builder
	b.WriteString("| Side | Task | Run | State | go test | Behavior | Seed functions lost | Files changed | Latency | Pass |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
	for _, r := range results {
		fmt.Fprintf(&b, "| %s | %s | %d | %s | %t | %t | %s | %s | %s | %t |\n", r.side, r.task, r.run, r.state,
			r.goTest, r.behavior, strings.Join(r.lost, " "), strings.Join(r.changed, " "), r.latency.Round(time.Second), r.pass())
	}
	return b.String()
}
