package host

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	shared "github.com/foxford/ai-devcontainer/bin/adc/internal"
)

type workspaceStartup struct {
	Status    string
	StartedAt time.Time
	Progress  shared.StartupStatus
}

func dockerStartup(ctx context.Context, container string) (workspaceStartup, error) {
	output := func(args ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		return startupCommand(ctx, "docker", args...).CombinedOutput()
	}
	var state struct {
		Status    string
		StartedAt time.Time
	}
	data, err := output("inspect", "--format", "{{json .State}}", container)
	if err != nil {
		if ctx.Err() != nil {
			return workspaceStartup{}, ctx.Err()
		}
		return workspaceStartup{}, fmt.Errorf("состояние Docker: %w: %s", err, data)
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return workspaceStartup{}, err
	}
	result := workspaceStartup{Status: state.Status, StartedAt: state.StartedAt, Progress: shared.StartupStatus{State: "preparing", Stage: "Запуск runtime"}}
	if data, err := output("exec", container, "cat", shared.StartupPath); err == nil {
		if progress, current := startupForBoot(data, state.StartedAt); current {
			result.Progress = progress
		}
	}
	return result, nil
}

func startupForBoot(data []byte, started time.Time) (shared.StartupStatus, bool) {
	var progress shared.StartupStatus
	if json.Unmarshal(data, &progress) != nil || progress.Updated.IsZero() || progress.Updated.Before(started) {
		return progress, false
	}
	return progress, progress.State == "preparing" || progress.State == "ready" || progress.State == "failed"
}

func startupSummary(state workspaceStartup) string {
	if state.Progress.State == "failed" {
		return state.Status + " (ошибка подготовки: " + state.Progress.Stage + ")"
	}
	if state.Status != "running" {
		return state.Status
	}
	if state.Progress.State == "ready" {
		return "running (готов)"
	}
	return "running (подготовка: " + state.Progress.Stage + ")"
}

func waitWorkspace(ctx context.Context, poll func(context.Context) (workspaceStartup, error), out io.Writer, interval, heartbeat time.Duration) error {
	started, printed := time.Now(), time.Time{}
	stage := ""
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		state, err := poll(ctx)
		if err != nil {
			return err
		}
		if state.Progress.State == "failed" {
			return fmt.Errorf("подготовка среды: %s", state.Progress.Stage)
		}
		if state.Status != "running" {
			return fmt.Errorf("runtime %s; последний этап: %s", state.Status, state.Progress.Stage)
		}
		if state.Progress.State == "ready" {
			return nil
		}
		if stage != state.Progress.Stage || time.Since(printed) >= heartbeat {
			stage, printed = state.Progress.Stage, time.Now()
			fmt.Fprintf(out, "[%s] Подготовка: %s\n", time.Since(started).Round(time.Second), strings.ReplaceAll(stage, "\n", " "))
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (a *App) waitForWorkspaceReady(c shared.Config, s *startupSession) (bool, error) {
	container := a.shared().Container(c)
	fmt.Fprintf(s.out, "Контейнер %s работает в фоне. Жду готовности среды.\n", container)
	var state workspaceStartup
	var logErr error
	err := waitWorkspace(s.ctx, func(ctx context.Context) (workspaceStartup, error) {
		var err error
		state, err = dockerStartup(ctx, container)
		if ctx.Err() != nil {
			return state, ctx.Err()
		}
		if state.StartedAt.After(s.since) {
			s.since = state.StartedAt
		}
		if e := s.runtimeLogs(container); e != nil && ctx.Err() == nil {
			if logErr == nil {
				fmt.Fprintln(s.stderr, "Не удалось прочитать вывод контейнера:", e)
			}
			logErr = e
		} else {
			logErr = nil
		}
		return state, err
	}, s.out, time.Second, 15*time.Second)
	if err != nil {
		return false, err
	}
	pairingURL, _ := dockerPairing(s.ctx, container, state.StartedAt)
	if err := s.ctx.Err(); err != nil {
		return false, err
	}
	fmt.Fprintln(s.out, "Готово. Workspace работает в фоне; консоль свободна.")
	printWorkspacePairing(s.out, os.Stdout, c.Port, pairingURL)
	return true, nil
}
