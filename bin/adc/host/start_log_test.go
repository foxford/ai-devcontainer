package host

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	shared "github.com/foxford/ai-devcontainer/bin/adc/internal"
)

func TestStartLogPerAttempt(t *testing.T) {
	a := &App{State: t.TempDir()}
	for _, failure := range []bool{false, true} {
		err := a.logStart(func(s *startupSession) error {
			s.since = time.Time{}
			fmt.Fprintln(s.out, "build stdout")
			fmt.Fprintln(s.stderr, "build stderr")
			s.writeRuntimeLogs([]byte("2030-01-01T00:00:00.123456789Z npm ETARGET\n2030-01-01T00:00:00.123456789Z " + pairingEvent + "\n"))
			if s.since.Format(time.RFC3339Nano) != "2030-01-01T00:00:00.12345679Z" {
				t.Fatal(s.since)
			}
			if failure {
				return errors.New("startup failed")
			}
			var terminal bytes.Buffer
			printWorkspacePairing(s.out, &terminal, 6770, "orca://pair?code=test-only")
			if !strings.Contains(terminal.String(), "test-only") {
				t.Fatal(terminal.String())
			}
			return nil
		})
		if (err != nil) != failure {
			t.Fatal(err)
		}
	}
	files, err := filepath.Glob(filepath.Join(a.State, "logs", "workspace-start-*.log"))
	if err != nil || len(files) != 2 {
		t.Fatal(files, err)
	}
	failures := 0
	for _, file := range files {
		info, err := os.Stat(file)
		if err != nil || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
			t.Fatal(info, err)
		}
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		for _, want := range []string{file, "build stdout", "build stderr", "npm ETARGET"} {
			if !strings.Contains(text, want) {
				t.Fatalf("missing %s: %s", want, text)
			}
		}
		if strings.Contains(text, "test-only") {
			t.Fatal("pairing credential in log")
		}
		failures += strings.Count(text, "adc: startup failed")
	}
	if failures != 1 {
		t.Fatal("incorrect error count", failures)
	}
}

func TestStartInterrupt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX signals and Docker fixture")
	}
	if dir := os.Getenv("ADC_TEST_START_DIR"); dir != "" {
		a := &App{State: dir, Platform: dir}
		if err := a.Start(); err == nil || !strings.Contains(err.Error(), "запуск отменён") {
			t.Fatal(err)
		}
		return
	}
	dir := t.TempDir()
	a := &App{State: dir}
	if err := a.shared().Save(shared.Config{Version: shared.Schema, Name: "test", Port: 6770}); err != nil {
		t.Fatal(err)
	}
	// Resume a replacement already preparing. Keep both the journal and backup.
	if err := os.WriteFile(a.replacementPath(), []byte(`{"version":1,"container":"adc-test","backup":"adc-test-previous-1234567890abcdef","token":"1234567890abcdef","previousId":"old","key":"key"}`), 0600); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
case "$1" in
container) echo current ;;
inspect)
 case "$3" in
 *State*) echo '{"Status":"running","StartedAt":"2026-01-01T00:00:00Z"}' ;;
 *) echo '{"Id":"current","State":{"Status":"running"},"Config":{"Labels":{"adc.replacement":"1234567890abcdef"}}}' ;;
 esac ;;
exec) echo '{"state":"preparing","stage":"Installing","updated":"2026-01-01T00:00:01Z"}' ;;
logs)
 echo "2030-01-01T00:00:00Z runtime stderr" >&2
 sleep 20 &
 touch "$ADC_TEST_START_DIR/waiting"
 wait ;;
stop) echo "$2" > "$ADC_TEST_START_DIR/stopped" ;;
*) exit 12 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestStartInterrupt$")
	cmd.Env = append(os.Environ(), "ADC_TEST_START_DIR="+dir, "PATH="+dir+":"+os.Getenv("PATH"))
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for ctx.Err() == nil {
		if _, err := os.Stat(filepath.Join(dir, "waiting")); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Error(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("%v: %s", err, output.String())
	}
	stopped, err := os.ReadFile(filepath.Join(dir, "stopped"))
	if err != nil || string(stopped) != "current\n" {
		t.Fatal(string(stopped), err, output.String())
	}
	if _, err := os.Stat(a.replacementPath()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "runtime stderr") {
		t.Fatal(output.String())
	}
}
