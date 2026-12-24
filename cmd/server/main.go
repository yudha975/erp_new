package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"axerp/internal/platform/config"
	"axerp/internal/platform/db"
	"axerp/internal/web"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))

	cfg, err := config.Load()
	if err != nil {
		slog.Error("config", "err", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	database, err := db.New(ctx, cfg.DatabaseURL)
	if err != nil {
		slog.Error("database (runtime role)", "err", err)
		os.Exit(1)
	}
	defer database.Close()

	app, err := web.NewApp(cfg, database)
	if err != nil {
		slog.Error("app", "err", err)
		os.Exit(1)
	}
	defer app.Close()

	server := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           app.Router,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	// WhatsApp outbox worker: deliveries happen outside the request path so a
	// slow gateway can never fail a ticket submission.
	go runNotificationWorker(ctx, app)

	go func() {
		slog.Info("ax-erp listening", "addr", server.Addr, "env", cfg.Env)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("server", "err", err)
			stop()
		}
	}()

	<-ctx.Done()
	slog.Info("shutting down")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		slog.Error("shutdown", "err", err)
	}
}

func runNotificationWorker(ctx context.Context, app *web.App) {
	// Bill reminders run on their own slow loop: they are day-granular, and
	// bill_reminders makes a repeated run harmless.
	go func() {
		reminderTick := time.NewTicker(30 * time.Minute)
		defer reminderTick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-reminderTick.C:
				count, err := app.Finance.RemindBills(ctx)
				if err != nil {
					slog.Error("bill reminder worker", "err", err)
					continue
				}
				if count > 0 {
					slog.Info("bill reminder worker", "queued", count)
				}
			}
		}
	}()

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sent, failed, err := app.Notify.ProcessAll(ctx)
			if err != nil {
				slog.Error("notify worker", "err", err)
				continue
			}
			if sent > 0 || failed > 0 {
				slog.Info("notify worker", "sent", sent, "failed", failed)
			}
		}
	}
}
