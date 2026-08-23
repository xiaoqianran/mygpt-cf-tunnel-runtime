package runtime

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

type State string

const (
	StateRunning   State = "running"
	StateCompleted State = "completed"
	StateFailed    State = "failed"
)

var (
	ErrCapacity = errors.New("runtime capacity reached")
	ErrClosed   = errors.New("runtime is closed")
)

type Config struct {
	ForegroundWait time.Duration
	ObserveWait    time.Duration
	ExecutionLimit time.Duration
	TerminateGrace time.Duration
	CompletedTTL   time.Duration
	MaxTasks       int
	MaxOutputBytes int
}

func DefaultConfig() Config {
	return Config{
		ForegroundWait: 8 * time.Second,
		ObserveWait:    10 * time.Second,
		ExecutionLimit: 30 * time.Minute,
		TerminateGrace: 2 * time.Second,
		CompletedTTL:   15 * time.Minute,
		MaxTasks:       128,
		MaxOutputBytes: 64 << 10,
	}
}

func (c Config) Validate() error {
	checks := []struct {
		name  string
		value time.Duration
	}{
		{"foreground wait", c.ForegroundWait},
		{"observe wait", c.ObserveWait},
		{"execution limit", c.ExecutionLimit},
		{"terminate grace", c.TerminateGrace},
		{"completed TTL", c.CompletedTTL},
	}
	for _, check := range checks {
		if check.value <= 0 {
			return fmt.Errorf("%s must be positive", check.name)
		}
	}
	if c.MaxTasks <= 0 {
		return fmt.Errorf("max tasks must be positive")
	}
	if c.MaxOutputBytes <= 0 {
		return fmt.Errorf("max output bytes must be positive")
	}
	return nil
}

type Snapshot struct {
	TaskID          string
	State           State
	Output          string
	OutputTruncated bool
	ExitCode        *int
	Error           string
}

type Runtime struct {
	cfg Config

	mu     sync.RWMutex
	tasks  map[string]*task
	closed bool
}

func New(cfg Config) (*Runtime, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &Runtime{cfg: cfg, tasks: make(map[string]*task)}, nil
}

func (r *Runtime) Execute(command string) (Snapshot, error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return Snapshot{}, ErrClosed
	}
	r.pruneLocked(time.Now())
	if len(r.tasks) >= r.cfg.MaxTasks {
		r.evictOldestCompletedLocked()
	}
	if len(r.tasks) >= r.cfg.MaxTasks {
		r.mu.Unlock()
		return Snapshot{}, ErrCapacity
	}

	id, err := newTaskID()
	if err != nil {
		r.mu.Unlock()
		return Snapshot{}, fmt.Errorf("generate task id: %w", err)
	}

	t := newTask(id, r.cfg.MaxOutputBytes)
	if err := t.start(command, r.cfg); err != nil {
		r.mu.Unlock()
		return Snapshot{}, err
	}
	r.tasks[id] = t
	r.mu.Unlock()

	return t.waitForFinish(r.cfg.ForegroundWait), nil
}

func (r *Runtime) Observe(id string) (Snapshot, bool) {
	r.mu.Lock()
	r.pruneLocked(time.Now())
	t, ok := r.tasks[id]
	r.mu.Unlock()
	if !ok {
		return Snapshot{}, false
	}
	return t.waitForFinish(r.cfg.ObserveWait), true
}

func (r *Runtime) Cancel(id string) bool {
	r.mu.RLock()
	t, ok := r.tasks[id]
	r.mu.RUnlock()
	if !ok {
		return false
	}
	t.stop("cancelled", r.cfg.TerminateGrace)
	return true
}

func (r *Runtime) Close() {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	tasks := make([]*task, 0, len(r.tasks))
	for _, t := range r.tasks {
		tasks = append(tasks, t)
	}
	r.mu.Unlock()

	var wg sync.WaitGroup
	wg.Add(len(tasks))
	for _, t := range tasks {
		go func() {
			defer wg.Done()
			t.stop("runtime closed", r.cfg.TerminateGrace)
		}()
	}
	wg.Wait()
}

func (r *Runtime) pruneLocked(now time.Time) {
	cutoff := now.Add(-r.cfg.CompletedTTL)
	for id, t := range r.tasks {
		if finishedAt, ok := t.finishedTime(); ok && finishedAt.Before(cutoff) {
			delete(r.tasks, id)
		}
	}
}

func (r *Runtime) evictOldestCompletedLocked() {
	var oldestID string
	var oldest time.Time
	for id, t := range r.tasks {
		finishedAt, ok := t.finishedTime()
		if ok && (oldestID == "" || finishedAt.Before(oldest)) {
			oldestID, oldest = id, finishedAt
		}
	}
	if oldestID != "" {
		delete(r.tasks, oldestID)
	}
}

