package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	managementalerts "github.com/hatinati2/IranStock-Watcher-go/internal/alerts"
	"github.com/hatinati2/IranStock-Watcher-go/internal/collector"
	"github.com/hatinati2/IranStock-Watcher-go/internal/httpapi"
	"github.com/hatinati2/IranStock-Watcher-go/internal/marketdata"
	"github.com/hatinati2/IranStock-Watcher-go/internal/storage"
	"github.com/hatinati2/IranStock-Watcher-go/internal/telegram"
	"github.com/hatinati2/IranStock-Watcher-go/internal/userbot"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))

	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = "0.0.0.0:8080"
	}

	panelPath := os.Getenv("PANEL_PATH")

	dataDir := os.Getenv("DATA_DIR")
	if dataDir == "" {
		dataDir = "/var/lib/iranstock-watcher-go/data"
	}
	dbPath := os.Getenv("DB_PATH")
	if dbPath == "" {
		dbPath = filepath.Join(dataDir, "iranstock.db")
	}

	dbCtx, dbCancel := context.WithTimeout(context.Background(), 10*time.Second)
	database, err := storage.Open(dbCtx, dbPath)
	dbCancel()
	if err != nil {
		logger.Error("database initialization failed", "path", dbPath, "error", err)
		os.Exit(1)
	}
	defer func() {
		if err := database.Close(); err != nil {
			logger.Error("database close failed", "error", err)
		}
	}()

	authConfig := httpapi.AuthConfig{
		AdminUser:         os.Getenv("ADMIN_USER"),
		AdminPasswordHash: os.Getenv("ADMIN_PASSWORD_HASH"),
		SessionSecret:     os.Getenv("SESSION_SECRET"),
	}
	codalClient := marketdata.NewCodalClient(nil, "")
	api, err := httpapi.New(panelPath, database, authConfig)
	if err != nil {
		logger.Error("invalid panel authentication configuration", "error", err)
		os.Exit(1)
	}
	api.SetCodalClient(codalClient)
	userBotDBPath := os.Getenv("USER_BOT_DB_PATH")
	if userBotDBPath == "" {
		userBotDBPath = filepath.Join(dataDir, "user-bot.sqlite3")
	}
	userBotManager := userbot.NewManager(
		database,
		filepath.Join(dataDir, "user-bot.env"),
		userBotDBPath,
		marketdata.NewTSETMCClient(nil, ""),
	)
	api.SetUserBotManager(userBotManager)
	defer userBotManager.Close()

	server := &http.Server{
		Addr:              addr,
		Handler:           api.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       120 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := userBotManager.StartIfEnabled(ctx); err != nil {
		logger.Error("persisted user-bot auto-start failed", "error", err)
	}

	collectionWorker := collector.New(database, nil, logger)
	collectionWorker.SetCodalClient(codalClient)
	monitor := collector.NewMonitor(ctx, collectionWorker)
	api.SetMonitorControl(monitor)
	var monitorEnabled bool
	if _, err := database.GetState(ctx, "monitor_enabled", &monitorEnabled); err != nil {
		logger.Error("could not read persisted monitor state", "error", err)
		os.Exit(1)
	}
	if monitorEnabled && !monitor.Start() {
		logger.Warn("persisted monitor state is enabled but the monitor could not start")
	}

	deliveryWorker := telegram.NewWorker(database, nil, logger)
	alertWorker := managementalerts.New(database, nil, logger)
	alertWorker.SetUserBotMonitor(managementalerts.UserBotMonitor{
		Status: func(ctx context.Context) (managementalerts.UserBotStatus, error) {
			status := userBotManager.Status(ctx)
			return managementalerts.UserBotStatus{
				Active: status.Active, Enabled: status.Enabled, Expected: status.Expected, LastError: status.LastError,
			}, nil
		},
		LogsAfter: func(ctx context.Context, afterID int64, limit int) (managementalerts.UserBotLogBatch, error) {
			available, latestID, entries, err := userBotManager.AlertLogsAfter(ctx, afterID, limit)
			if err != nil {
				return managementalerts.UserBotLogBatch{}, err
			}
			batch := managementalerts.UserBotLogBatch{Available: available, LatestID: latestID}
			for _, entry := range entries {
				batch.Logs = append(batch.Logs, managementalerts.UserBotLog{
					ID: entry.ID, Timestamp: entry.Timestamp, Level: entry.Level,
					Component: entry.Component, Event: entry.Event, Result: entry.Result,
					UserRefMasked: entry.UserRefMasked, Details: entry.Details,
				})
			}
			return batch, nil
		},
	})
	api.SetBackupTelegramAlertReporter(alertWorker)

	var workers sync.WaitGroup
	workers.Add(3)
	go func() {
		defer workers.Done()
		api.RunBackupTelegram(ctx)
	}()
	go func() {
		defer workers.Done()
		deliveryWorker.Run(ctx)
	}()
	go func() {
		defer workers.Done()
		alertWorker.Run(ctx)
	}()

	serverErrors := make(chan error, 1)
	go func() {
		logger.Info("HTTP server starting",
			"addr", addr,
			"panel_path", panelPath,
			"database", dbPath,
			"transport", "HTTP",
		)
		serverErrors <- server.ListenAndServe()
	}()

	select {
	case err := <-serverErrors:
		if !errors.Is(err, http.ErrServerClosed) {
			logger.Error("HTTP server stopped unexpectedly", "error", err)
			stop()
			monitor.Stop()
			workers.Wait()
			os.Exit(1)
		}
		stop()
		monitor.Stop()
		workers.Wait()
	case <-ctx.Done():
		logger.Info("shutdown signal received")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		if err := server.Shutdown(shutdownCtx); err != nil {
			logger.Error("graceful shutdown failed", "error", err)
			if closeErr := server.Close(); closeErr != nil {
				logger.Error("forced server close failed", "error", closeErr)
			}
			monitor.Stop()
			os.Exit(1)
		}
		monitor.Stop()
		workers.Wait()
		logger.Info("HTTP server stopped")
	}
}
