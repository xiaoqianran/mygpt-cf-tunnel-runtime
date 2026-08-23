package runtime

import (
	"os"
	"strings"
	"testing"
	"time"
)

func newTestRuntime(t *testing.T, cfg Config) *Runtime {
	t.Helper()
	rt, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return rt
}

func testConfig() Config {
	cfg := DefaultConfig()
	cfg.ForegroundWait = 500 * time.Millisecond
	cfg.ObserveWait = 2 * time.Second
	cfg.ExecutionLimit = 5 * time.Second
	cfg.TerminateGrace = 20 * time.Millisecond
	cfg.CompletedTTL = time.Minute
	cfg.MaxTasks = 8
	cfg.MaxOutputBytes = 1024
	return cfg
}

func TestExecuteCompletesFastCommand(t *testing.T) {
	rt := newTestRuntime(t, testConfig())

	got, err := rt.Execute(`printf 'hello'`)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateCompleted {
		t.Fatalf("state = %q, want %q", got.State, StateCompleted)
	}
	if got.Output != "hello" {
		t.Fatalf("output = %q, want hello", got.Output)
	}
	if got.ExitCode == nil || *got.ExitCode != 0 {
		t.Fatalf("exit code = %v, want 0", got.ExitCode)
	}
}

func TestExecuteTransitionsToRunningWithoutAgentPrediction(t *testing.T) {
	cfg := testConfig()
	cfg.ForegroundWait = 20 * time.Millisecond
	rt := newTestRuntime(t, cfg)
	marker := t.TempDir() + "/release"
	command := `printf 'started'; while [ ! -e "` + marker + `" ]; do sleep 0.01; done; printf ' done'`

	got, err := rt.Execute(command)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateRunning {
		t.Fatalf("state = %q, want %q", got.State, StateRunning)
	}
	if got.TaskID == "" {
		t.Fatal("missing task id")
	}
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	got, ok := rt.Observe(got.TaskID)
	if !ok {
		t.Fatal("task disappeared")
	}
	if got.State != StateCompleted {
		t.Fatalf("final state = %q, want %q", got.State, StateCompleted)
	}
	if got.Output != "started done" {
		t.Fatalf("output = %q", got.Output)
	}
}

func TestExecutionLimitFailsTask(t *testing.T) {
	cfg := testConfig()
	cfg.ForegroundWait = 5 * time.Millisecond
	cfg.ExecutionLimit = 40 * time.Millisecond
	rt := newTestRuntime(t, cfg)

	got, err := rt.Execute(`sleep 10`)
	if err != nil {
		t.Fatal(err)
	}
	for got.State == StateRunning {
		var ok bool
		got, ok = rt.Observe(got.TaskID)
		if !ok {
			t.Fatal("task disappeared")
		}
	}
	if got.State != StateFailed {
		t.Fatalf("state = %q, want %q", got.State, StateFailed)
	}
	if !strings.Contains(got.Error, "execution limit exceeded") {
		t.Fatalf("error = %q", got.Error)
	}
}

func TestBoundedOutputKeepsTail(t *testing.T) {
	b := newBoundedBuffer(5)
	_, _ = b.Write([]byte("abcdef"))
	got, truncated := b.Snapshot()
	if got != "bcdef" || !truncated {
		t.Fatalf("got (%q, %v), want (%q, true)", got, truncated, "bcdef")
	}
}

func TestCapacityEvictsCompletedTaskBeforeRejectingWork(t *testing.T) {
	cfg := testConfig()
	cfg.MaxTasks = 1
	rt := newTestRuntime(t, cfg)

	first, err := rt.Execute(`true`)
	if err != nil || first.State != StateCompleted {
		t.Fatalf("first execute: state=%q err=%v", first.State, err)
	}
	second, err := rt.Execute(`printf second`)
	if err != nil {
		t.Fatal(err)
	}
	if second.State != StateCompleted || second.Output != "second" {
		t.Fatalf("second execute: %+v", second)
	}
}

func TestCloseTerminatesRunningTaskAndRejectsNewWork(t *testing.T) {
	cfg := testConfig()
	cfg.ForegroundWait = 5 * time.Millisecond
	rt := newTestRuntime(t, cfg)

	got, err := rt.Execute(`sleep 10`)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateRunning {
		t.Fatalf("state = %q, want running", got.State)
	}

	rt.Close()
	final, ok := rt.Observe(got.TaskID)
	if !ok || final.State == StateRunning {
		t.Fatalf("task still running after close: %+v", final)
	}
	if _, err := rt.Execute(`true`); err != ErrClosed {
		t.Fatalf("execute after close error = %v, want %v", err, ErrClosed)
	}
}

func TestNewRejectsInvalidConfig(t *testing.T) {
	cfg := testConfig()
	cfg.MaxOutputBytes = 0
	if _, err := New(cfg); err == nil {
		t.Fatal("New accepted zero max output bytes")
	}
}

func TestCancelStopsRunningTask(t *testing.T) {
	cfg := testConfig()
	cfg.ForegroundWait = 5 * time.Millisecond
	cfg.TerminateGrace = 20 * time.Millisecond
	rt := newTestRuntime(t, cfg)

	got, err := rt.Execute(`sleep 10`)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateRunning {
		t.Fatalf("state = %q, want running", got.State)
	}
	if !rt.Cancel(got.TaskID) {
		t.Fatal("Cancel did not find task")
	}

	final, ok := rt.Observe(got.TaskID)
	if !ok {
		t.Fatal("cancelled task disappeared")
	}
	if final.State != StateFailed {
		t.Fatalf("state = %q, want failed", final.State)
	}
	if final.Error != "cancelled" {
		t.Fatalf("error = %q, want cancelled", final.Error)
	}
}

func TestCancelUnknownTask(t *testing.T) {
	rt := newTestRuntime(t, testConfig())
	if rt.Cancel("missing") {
		t.Fatal("Cancel reported unknown task as found")
	}
}
