package gate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/CosminMilica/arix/internal/plan"
	"github.com/CosminMilica/arix/internal/runner"
)

func TestTable(t *testing.T) {
	p := &plan.Plan{Jobs: []plan.Job{
		{ID: "a", Name: "check a", Stage: "check"},
		{ID: "b", Name: "check b", Stage: "check"},
		{ID: "c", Name: "kernel", Stage: "verify"},
	}}
	pass := map[string]*runner.Result{
		"a": {ID: "a", Status: runner.Success, Seconds: 3},
		"b": {ID: "b", Status: runner.Success},
		"c": {ID: "c", Status: runner.Success},
	}
	if _, ok := Table(p, pass); !ok {
		t.Fatal("all passed: want ok")
	}

	fail := map[string]*runner.Result{
		"a": {ID: "a", Status: runner.Success},
		"b": {ID: "b", Status: runner.Failure, Steps: []runner.StepResult{{Name: "lint", Status: runner.Success}, {Name: "test", Status: runner.Failure}}},
	}
	table, ok := Table(p, fail)
	if ok {
		t.Fatal("a failure and a missing job: want not ok")
	}
	for _, want := range []string{"| check | check b | ❌ fail | 0s | test |", "| verify | kernel | ⏭️ did not run |"} {
		if !strings.Contains(table, want) {
			t.Errorf("table lacks %q:\n%s", want, table)
		}
	}

	empty, ok := Table(&plan.Plan{Changed: []string{}}, nil)
	if !ok || !strings.Contains(empty, "nothing changed") {
		t.Errorf("empty plan: %v\n%s", ok, empty)
	}
}

func TestCollect(t *testing.T) {
	dir := t.TempDir()
	for _, id := range []string{"a", "b"} {
		sub := filepath.Join(dir, "arix-result-"+id)
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(runner.Result{ID: id, Status: runner.Success})
		if err := os.WriteFile(filepath.Join(sub, runner.ResultFile), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rs, err := Collect(dir)
	if err != nil || len(rs) != 2 || rs["b"].Status != runner.Success {
		t.Fatalf("%v, %v", rs, err)
	}
}
