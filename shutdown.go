package gosis1

import "context"

func (p *WorkerPool) ShutdownContext(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		p.Shutdown()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
