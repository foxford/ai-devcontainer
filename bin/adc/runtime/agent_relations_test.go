package runtime

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	shared "github.com/foxford/ai-devcontainer/bin/adc/internal"
)

func TestRelatedAgentArgumentsPreservePromptOptionsAndTerminator(t *testing.T) {
	projects := []shared.Project{{ID: "b", RuntimePath: "/projects/with spaces"}, {ID: "b", RuntimePath: "/projects/with spaces"}}
	for _, test := range []struct {
		driver agentDriver
		args   []string
		want   []string
	}{
		{codexDriver{}, []string{"exec", "--model", "keep", "read B"}, []string{"--add-dir", "/projects/with spaces", "exec", "--model", "keep", "read B"}},
		{codexDriver{}, []string{"--", "-prompt"}, []string{"--add-dir", "/projects/with spaces", "--", "-prompt"}},
		{claudeDriver{}, []string{"-p", "read B", "--mcp-config", "keep.json"}, []string{"-p", "read B", "--mcp-config", "keep.json", "--add-dir", "/projects/with spaces"}},
		{claudeDriver{}, []string{"--model", "keep", "--", "-prompt"}, []string{"--model", "keep", "--add-dir", "/projects/with spaces", "--", "-prompt"}},
		{hermesDriver{}, []string{"chat"}, []string{"chat"}},
		{dshDriver{}, []string{"tui"}, []string{"tui"}},
	} {
		before := append([]string{}, test.args...)
		got := relatedAgentArguments(test.driver, test.args, projects)
		if !reflect.DeepEqual(got, test.want) || !reflect.DeepEqual(test.args, before) {
			t.Fatalf("%s: got=%q want=%q original=%q", test.driver.Name(), got, test.want, test.args)
		}
		if got := relatedAgentArguments(test.driver, test.args, nil); !reflect.DeepEqual(got, test.args) {
			t.Fatal("changed launch without related projects", got)
		}
	}
}

// Opt in to exercise the installed CLI without a model, provider credentials,
// or the developer's Codex configuration. The prompt itself never mentions B.
func TestNativeCodexRelatedDirectoryAppearsInModelContext(t *testing.T) {
	binary := os.Getenv("ADC_NATIVE_CODEX")
	if binary == "" {
		t.Skip("set ADC_NATIVE_CODEX to the real Codex CLI to check native launch options")
	}
	binary, err := filepath.Abs(binary)
	if err != nil {
		t.Fatal(err)
	}
	root, second, home := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(home, ".codex"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("ADC native CLI fixture.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, linked := range []bool{false, true} {
		args := []string{"-C", root, "debug", "prompt-input"}
		if linked {
			args = relatedAgentArguments(codexDriver{}, args, []shared.Project{{ID: "b", RuntimePath: second}})
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		cmd := exec.CommandContext(ctx, binary, args...)
		cmd.Dir = root
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "CODEX_HOME=" + filepath.Join(home, ".codex"), "XDG_CONFIG_HOME=" + filepath.Join(home, ".config")}
		output, err := cmd.CombinedOutput()
		cancel()
		if err != nil {
			t.Fatalf("native Codex: %v\n%s", err, output)
		}
		if strings.Contains(string(output), second) != linked {
			t.Fatalf("related path in native model context does not match linked=%v", linked)
		}
	}
}

func TestRelatedAgentProjectsUseCurrentWorktreeAndOnlyDirectNeighbours(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("runtime paths are Linux paths; host worktree resolution is tested in shared")
	}
	path := os.Getenv("PATH")
	root, second, third := checkoutRepository(t), checkoutRepository(t), checkoutRepository(t)
	worktree := checkoutWorktree(t, root, "agent-task")
	a, _, _ := mcpFixture(t)
	t.Setenv("PATH", path)
	c := shared.Config{Version: shared.Schema, Name: "test", Port: 6770, Projects: []shared.Project{
		{ID: "a", Path: root, RuntimePath: root},
		{ID: "b", Path: second, RuntimePath: second, Related: []string{"a", "c"}, ReadOnly: true},
		{ID: "c", Path: third, RuntimePath: third},
	}}
	if err := a.shared().Save(c); err != nil {
		t.Fatal(err)
	}
	neighbours, err := a.relatedAgentProjects(worktree)
	if err != nil || len(neighbours) != 1 || neighbours[0].ID != "b" || neighbours[0].RuntimePath != second || !neighbours[0].ReadOnly {
		t.Fatalf("wrong neighbours: %+v %v", neighbours, err)
	}
	instructions := relatedProjectInstructions(neighbours)
	if !strings.Contains(instructions, second) || !strings.Contains(instructions, "/workspace/projects/b") || !strings.Contains(instructions, "read-only") || strings.Contains(instructions, third) {
		t.Fatal("context omits B or includes transitive C", instructions)
	}
	c.Projects[1].RuntimePath = filepath.Join(t.TempDir(), "not-mounted")
	if err := a.shared().Save(c); err != nil {
		t.Fatal(err)
	}
	if _, err := a.relatedAgentProjects(worktree); err == nil || !strings.Contains(err.Error(), "workspace start") {
		t.Fatal("missing runtime mount accepted", err)
	}
	c.Projects[1].RuntimePath = t.TempDir()
	if err := a.shared().Save(c); err != nil {
		t.Fatal(err)
	}
	if _, err := a.relatedAgentProjects(worktree); err == nil || !strings.Contains(err.Error(), "Git checkout") {
		t.Fatal("empty mount directory accepted as a checkout", err)
	}
}

func TestRelatedProjectContextIsDeliveredToCheckout(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("runtime paths are Linux paths")
	}
	a, p, _ := mcpFixture(t)
	t.Setenv("ADC_INSTALL_AI_TOOLS", "0")
	p.Path = p.RuntimePath
	p.Related = []string{"neighbour"}
	neighbour := shared.Project{ID: "neighbour", Path: t.TempDir(), RuntimePath: t.TempDir(), ReadOnly: true}
	if err := a.shared().Save(shared.Config{Version: shared.Schema, Name: "test", Port: 6770, Projects: []shared.Project{p, neighbour}}); err != nil {
		t.Fatal(err)
	}
	if err := a.SyncProject(p); err != nil {
		t.Fatal(err)
	}
	content := readFixture(t, filepath.Join(p.RuntimePath, "AGENTS.platform.md"))
	for _, expected := range []string{"## Связанные проекты", neighbour.RuntimePath, "/workspace/projects/neighbour", "read-only", neighbour.RuntimePath + "/AGENTS.md"} {
		if !strings.Contains(content, expected) {
			t.Fatalf("contract is missing %q", expected)
		}
	}
}
