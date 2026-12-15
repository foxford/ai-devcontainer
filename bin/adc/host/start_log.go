package host

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Files are private because build and runtime diagnostics may include local data.
type startLog struct {
	file   *os.File
	mu     sync.Mutex
	failed bool
}

func (l *startLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.failed {
		if _, err := l.file.Write(p); err != nil {
			l.failed = true
			fmt.Fprintln(os.Stderr, "Не удалось продолжить запись журнала:", err)
		}
	}
	// A full disk must not break the Docker command's output pipe.
	return len(p), nil
}

type startupSession struct {
	ctx         context.Context
	out, stderr io.Writer
	since       time.Time
}

func (a *App) logStart(run func(*startupSession) error) error {
	s := &startupSession{ctx: context.Background(), out: os.Stdout, stderr: os.Stderr, since: time.Now().UTC()}
	dir := filepath.Join(a.State, "logs")
	f, err := openStartLog(dir, s.since)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Не удалось открыть журнал запуска:", err)
		return run(s)
	}
	defer f.Close()
	log := &startLog{file: f}
	s.out = io.MultiWriter(os.Stdout, log)
	s.stderr = io.MultiWriter(os.Stderr, log)
	fmt.Fprintln(s.out, "Журнал запуска:", f.Name())
	err = run(s)
	if err != nil {
		fmt.Fprintln(log, "adc:", err)
	} else {
		fmt.Fprintln(s.out, "Запуск workspace завершён.")
	}
	fmt.Fprintln(s.out, "Журнал запуска:", f.Name())
	return err
}

func openStartLog(dir string, now time.Time) (*os.File, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	return os.CreateTemp(dir, "workspace-start-"+now.Format("20060102T150405Z")+"-*.log")
}

func (s *startupSession) run(name string, args ...string) error {
	cmd := startupCommand(s.ctx, name, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, s.out, s.stderr
	return cmd.Run()
}

func (s *startupSession) docker() dockerCommands {
	return dockerCommands{
		run: func(args ...string) error { return s.run("docker", args...) },
		output: func(args ...string) (string, error) {
			data, err := startupCommand(s.ctx, "docker", args...).CombinedOutput()
			if err != nil {
				return "", fmt.Errorf("docker %s: %w: %s", args[0], err, data)
			}
			return strings.TrimSpace(string(data)), nil
		},
	}
}

func startupCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = time.Second
	if ctx.Done() != nil {
		configureStartupProcess(cmd)
	}
	return cmd
}

// Read through the last poll (including ready/failed) without leaving a
// docker logs --follow process behind. Docker's --since is inclusive.
func (s *startupSession) runtimeLogs(container string) error {
	ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()
	data, err := startupCommand(ctx, "docker", "logs", "--timestamps", "--since", s.since.Format(time.RFC3339Nano), container).CombinedOutput()
	s.writeRuntimeLogs(data)
	return err
}

func (s *startupSession) writeRuntimeLogs(data []byte) {
	for len(data) > 0 {
		var line []byte
		line, data, _ = bytes.Cut(data, []byte("\n"))
		stamp, msg, _ := bytes.Cut(line, []byte(" "))
		if t, err := time.Parse(time.RFC3339Nano, string(stamp)); err == nil {
			if !t.Before(s.since) {
				s.since = t.Add(time.Nanosecond)
			}
		} else {
			msg = line
		}
		// The pairing event contains an access credential. Print the validated
		// link separately on the terminal only, after readiness.
		if bytes.Contains(msg, []byte("orca_server_ready")) || bytes.Contains(msg, []byte("orca://pair")) {
			continue
		}
		fmt.Fprintln(s.out, string(msg))
	}
}