type task struct {
	id     string
	output *boundedBuffer

	mu         sync.Mutex
	state      State
	exitCode   *int
	errText    string
	pid        int
	finished   chan struct{}
	finishedAt time.Time
}

func newTask(id string, outputLimit int) *task {
	return &task{
		id:       id,
		output:   newBoundedBuffer(outputLimit),
		state:    StateRunning,
		finished: make(chan struct{}),
	}
}

func (t *task) start(command string, cfg Config) error {
	cmd := exec.Command("/bin/bash", "-lc", command)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdout = t.output
	cmd.Stderr = t.output
	cmd.WaitDelay = cfg.TerminateGrace

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start command: %w", err)
	}
	t.mu.Lock()
	t.pid = cmd.Process.Pid
	t.mu.Unlock()

	go t.supervise(cmd, cfg)
	return nil
}

func (t *task) supervise(cmd *exec.Cmd, cfg Config) {
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var err error
	select {
	case err = <-done:
	case <-time.After(cfg.ExecutionLimit):
		t.appendError("execution limit exceeded")
		err = terminateProcessGroup(cmd.Process.Pid, cfg.TerminateGrace, done)
	}

	exitCode := -1
	if cmd.ProcessState != nil {
		exitCode = cmd.ProcessState.ExitCode()
	}

	t.mu.Lock()
	if err == nil {
		t.state = StateCompleted
	} else {
		t.state = StateFailed
		if t.errText == "" {
			t.errText = err.Error()
		}
	}
	t.exitCode = &exitCode
	t.finishedAt = time.Now()
	close(t.finished)
	t.mu.Unlock()
}

func terminateProcessGroup(pid int, grace time.Duration, done <-chan error) error {
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	select {
	case err := <-done:
		return err
	case <-time.After(grace):
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		return <-done
	}
}

func (t *task) appendError(message string) {
	t.mu.Lock()
	if t.errText == "" {
		t.errText = message
	}
	t.mu.Unlock()
}

func (t *task) waitForFinish(wait time.Duration) Snapshot {
	t.mu.Lock()
	if t.state != StateRunning {
		s := t.snapshotLocked()
		t.mu.Unlock()
		return s
	}
	finished := t.finished
	t.mu.Unlock()

	select {
	case <-finished:
	case <-time.After(wait):
	}

	t.mu.Lock()
	s := t.snapshotLocked()
	t.mu.Unlock()
	return s
}

func (t *task) snapshotLocked() Snapshot {
	output, truncated := t.output.Snapshot()
	return Snapshot{
		TaskID:          t.id,
		State:           t.state,
		Output:          output,
		OutputTruncated: truncated,
		ExitCode:        cloneInt(t.exitCode),
		Error:           t.errText,
	}
}

func (t *task) stop(reason string, grace time.Duration) {
	t.mu.Lock()
	if t.state != StateRunning || t.pid == 0 {
		t.mu.Unlock()
		return
	}
	if t.errText == "" {
		t.errText = reason
	}
	pid := t.pid
	finished := t.finished
	t.mu.Unlock()

	_ = syscall.Kill(-pid, syscall.SIGTERM)
	select {
	case <-finished:
		return
	case <-time.After(grace):
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	<-finished
}

func (t *task) finishedTime() (time.Time, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.finishedAt, !t.finishedAt.IsZero()
}

func newTaskID() (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func cloneInt(v *int) *int {
	if v == nil {
		return nil
	}
	x := *v
	return &x
}

type boundedBuffer struct {
	mu        sync.Mutex
	max       int
	buf       []byte
	truncated bool
}

func newBoundedBuffer(max int) *boundedBuffer {
	return &boundedBuffer{max: max, buf: make([]byte, 0, max)}
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	written := len(p)
	if len(p) >= b.max {
		b.buf = append(b.buf[:0], p[len(p)-b.max:]...)
		b.truncated = true
		return written, nil
	}

	overflow := len(b.buf) + len(p) - b.max
	if overflow > 0 {
		copy(b.buf, b.buf[overflow:])
		b.buf = b.buf[:len(b.buf)-overflow]
		b.truncated = true
	}
	b.buf = append(b.buf, p...)
	return written, nil
}

func (b *boundedBuffer) Snapshot() (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	data := append([]byte(nil), b.buf...)
	for len(data) > 0 && !utf8.RuneStart(data[0]) {
		data = data[1:]
	}
	return string(bytes.ToValidUTF8(data, []byte("�"))), b.truncated
}
