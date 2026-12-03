package shared

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestProjectRelationsLegacyViewIsReciprocalAndDoesNotMutate(t *testing.T) {
	c := Config{Projects: []Project{
		{ID: "a", Related: []string{"b", "b"}, Description: "keep"},
		{ID: "b"}, {ID: "c", Related: []string{"b"}, ReadOnly: true},
	}}
	before, _ := json.Marshal(c)
	view, err := ProjectRelations(c)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(view.Projects[0].Related, []string{"b"}) || !reflect.DeepEqual(view.Projects[1].Related, []string{"a", "c"}) || !reflect.DeepEqual(view.Projects[2].Related, []string{"b"}) {
		t.Fatalf("unexpected view: %+v", view.Projects)
	}
	neighbours, err := RelatedProjects(c, "a")
	if err != nil || len(neighbours) != 1 || neighbours[0].ID != "b" {
		t.Fatalf("relation followed a transitive edge: %+v %v", neighbours, err)
	}
	after, _ := json.Marshal(c)
	if string(before) != string(after) || view.Projects[0].Description != "keep" || !view.Projects[2].ReadOnly {
		t.Fatal("read mutated the registry or lost project fields")
	}
	for _, records := range [][]Project{
		{{ID: "a", Related: []string{"missing"}}},
		{{ID: "a", Related: []string{"a"}}},
		{{ID: "a"}, {ID: "a"}},
	} {
		if _, err := ProjectRelations(Config{Projects: records}); err == nil {
			t.Fatal("accepted corrupt relations", records)
		}
	}
}

func TestChangeProjectRelationCurrentDirectoryWorktreeAndIdempotency(t *testing.T) {
	a, root := capabilityFixture(t)
	other := t.TempDir()
	c, _ := a.Load()
	c.Projects = append(c.Projects, Project{ID: "other", Path: other, RuntimePath: "/projects/other", ReadOnly: true, Description: "retain"})
	if err := a.Save(c); err != nil {
		t.Fatal(err)
	}
	if err := Run(root, "git", "-c", "user.name=ADC", "-c", "user.email=adc@example.invalid", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-qm", "fixture"); err != nil {
		t.Fatal(err)
	}
	worktree := filepath.Join(t.TempDir(), "task")
	if err := Run(root, "git", "worktree", "add", "--detach", "-q", worktree); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(worktree, "src")
	if err := os.Mkdir(nested, 0755); err != nil {
		t.Fatal(err)
	}
	p, q, changed, err := a.ChangeProjectRelation(nested, []string{"other"}, false)
	if err != nil || !changed || p.ID != "app" || q.ID != "other" {
		t.Fatalf("current worktree: %s %s changed=%v err=%v", p.ID, q.ID, changed, err)
	}
	if _, _, changed, err := a.ChangeProjectRelation("", []string{"other", "app"}, false); err != nil || changed {
		t.Fatal("repeat changed relation", changed, err)
	}
	got, err := a.Load()
	if err != nil || !reflect.DeepEqual(got.Projects[0].Related, []string{"other"}) || !reflect.DeepEqual(got.Projects[1].Related, []string{"app"}) || !got.Projects[1].ReadOnly || got.Projects[1].Description != "retain" || !reflect.DeepEqual(got.Projects[0].Capabilities, c.Projects[0].Capabilities) {
		t.Fatalf("incorrect stored graph: %+v %v", got, err)
	}
	before, _ := os.ReadFile(filepath.Join(a.State, "workspace.json"))
	for _, ids := range [][]string{nil, {"app", "app"}, {"app", "missing"}, {"app", "other", "extra"}} {
		if _, _, _, err := a.ChangeProjectRelation(root, ids, false); err == nil {
			t.Fatal("accepted invalid request", ids)
		}
	}
	if _, _, _, err := a.ChangeProjectRelation(t.TempDir(), []string{"other"}, false); err == nil {
		t.Fatal("accepted an unregistered current directory")
	}
	after, _ := os.ReadFile(filepath.Join(a.State, "workspace.json"))
	if string(before) != string(after) {
		t.Fatal("invalid request changed registry")
	}
	for _, wantChanged := range []bool{true, false} {
		if _, _, changed, err := a.ChangeProjectRelation(nested, []string{"other"}, true); err != nil || changed != wantChanged {
			t.Fatal("unrelate result", changed, err)
		}
	}
	got, _ = a.Load()
	for _, p := range got.Projects {
		if len(p.Related) != 0 {
			t.Fatal("unrelate left one side", got)
		}
	}
}

func TestChangeProjectRelationRuntimeAndConcurrentWriters(t *testing.T) {
	a, root := capabilityFixture(t)
	a.Runtime = runtime.GOOS != "windows"
	c, _ := a.Load()
	if a.Runtime {
		c.Projects[0].RuntimePath = root
	}
	for _, id := range []string{"b", "c"} {
		c.Projects = append(c.Projects, Project{ID: id, Path: t.TempDir(), RuntimePath: "/projects/" + id})
	}
	if err := a.Save(c); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for _, id := range []string{"b", "c"} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			if _, _, _, err := a.ChangeProjectRelation(root, []string{id}, false); err != nil {
				t.Error(err)
			}
		}(id)
	}
	wg.Wait()
	got, err := a.Load()
	if err != nil || strings.Join(got.Projects[0].Related, ",") != "b,c" {
		t.Fatalf("concurrent write lost relation: %+v %v", got, err)
	}
}
