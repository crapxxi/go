package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"kz.kbtu/gosis1"
)

const (
	addr            = ":8080"
	workers         = 3
	queueSize       = 10
	shutdownTimeout = 10 * time.Second
)

func main() {
	service := gosis1.NewTaskService(&gosis1.DefaultURLParser{})
	pool, err := gosis1.NewWorkerPool(service, workers, queueSize)
	if err != nil {
		log.Fatal(err)
	}

	srv := &http.Server{
		Addr:    addr,
		Handler: gosis1.NewServer(service, pool).Handler(),
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.ListenAndServe()
	}()
	log.Printf("listening on %s", addr)

	select {
	case err := <-errCh:
		log.Fatal(err)
	case <-ctx.Done():
	}

	log.Println("shutting down")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Printf("http shutdown: %v", err)
	}
	if err := pool.ShutdownContext(shutdownCtx); err != nil {
		log.Printf("pool shutdown: %v", err)
	}
}
