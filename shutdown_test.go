package gosis1

import (
	"context"
	"errors"
	"testing"
	"time"
)

func blockedPool(t *testing.T) (*TaskService, *WorkerPool, string, func()) {
	t.Helper()
	parser := newBlockingParser()
	service := NewTaskService(parser)
	pool := newPool(t, service, 1, 5)

	task, err := service.CreateTask(URLInput{RawURL: "https://example.com/a"})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	parser.blocking.Store(true)
	if err := pool.Submit(task.ID); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	<-parser.started
	return service, pool, task.ID, func() { close(parser.release) }
}

func TestShutdownContextCanceled(t *testing.T) {
	_, pool, _, release := blockedPool(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := pool.ShutdownContext(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}

	release()
	pool.Shutdown()
}

func TestShutdownContextTimeout(t *testing.T) {
	_, pool, _, release := blockedPool(t)

	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if err := pool.ShutdownContext(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}

	release()
	pool.Shutdown()
}

func TestShutdownContextFinishesAcceptedTasks(t *testing.T) {
	service, pool, id, release := blockedPool(t)

	release()
	if err := pool.ShutdownContext(context.Background()); err != nil {
		t.Fatalf("ShutdownContext: %v", err)
	}

	task, err := service.GetTask(id)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if task.Status != StatusCompleted {
		t.Fatalf("status = %s, want COMPLETED", task.Status)
	}
	if err := pool.Submit(id); !errors.Is(err, ErrPoolStopped) {
		t.Fatalf("Submit after shutdown: err = %v, want ErrPoolStopped", err)
	}
}
