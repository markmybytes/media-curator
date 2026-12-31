package actions

import (
	"strings"
	"testing"

	"github.com/markmybytes/media-curator/internal/fileops"
)

func newFileOps(t *testing.T, dry bool) (*fileops.FileOps, *[]string) {
	t.Helper()
	logs := []string{}
	ops, err := fileops.NewFileOps(dry, "move", func(line string) { logs = append(logs, line) })
	if err != nil {
		t.Fatal(err)
	}
	return ops, &logs
}

func TestActionQueueAddsActions(t *testing.T) {
	ops, _ := newFileOps(t, false)
	queue := NewActionQueue(ops)
	called := []int{}
	queue.Add(func() error { called = append(called, 1); return nil }, "Action 1")
	queue.Add(func() error { called = append(called, 2); return nil }, "Action 2")
	if len(called) != 0 {
		t.Fatalf("called before commit: %v", called)
	}
}

func TestActionQueueCommitExecutes(t *testing.T) {
	ops, _ := newFileOps(t, false)
	queue := NewActionQueue(ops)
	called := []int{}
	queue.Add(func() error { called = append(called, 1); return nil }, "Action 1")
	queue.Add(func() error { called = append(called, 2); return nil }, "Action 2")
	if err := queue.Commit(); err != nil {
		t.Fatal(err)
	}
	if len(called) != 2 || called[0] != 1 || called[1] != 2 {
		t.Fatalf("called = %v", called)
	}
}

func TestActionQueueCommitWithArgs(t *testing.T) {
	ops, _ := newFileOps(t, false)
	queue := NewActionQueue(ops)
	results := []int{}
	add := func(x, y int) func() error {
		return func() error { results = append(results, x+y); return nil }
	}
	queue.Add(add(1, 2), "Add 1+2")
	queue.Add(add(3, 4), "Add 3+4")
	if err := queue.Commit(); err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 || results[0] != 3 || results[1] != 7 {
		t.Fatalf("results = %v", results)
	}
}

func TestActionQueueDryRun(t *testing.T) {
	ops, logs := newFileOps(t, true)
	queue := NewActionQueue(ops)
	called := []int{}
	queue.Add(func() error { called = append(called, 1); return nil }, "Test action 1")
	queue.Add(func() error { return nil }, "Test action 2")
	if err := queue.Commit(); err != nil {
		t.Fatal(err)
	}
	if len(called) != 0 {
		t.Fatalf("dry run executed: %v", called)
	}
	joined := strings.Join(*logs, "\n")
	for _, want := range []string{"[DRY-RUN]", "Test action 1", "Test action 2"} {
		if !strings.Contains(joined, want) {
			t.Errorf("logs missing %q: %v", want, *logs)
		}
	}
}

func TestActionQueueClear(t *testing.T) {
	ops, _ := newFileOps(t, false)
	queue := NewActionQueue(ops)
	called := []int{}
	queue.Add(func() error { called = append(called, 1); return nil }, "Action 1")
	queue.Clear()
	if err := queue.Commit(); err != nil {
		t.Fatal(err)
	}
	if len(called) != 0 {
		t.Fatalf("called = %v", called)
	}
}

func TestActionQueueEmptyCommit(t *testing.T) {
	ops, logs := newFileOps(t, true)
	queue := NewActionQueue(ops)
	if err := queue.Commit(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(*logs, "\n"), "No actions") {
		t.Fatalf("logs = %v", *logs)
	}
}
