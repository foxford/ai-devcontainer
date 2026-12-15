package host

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/foxford/ai-devcontainer/bin/adc/internal/testutil"
)

func TestCompilerPinsMatchBootstrap(t *testing.T) {
	for target, hash := range compilerSHA256 {
		script := "install.sh"
		if strings.HasPrefix(target, "windows-") {
			script = "install.ps1"
		}
		data, err := os.ReadFile(filepath.Join(testutil.Root(t), script))
		if err != nil || !strings.Contains(string(data), compilerVersion) || !strings.Contains(string(data), hash) {
			t.Fatalf("compiler pin for %s differs from %s: %v", target, script, err)
		}
	}
}

func TestUpdateCompilerRecovery(t *testing.T) {
	a := &App{State: t.TempDir()}
	system, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	noFetch := func(Artifact, string) error { t.Fatal("unnecessary download"); return nil }
	if got, err := a.updateCompiler(noFetch); err != nil || got != system {
		t.Fatal(got, err)
	}
	t.Setenv("PATH", t.TempDir())
	root := filepath.Join(a.State, "toolchains", compilerVersion)
	dest := filepath.Join(root, "go")
	if err := os.MkdirAll(dest, 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dest, "partial")
	if err := os.WriteFile(marker, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("checksum failed")
	_, err = a.updateCompiler(func(asset Artifact, file string) error {
		target := runtime.GOOS + "-" + runtime.GOARCH
		if !strings.HasPrefix(asset.URL, "https://go.dev/dl/"+compilerVersion+"."+target+".") || asset.SHA256 != compilerSHA256[target] {
			t.Fatal(asset)
		}
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 1 {
		t.Fatal("staging directory leaked", entries, err)
	}
	if err := publishCompiler(filepath.Join(root, "missing"), dest); err == nil {
		t.Fatal("missing source accepted")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("lost partial installation", err)
	}
	source := filepath.Join(root, "fixture")
	if err := os.MkdirAll(filepath.Join(source, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	name := "go"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.WriteFile(filepath.Join(source, "bin", name), []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := publishCompiler(source, dest); err != nil {
		t.Fatal(err)
	}
	if got, err := a.updateCompiler(noFetch); err != nil || got != filepath.Join(dest, "bin", name) {
		t.Fatal(got, err)
	}
	copies, err := filepath.Glob(filepath.Join(root, ".previous-*", "go", "partial"))
	if err != nil || len(copies) != 1 {
		t.Fatal(copies, err)
	}
}
