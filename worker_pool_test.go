package gosis1

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const testTimeout = 2 * time.Second

type blockingParser struct {
	DefaultURLParser
	blocking atomic.Bool
	started  chan string
	release  chan struct{}
}

func newBlockingParser() *blockingParser {
	return &blockingParser{
		started: make(chan string, 100),
		release: make(chan struct{}),
	}
}

func (p *blockingParser) Parse(input URLInput) (*ParsedPathResult, error) {
	if p.blocking.Load() {
		p.started <- input.RawURL
		<-p.release
	}
	return p.DefaultURLParser.Parse(input)
}

func newPool(t *testing.T, s *TaskService, workers, queueSize int) *WorkerPool {
	t.Helper()
	p, err := NewWorkerPool(s, workers, queueSize)
	if err != nil {
		t.Fatalf("NewWorkerPool: %v", err)
	}
	return p
}

func createTasks(t *testing.T, s *TaskService, n int) []string {
	t.Helper()
	ids := make([]string, n)
	for i := range n {
		task, err := s.CreateTask(URLInput{fmt.Sprintf("https://host%d.com/a/b", i)})
		if err != nil {
			t.Fatalf("CreateTask: %v", err)
		}
		ids[i] = task.ID
	}
	return ids
}

func waitStarted(t *testing.T, p *blockingParser, n int) {
	t.Helper()
	for i := range n {
		select {
		case <-p.started:
		case <-time.After(testTimeout):
			t.Fatalf("only %d of %d tasks started processing", i, n)
		}
	}
}

func shutdown(t *testing.T, p *WorkerPool) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		p.Shutdown()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(testTimeout):
		t.Fatal("workers did not stop after Shutdown")
	}
}

func assertStatus(t *testing.T, s *TaskService, id string, want TaskStatus) *Task {
	t.Helper()
	task, err := s.GetTask(id)
	if err != nil {
		t.Fatalf("GetTask(%s): %v", id, err)
	}
	if task.Status != want {
		t.Errorf("task %s: status %s, want %s", id, task.Status, want)
	}
	return task
}

func TestNewWorkerPoolInvalidConfig(t *testing.T) {
	s := NewTaskService(&DefaultURLParser{})
	if _, err := NewWorkerPool(s, 0, 1); !errors.Is(err, ErrInvaidInput) {
		t.Errorf("workers=0: got %v, want ErrInvaidInput", err)
	}
	if _, err := NewWorkerPool(s, 1, 0); !errors.Is(err, ErrInvaidInput) {
		t.Errorf("queueSize=0: got %v, want ErrInvaidInput", err)
	}
}

func TestWorkerPoolProcessesTasks(t *testing.T) {
	s := NewTaskService(&DefaultURLParser{})
	p := newPool(t, s, 3, 10)
	ids := createTasks(t, s, 10)

	for _, id := range ids {
		if err := p.Submit(id); err != nil {
			t.Fatalf("Submit(%s): %v", id, err)
		}
	}
	shutdown(t, p)

	for i, id := range ids {
		task := assertStatus(t, s, id, StatusCompleted)
		if task.Result == nil || task.Result.Host != fmt.Sprintf("host%d.com", i) || task.Result.SegmentCount != 2 {
			t.Errorf("task %s: wrong result %+v", id, task.Result)
		}
	}
}

func TestWorkerPoolProcessesConcurrently(t *testing.T) {
	parser := newBlockingParser()
	s := NewTaskService(parser)
	p := newPool(t, s, 2, 2)
	ids := createTasks(t, s, 4)
	parser.blocking.Store(true)

	submit := func(ids []string) {
		for _, id := range ids {
			if err := p.Submit(id); err != nil {
				t.Fatalf("Submit(%s): %v", id, err)
			}
		}
	}

	submit(ids[:2])
	waitStarted(t, parser, 2)

	submit(ids[2:])

	processing, queued := 0, 0
	for _, id := range ids {
		task, _ := s.GetTask(id)
		switch task.Status {
		case StatusProcessing:
			processing++
		case StatusQueued:
			queued++
		}
	}
	if processing != 2 || queued != 2 {
		t.Errorf("got %d processing and %d queued, want 2 and 2", processing, queued)
	}

	close(parser.release)
	shutdown(t, p)
	for _, id := range ids {
		assertStatus(t, s, id, StatusCompleted)
	}
}

