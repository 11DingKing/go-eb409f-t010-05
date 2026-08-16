package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ejina/esd/internal/app"
	"github.com/ejina/esd/internal/config"
	"github.com/ejina/esd/internal/httpapi"
	"github.com/ejina/esd/internal/notify"
	"github.com/ejina/esd/internal/store"
)

func main() {
	cfg := config.FromEnv()

	st := store.New()

	// The default transport always succeeds. In a production deployment this
	// would be replaced by an SMS / push gateway client.
	transport := &notify.FuncTransport{
		SendFn: func(ctx context.Context, msg notify.Message) error {
			return nil
		},
	}

	notifier := notify.New(transport,
		notify.WithMaxRetries(cfg.NotificationMaxRetries),
		notify.WithRetryDelay(cfg.NotificationRetryDelay),
	)

	svc := app.NewService(st, notifier, app.Config{
		AnomalyConfirmTimeout: cfg.AnomalyConfirmTimeout,
		ShiftDuration:         cfg.ShiftDuration,
		EscalationTarget:      cfg.EscalationTarget,
	})

	// Background escalation worker.
	worker := app.NewEscalationWorker(svc, cfg.EscalationInterval)
	workerCtx, workerCancel := context.WithCancel(context.Background())
	go worker.Run(workerCtx)

	// Background notification recovery loop: periodically re-attempts any
	// pending or degraded messages.
	recoveryCtx, recoveryCancel := context.WithCancel(context.Background())
	go runRecovery(recoveryCtx, notifier, cfg.EscalationInterval)

	handler := httpapi.New(svc, notifier)
	server := &http.Server{
		Addr:         cfg.Addr,
		Handler:      handler.Router(),
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 60 * time.Second,
		IdleTimeout:  120 * time.Second,
	}

	// Graceful shutdown.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		log.Println("shutting down...")
		workerCancel()
		recoveryCancel()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()

	log.Printf("esd server listening on %s", cfg.Addr)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("server error: %v", err)
	}
	fmt.Println("server stopped")
}

func runRecovery(ctx context.Context, n *notify.Notifier, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			n.RecoverPending(ctx)
		}
	}
}
