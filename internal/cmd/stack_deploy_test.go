package cmd

import (
	"strings"
	"testing"

	"github.com/nottelabs/notte-cli/bundle"
	"github.com/nottelabs/notte-cli/internal/api"
	"github.com/nottelabs/notte-cli/internal/project"
)

func inProject(dir, name string) *project.Project {
	return &project.Project{Dir: dir, ProjectConfig: project.ProjectConfig{Name: name}}
}

func dirFunction(name, entrypoint string, proj *project.Project) project.Function {
	return project.Function{Name: name, Entrypoint: entrypoint, Dir: true, Project: proj}
}

// planFor plans a deploy of fns, each with source hash "sha-<name>".
func planFor(t *testing.T, lock *project.Lock, remote []api.FunctionListItemResponse, fns ...project.Function) ([]plannedWrite, []string, error) {
	t.Helper()
	prep := &prepared{
		selected:  fns,
		config:    map[string]project.FunctionConfig{},
		artifacts: map[string]*bundle.Result{},
	}
	for _, fn := range fns {
		prep.config[fn.ID()] = project.FunctionConfig{}
		prep.artifacts[fn.ID()] = &bundle.Result{SourceSHA256: "sha-" + fn.Name, ArtifactSHA256: "art-" + fn.Name}
	}
	present := map[string]bool{}
	for _, fn := range fns {
		present[fn.Entrypoint] = true
	}
	return planWrites(prep, lock, "prod", remote, present, false)
}

func remoteFn(id, name string) api.FunctionListItemResponse {
	return api.FunctionListItemResponse{FunctionId: id, Name: &name}
}

// one takes planFor's results and returns its only write.
func one(t *testing.T) func([]plannedWrite, []string, error) plannedWrite {
	return func(writes []plannedWrite, _ []string, err error) plannedWrite {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if len(writes) != 1 {
			t.Fatalf("want one write, got %d: %+v", len(writes), writes)
		}
		return writes[0]
	}
}

func projectOf(w plannedWrite) string {
	if w.project == nil {
		return "<none>"
	}
	return *w.project
}

// A new function in a project folder is created in that project; one outside
// every project folder sends none.
func TestPlanCreatesInTheFolderProject(t *testing.T) {
	lock := &project.Lock{}
	report := dirFunction("report", "scrapers/report/main.py", inProject("scrapers", "Scrapers"))
	hello := dirFunction("hello", "hello/main.py", nil)

	writes, _, err := planFor(t, lock, nil, report, hello)
	if err != nil {
		t.Fatal(err)
	}
	if len(writes) != 2 {
		t.Fatalf("want two creates, got %+v", writes)
	}
	for _, w := range writes {
		want := "<none>"
		if w.fn.Project != nil {
			want = "Scrapers"
		}
		if w.verb() != "create" || !w.upload || projectOf(w) != want {
			t.Errorf("%s: want create with project %s, got %s with %s", w.fn.ID(), want, w.verb(), projectOf(w))
		}
	}
}

// Unchanged code in the project the lock records is not written again. The
// API matches names ignoring case and whitespace, so neither is a move.
func TestPlanLeavesAFunctionInItsProject(t *testing.T) {
	lock := &project.Lock{}
	lock.Record("scrapers/report/main.py", "prod", project.EnvState{
		FunctionID: "f1", SourceSHA256: "sha-report", Project: "scrapers ",
	})
	report := dirFunction("report", "scrapers/report/main.py", inProject("scrapers", "Scrapers"))
	writes, unchanged, err := planFor(t, lock, []api.FunctionListItemResponse{remoteFn("f1", "report")}, report)
	if err != nil || len(writes) != 0 || len(unchanged) != 1 {
		t.Fatalf("want unchanged, got writes %+v unchanged %v err %v", writes, unchanged, err)
	}
}

// project.toml renamed, or a grouping folder made a project: the code is the
// same, so only the project is sent.
func TestPlanMovesWhenTheFolderProjectChanged(t *testing.T) {
	for _, recorded := range []string{"Old", ""} {
		lock := &project.Lock{}
		lock.Record("scrapers/report/main.py", "prod", project.EnvState{
			FunctionID: "f1", SourceSHA256: "sha-report", Project: recorded,
		})
		report := dirFunction("report", "scrapers/report/main.py", inProject("scrapers", "Scrapers"))
		w := one(t)(planFor(t, lock, nil, report))
		if w.verb() != "move" || w.upload || w.existingID != "f1" || projectOf(w) != "Scrapers" {
			t.Errorf("recorded %q: want a move of f1 into Scrapers, got %s of %q into %s", recorded, w.verb(), w.existingID, projectOf(w))
		}
	}
}

