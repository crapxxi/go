package gosis1

import (
	"fmt"
	"sync"
)

type WorkerPool struct {
	service *TaskService
	queue   chan string
	wg      sync.WaitGroup
	mu      sync.RWMutex
	stopped bool
}

func NewWorkerPool(service *TaskService, workers, queueSize int) (*WorkerPool, error) {
	if workers < 1 || queueSize < 1 {
		return nil, fmt.Errorf("%w: workers and queue size must be positive", ErrInvaidInput)
	}

	p := &WorkerPool{
		service: service,
		queue:   make(chan string, queueSize),
	}

	p.wg.Add(workers)
	for range workers {
		go p.worker()
	}
	return p, nil
}

func (p *WorkerPool) worker() {
	defer p.wg.Done()
	for id := range p.queue {
		p.service.process(id, StatusQueued)
	}
}

func (p *WorkerPool) Submit(id string) error {
	p.mu.RLock()
	defer p.mu.RUnlock()

	if p.stopped {
		return ErrPoolStopped
	}

	if _, err := p.service.transition(id, StatusPending, StatusQueued); err != nil {
		return err
	}

	select {
	case p.queue <- id:
		return nil
	default:
		p.service.transition(id, StatusQueued, StatusPending)
		return ErrQueueFull
	}
}

func (p *WorkerPool) Shutdown() {
	p.mu.Lock()
	if !p.stopped {
		p.stopped = true
		close(p.queue)
	}
	p.mu.Unlock()

	p.wg.Wait()
}