func TestSubmitQueueFull(t *testing.T) {
	parser := newBlockingParser()
	s := NewTaskService(parser)
	p := newPool(t, s, 1, 1)
	ids := createTasks(t, s, 3)
	parser.blocking.Store(true)

	if err := p.Submit(ids[0]); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	waitStarted(t, parser, 1)

	if err := p.Submit(ids[1]); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if err := p.Submit(ids[2]); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("got %v, want ErrQueueFull", err)
	}
	assertStatus(t, s, ids[2], StatusPending)

	close(parser.release)
	shutdown(t, p)
	assertStatus(t, s, ids[0], StatusCompleted)
	assertStatus(t, s, ids[1], StatusCompleted)
	assertStatus(t, s, ids[2], StatusPending)
}

func TestSubmitInvalidTask(t *testing.T) {
	parser := newBlockingParser()
	s := NewTaskService(parser)
	p := newPool(t, s, 1, 1)
	ids := createTasks(t, s, 3)

	if _, err := s.ProcessTask(ids[2]); err != nil {
		t.Fatalf("ProcessTask: %v", err)
	}
	parser.blocking.Store(true)

	if err := p.Submit(ids[0]); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	waitStarted(t, parser, 1)
	if err := p.Submit(ids[1]); err != nil {
		t.Fatalf("Submit: %v", err)
	}

	tests := []struct {
		name string
		err  error
		want error
	}{
		{"processing task", p.Submit(ids[0]), ErrInvalidTransition},
		{"queued task", p.Submit(ids[1]), ErrInvalidTransition},
		{"completed task", p.Submit(ids[2]), ErrTaskAlreadyHandled},
		{"unknown task", p.Submit("task-404"), ErrTaskNotFound},
		{"sync processing of queued task", errOf(s.ProcessTask(ids[1])), ErrInvalidTransition},
	}
	for _, tt := range tests {
		if !errors.Is(tt.err, tt.want) {
			t.Errorf("%s: got %v, want %v", tt.name, tt.err, tt.want)
		}
	}

	close(parser.release)
	shutdown(t, p)
	assertStatus(t, s, ids[0], StatusCompleted)
	assertStatus(t, s, ids[1], StatusCompleted)
}

func errOf(_ *Task, err error) error { return err }

func TestShutdown(t *testing.T) {
	s := NewTaskService(&DefaultURLParser{})
	p := newPool(t, s, 2, 5)
	ids := createTasks(t, s, 6)

	for _, id := range ids[:5] {
		if err := p.Submit(id); err != nil {
			t.Fatalf("Submit(%s): %v", id, err)
		}
	}
	shutdown(t, p)

	for _, id := range ids[:5] {
		assertStatus(t, s, id, StatusCompleted)
	}

	if err := p.Submit(ids[5]); !errors.Is(err, ErrPoolStopped) {
		t.Errorf("Submit after Shutdown: got %v, want ErrPoolStopped", err)
	}
	assertStatus(t, s, ids[5], StatusPending)

	shutdown(t, p)
}

func TestConcurrentCreateSubmitGet(t *testing.T) {
	s := NewTaskService(&DefaultURLParser{})
	p := newPool(t, s, 4, 100)

	const n = 50
	ids := make([]string, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			task, err := s.CreateTask(URLInput{fmt.Sprintf("https://host%d.com/x", i)})
			if err != nil {
				t.Errorf("CreateTask: %v", err)
				return
			}
			ids[i] = task.ID
			if err := p.Submit(task.ID); err != nil {
				t.Errorf("Submit: %v", err)
			}
			for range 10 {
				if _, err := s.GetTask(task.ID); err != nil {
					t.Errorf("GetTask: %v", err)
				}
			}
		}()
	}
	wg.Wait()
	shutdown(t, p)

	seen := make(map[string]bool)
	for i, id := range ids {
		if seen[id] {
			t.Errorf("duplicate task ID %s", id)
		}
		seen[id] = true
		task := assertStatus(t, s, id, StatusCompleted)
		if task.Result == nil || task.Result.Host != fmt.Sprintf("host%d.com", i) {
			t.Errorf("task %s: wrong result %+v", id, task.Result)
		}
	}
}

func TestSubmitDuringShutdown(t *testing.T) {
	s := NewTaskService(&DefaultURLParser{})
	p := newPool(t, s, 2, 5)
	ids := createTasks(t, s, 50)

	errs := make([]error, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = p.Submit(id)
		}()
	}
	shutdown(t, p)
	wg.Wait()

	for i, id := range ids {
		switch {
		case errs[i] == nil:
			assertStatus(t, s, id, StatusCompleted)
		case errors.Is(errs[i], ErrQueueFull), errors.Is(errs[i], ErrPoolStopped):
			assertStatus(t, s, id, StatusPending)
		default:
			t.Errorf("task %s: unexpected error %v", id, errs[i])
		}
	}
}