// Outside every project folder, deploy takes a function out of a project
// only when deploy put it there. A project the console set is left alone.
func TestPlanClearsOnlyAProjectDeploySet(t *testing.T) {
	hello := dirFunction("hello", "hello/main.py", nil)

	lock := &project.Lock{}
	lock.Record("hello/main.py", "prod", project.EnvState{FunctionID: "f1", SourceSHA256: "sha-hello", Project: "Scrapers"})
	w := one(t)(planFor(t, lock, nil, hello))
	if w.verb() != "move" || projectOf(w) != "" || w.projectNote() != `out of project "Scrapers"` {
		t.Fatalf("want a move out of Scrapers, got %s into %s", w.verb(), projectOf(w))
	}

	lock = &project.Lock{}
	lock.Record("hello/main.py", "prod", project.EnvState{FunctionID: "f1", SourceSHA256: "old"})
	w = one(t)(planFor(t, lock, nil, hello))
	if w.verb() != "update" || w.project != nil {
		t.Fatalf("an update outside projects must send no project, got %s with %s", w.verb(), projectOf(w))
	}
}

// A function whose folder moved is found by the name its function has
// upstream, and updated and moved rather than created a second time.
func TestPlanFollowsAFunctionToAnotherProjectFolder(t *testing.T) {
	lock := &project.Lock{}
	lock.Record("scrapers/report/main.py", "prod", project.EnvState{FunctionID: "f1", SourceSHA256: "sha-report", Project: "Scrapers"})
	moved := dirFunction("report", "jobs/report/main.py", inProject("jobs", "Jobs"))
	remote := []api.FunctionListItemResponse{remoteFn("f1", "report")}

	w := one(t)(planFor(t, lock, remote, moved))
	if w.verb() != "update" || w.existingID != "f1" || w.movedFrom != "scrapers/report/main.py" || projectOf(w) != "Jobs" {
		t.Fatalf("want f1 updated from scrapers/report into Jobs, got %s of %q from %q into %s",
			w.verb(), w.existingID, w.movedFrom, projectOf(w))
	}

	// Moved out of every project: taken out of the one deploy set.
	top := dirFunction("report", "report/main.py", nil)
	w = one(t)(planFor(t, lock, remote, top))
	if w.existingID != "f1" || projectOf(w) != "" {
		t.Fatalf("want f1 moved out of its project, got %q into %s", w.existingID, projectOf(w))
	}
}

// Two functions of one name that both left their folders: deploy cannot tell
// which one moved, and says so instead of guessing or creating a third.
func TestPlanRefusesAnAmbiguousMove(t *testing.T) {
	lock := &project.Lock{}
	lock.Record("a/report/main.py", "prod", project.EnvState{FunctionID: "f1", SourceSHA256: "x"})
	lock.Record("b/report/main.py", "prod", project.EnvState{FunctionID: "f2", SourceSHA256: "y"})
	remote := []api.FunctionListItemResponse{remoteFn("f1", "report"), remoteFn("f2", "report")}
	_, _, err := planFor(t, lock, remote, dirFunction("report", "c/report/main.py", inProject("c", "C")))
	if err == nil || !strings.Contains(err.Error(), "a/report/main.py, b/report/main.py") {
		t.Fatalf("want an ambiguous move error naming both paths, got %v", err)
	}
}

// Names repeat across projects. A function the lock already tracks is never
// a duplicate of a new one of the same name in another project, but one the
// lock does not track still stops a create.
func TestPlanDuplicateGuardIgnoresTrackedFunctions(t *testing.T) {
	lock := &project.Lock{}
	lock.Record("a/report/main.py", "prod", project.EnvState{FunctionID: "f1", SourceSHA256: "sha-report", Project: "A"})
	a := dirFunction("report", "a/report/main.py", inProject("a", "A"))
	b := dirFunction("report", "b/report/main.py", inProject("b", "B"))

	w := one(t)(planFor(t, lock, []api.FunctionListItemResponse{remoteFn("f1", "report")}, a, b))
	if w.fn.ID() != "b/report" || w.verb() != "create" || projectOf(w) != "B" {
		t.Fatalf("want b/report created in B, got %s %s into %s", w.fn.ID(), w.verb(), projectOf(w))
	}

	_, _, err := planFor(t, &project.Lock{}, []api.FunctionListItemResponse{remoteFn("f9", "report")}, b)
	if err == nil || !strings.Contains(err.Error(), "would create a duplicate") {
		t.Fatalf("an untracked namesake must still stop a create, got %v", err)
	}
}

// One function left its folder and two selected functions of its name are
// new: deploy cannot tell which one it moved to. Deploying one by its path
// settles it.
func TestPlanRefusesAMoveWithSeveralDestinations(t *testing.T) {
	lock := &project.Lock{}
	lock.Record("a/report/main.py", "prod", project.EnvState{FunctionID: "f1", SourceSHA256: "x", Project: "A"})
	b := dirFunction("report", "b/report/main.py", inProject("b", "B"))
	c := dirFunction("report", "c/report/main.py", inProject("c", "C"))
	remote := []api.FunctionListItemResponse{remoteFn("f1", "report")}

	_, _, err := planFor(t, lock, remote, b, c)
	if err == nil || !strings.Contains(err.Error(), "b/report, c/report") {
		t.Fatalf("want a move error naming both destinations, got %v", err)
	}
	w := one(t)(planFor(t, lock, remote, b))
	if w.existingID != "f1" || w.movedFrom != "a/report/main.py" {
		t.Fatalf("deploying b/report alone should move f1 there, got %q from %q", w.existingID, w.movedFrom)
	}
}
