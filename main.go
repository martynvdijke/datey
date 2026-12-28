package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/datey/datey/handlers"
	"github.com/datey/datey/internal/auditlog"
	"github.com/datey/datey/internal/config"
	"github.com/datey/datey/internal/db"
	"github.com/datey/datey/internal/demo"
	"github.com/datey/datey/internal/logstore"
	"github.com/datey/datey/internal/notifier"
	"github.com/datey/datey/internal/repository"
	"github.com/datey/datey/internal/scheduler"
	"github.com/datey/datey/internal/settings"
	"github.com/datey/datey/internal/web"
	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/riandyrn/otelchi"
)

const Version = "1.68.0"

func main() {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("failed to load config", "error", err)
		os.Exit(1)
	}

	client, err := db.Init(cfg)
	if err != nil {
		slog.Error("failed to init database", "error", err)
		os.Exit(1)
	}
	defer func() { _ = client.Close() }()

	// Overlay DB-stored settings onto the env-derived config. Non-null columns
	// from the singleton app_config row win over env values; null columns keep
	// the env value. DataDir is never overlaid (the DB is already open at the
	// env path). This happens before the log store, OTel helper, notifiers,
	// scheduler, and server are constructed so that DB-stored LogBufferSize,
	// OTLPEndpoint, Port, SchedulerHour, etc. take effect on this boot.
	settingsStore := settings.New(client)
	if err := settingsStore.EnsureSeeded(context.Background()); err != nil {
		slog.Error("failed to seed app_config", "error", err)
		os.Exit(1)
	}
	if err := settingsStore.Overlay(context.Background(), cfg); err != nil {
		slog.Warn("failed to overlay settings from DB, continuing with env config", "error", err)
	}

	// Run data migration from contact→person for existing deployments
	if err := db.MigrateContactsToPeople(context.Background(), client); err != nil {
		slog.Error("failed to migrate contacts to people", "error", err)
		os.Exit(1)
	}

	// Backfill birthday events from stored vCard data so imported birthdays
	// participate in annual notifications (runs once, gated by migration_log).
	if err := db.MigrateBirthdayEvents(context.Background(), client); err != nil {
		slog.Error("failed to backfill birthday events", "error", err)
		os.Exit(1)
	}
	if err := db.CleanVCardNotes(context.Background(), client); err != nil {
		slog.Error("failed to clean vCard notes", "error", err)
		os.Exit(1)
	}

	// Drop the one-time notification tables now that the feature is removed
	// (runs once, gated by migration_log; pending one-time notifications are lost).
	if err := db.DropOneTimeNotificationTables(context.Background(), client, cfg.DataDir+"/datey.db"); err != nil {
		slog.Error("failed to drop one-time notification tables", "error", err)
		os.Exit(1)
	}

	// Provision the public demo account (hosted demo instance only) and seed
	// demo content when the shared address book is empty. A failure must not
	// stop the server from starting.
	if err := demo.Ensure(context.Background(), client, cfg, repository.NewUserRepository(client)); err != nil {
		slog.Error("failed to provision demo account", "error", err)
	}

	// Initialise the log store with a ring buffer. Done after the settings
	// overlay so a DB-stored LogBufferSize/OTLPEndpoint takes effect this boot.
	store := logstore.NewStore(cfg.LogBufferSize)
	initialLevel, ok := logstore.ParseLogLevel(cfg.LogLevel)
	if !ok {
		initialLevel = slog.LevelWarn
	}
	store.InitLevel(initialLevel)

	textHandler := slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: store.LevelVar()})
	var otelFn func(context.Context, slog.Record)
	var telemetry *logstore.Telemetry

	hasOTel := cfg.OTLPEndpoint != "" || os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != ""
	if hasOTel {
		var err error
		telemetry, err = logstore.InitTelemetry(context.Background(), cfg.OTLPEndpoint, Version)
		if err != nil {
			slog.Warn("failed to initialise OTel telemetry, continuing without OTel", "error", err)
		} else if telemetry != nil {
			otelFn = telemetry.Emit
			slog.Info("OTel telemetry enabled")
		}
	}

	customHandler := logstore.NewHandler(textHandler, store, otelFn)
	slog.SetDefault(slog.New(customHandler))

	reg := notifier.NewRegistry()
	reg.Register(notifier.NewEmailNotifier(cfg))
	reg.Register(notifier.NewGotifyNotifier(cfg))
	reg.Register(notifier.NewTelegramNotifier(cfg))
	reg.Register(notifier.NewNtfyNotifier(cfg))
	reg.Register(notifier.NewPushoverNotifier(cfg))
	reg.Register(notifier.NewWebhookNotifier(cfg))
	reg.Register(notifier.NewDiscordNotifier(cfg))
	reg.Register(notifier.NewSlackNotifier(cfg))
	reg.Register(notifier.NewMatrixNotifier(cfg))
	pushSubs := repository.NewPushSubscriptionRepository(client)
	reg.Register(notifier.NewWebPushNotifier(cfg, pushSubs))
	reg.Register(notifier.NewFCMNotifier(cfg, pushSubs))

	r := chi.NewRouter()

	// Middleware for logging, recovery, and request ID
	// otelchi middleware must come before other middleware to capture the full span.
	if telemetry != nil {
		r.Use(otelchi.Middleware("datey"))
	}
	r.Use(chimw.Logger)
	r.Use(chimw.Recoverer)
	r.Use(chimw.RequestID)

	// Metrics middleware for HTTP request count and duration.
	if telemetry != nil && telemetry.HTTPMetrics != nil {
		r.Use(otelMetricsMiddleware(telemetry.HTTPMetrics))
	}

	handler := web.NewHandler(cfg, client, reg, store)
	handler.SetAuditRecorder(auditlog.NewFromClientWithTrustedProxies(client, cfg.AuditTrustedProxies))
	handler.EnableTelegramSearch() // attach FTS5 index so Telegram /search works
	handlers.Version = Version
	handler.RegisterRoutes(r)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sched := scheduler.New(cfg, client, reg, settingsStore)
	go sched.Start(ctx)

	// Run an initial backup on startup (non-blocking).
	go func() {
		dbPath := cfg.DataDir + "/datey.db"
		slog.Info("running initial database backup", "path", dbPath)
		if err := db.Backup(dbPath, cfg.BackupDir, cfg.BackupRetentionDays); err != nil {
			slog.Warn("initial backup failed", "error", err)
		} else {
			slog.Info("initial database backup completed", "dir", cfg.BackupDir)
		}
	}()

	addr := fmt.Sprintf(":%d", cfg.Port)
	srv := &http.Server{
		Addr:         addr,
		Handler:      r,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		<-sigCh
		slog.Info("shutting down...")
		cancel()
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer shutdownCancel()
		// Drain in-flight HTTP requests first so their spans and logs are
		// emitted before the telemetry providers flush and shut down.
		if err := srv.Shutdown(shutdownCtx); err != nil {
			slog.Error("server shutdown error", "error", err)
		}
		if telemetry != nil {
			if err := telemetry.Shutdown(shutdownCtx); err != nil {
				slog.Error("OTel shutdown error", "error", err)
			}
		}
	}()

	slog.Info("starting server", "addr", addr, "version", Version)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		slog.Error("server error", "error", err)
		os.Exit(1)
	}
}

// otelMetricsMiddleware records HTTP request count and duration metrics.
func otelMetricsMiddleware(m *logstore.HTTPMetrics) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			ww := &statusWriter{ResponseWriter: w, statusCode: http.StatusOK}
			next.ServeHTTP(ww, r)
			// chi only populates the route pattern after the request has been
			// routed, so read it once the handler chain has returned. The
			// pattern keeps metric cardinality bounded; raw URL paths (which
			// contain IDs) must never be used as an attribute.
			route := "unmatched"
			if rctx := chi.RouteContext(r.Context()); rctx != nil {
				if pattern := rctx.RoutePattern(); pattern != "" {
					route = pattern
				}
			}
			m.RecordHTTPRequest(r.Context(), r.Method, route, ww.statusCode, time.Since(start))
		})
	}
}

// statusWriter wraps http.ResponseWriter to capture the status code.
type statusWriter struct {
	http.ResponseWriter
	statusCode int
}

func (w *statusWriter) WriteHeader(code int) {
	w.statusCode = code
	w.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach the underlying ResponseWriter so
// flushing, hijacking, and deadlines keep working through the wrapper.
func (w *statusWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
