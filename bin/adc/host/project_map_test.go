package host

import (
	"bytes"
	"errors"
	"testing"

	shared "github.com/foxford/ai-devcontainer/bin/adc/internal"
)

func TestRefreshProjectMapPreservesStoppedWorkspaceAndReportsFailures(t *testing.T) {
	a := &App{State: t.TempDir()}
	if err := a.shared().Save(shared.Config{Version: shared.Schema, Name: "map", Port: 6770}); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"absent", "exited", "paused", "running"} {
		fixture := replacementDocker{containers: map[string]*workspaceContainer{}}
		if state != "absent" {
			container := &workspaceContainer{ID: "same-id"}
			container.State.Status = state
			fixture.containers["adc-map"] = container
		}
		called := false
		var out bytes.Buffer
		err := a.refreshProjectMap(fixture.commands(), func() error { called = true; return nil }, &out)
		if err != nil || called != (state == "running") || len(fixture.calls) != 0 || out.Len() == 0 {
			t.Fatalf("state=%s called=%v output=%s err=%v", state, called, &out, err)
		}
	}
	failure := errors.New("Docker unavailable")
	if err := a.refreshProjectMap(dockerCommands{output: func(...string) (string, error) { return "", failure }}, func() error { t.Fatal("applied despite inspection failure"); return nil }, &bytes.Buffer{}); !errors.Is(err, failure) {
		t.Fatal("Docker error hidden", err)
	}
	container := &workspaceContainer{ID: "same-id"}
	container.State.Status = "running"
	fixture := replacementDocker{containers: map[string]*workspaceContainer{"adc-map": container}}
	if err := a.refreshProjectMap(fixture.commands(), func() error { return failure }, &bytes.Buffer{}); !errors.Is(err, failure) {
		t.Fatal("delivery error hidden", err)
	}
}
