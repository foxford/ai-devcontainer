package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	shared "github.com/foxford/ai-devcontainer/bin/adc/internal"
	"github.com/foxford/ai-devcontainer/bin/adc/internal/testutil"
)

func TestMain(m *testing.M) {
	if os.Getenv("ADC_PROJECT_DOCKER_FIXTURE") == "1" {
		if len(os.Args) > 2 && os.Args[1] == "container" && os.Args[2] == "ls" {
			os.Exit(0) // No running workspace: defer map delivery.
		}
		os.Exit(3)
	}
	os.Exit(m.Run())
}

func relationCLIOutput(t *testing.T, args ...string) string {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	previous := os.Stdout
	os.Stdout = writer
	err = Run(args)
	os.Stdout = previous
	_ = writer.Close()
	output, readErr := io.ReadAll(reader)
	_ = reader.Close()
	if err != nil || readErr != nil {
		t.Fatalf("%q: %v %v\n%s", args, err, readErr, output)
	}
	return string(output)
}

func TestProjectRelationCLIShortExplicitListJSONAndRemove(t *testing.T) {
	t.Setenv("ADC_RUNTIME", "0")
	t.Setenv("ADC_HOME", t.TempDir())
	t.Setenv("AI_DEVCONTAINER_HOME", testutil.Root(t))
	previous, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	first, second := t.TempDir(), t.TempDir()
	for _, path := range []string{first, second} {
		if err := shared.Run(path, "git", "init", "-q", "-b", "main"); err != nil {
			t.Fatal(err)
		}
	}
	fixture := t.TempDir()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	name := "docker"
	if filepath.Ext(binary) == ".exe" {
		name += ".exe"
	}
	if err := os.WriteFile(filepath.Join(fixture, name), data, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fixture+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ADC_PROJECT_DOCKER_FIXTURE", "1")
	relationCLIOutput(t, "workspace", "init", "relations")
	if output := relationCLIOutput(t, "project", "list", "--json"); strings.TrimSpace(output) != "[]" {
		t.Fatal("empty registry is not a JSON array", output)
	}
	relationCLIOutput(t, "project", "add", first, "--id", "first")
	relationCLIOutput(t, "project", "add", second, "--id", "second", "--readonly")
	if err := os.Chdir(first); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(previous) })
	if output := relationCLIOutput(t, "project", "relate", "second"); !strings.Contains(output, "first ↔ second") || !strings.Contains(output, "Карта обновится") {
		t.Fatal("short form did not resolve current project or defer delivery", output)
	}
	var projects []shared.Project
	if err := json.Unmarshal([]byte(relationCLIOutput(t, "project", "list", "--json")), &projects); err != nil || len(projects) != 2 || strings.Join(projects[0].Related, ",") != "second" || strings.Join(projects[1].Related, ",") != "first" || !projects[1].ReadOnly {
		t.Fatal("JSON does not show both sides and mount mode", projects, err)
	}
	if output := relationCLIOutput(t, "project", "list"); !strings.Contains(output, "Связан с") || !strings.Contains(output, "ro") {
		t.Fatal("list is not a readable table", output)
	}
	relationCLIOutput(t, "project", "unrelate", "first", "second")
	if output := relationCLIOutput(t, "project", "list", "--json"); strings.Contains(output, `"related"`) {
		t.Fatal("unrelate retained one side", output)
	}
	relationCLIOutput(t, "project", "relate", "second", "first")
	relationCLIOutput(t, "project", "rm", "second")
	if output := relationCLIOutput(t, "project", "list", "--json"); strings.Contains(output, `"second"`) || strings.Contains(output, `"related"`) {
		t.Fatal("rm retained incoming relation", output)
	}
	if _, err := os.Stat(second); err != nil {
		t.Fatal("rm removed project files", err)
	}
	for _, args := range [][]string{{"project", "relate"}, {"project", "unrelate"}, {"project", "relate", "first", "first"}, {"project", "relate", "missing"}} {
		if err := Run(args); err == nil {
			t.Fatal("accepted invalid CLI relation", args)
		}
	}
}
