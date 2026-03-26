// @title Prod
// @version 1.0
// @description Brandradar API
// @host example.com
// @BasePath /api/v1
// @schemes https http
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Cookie
package main

import (
	"context"
	"fmt"
	"island/internal/config"
	"island/internal/db"
	"island/internal/logger"
	"island/internal/server"
	"island/internal/sourcecron"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"gorm.io/gorm"
)

func retryConnectDB(cfg config.Config, maxRetries int, delay time.Duration) (*gorm.DB, error) {
	database, err := db.Connect(cfg)
	if err == nil {
		return database, nil
	}

	slog.Warn("initial database connection failed, retrying...", "error", err)

	for i := 1; i <= maxRetries; i++ {
		time.Sleep(delay)
		database, err = db.Connect(cfg)
		if err == nil {
			return database, nil
		}
		slog.Warn("database connection retry failed", "attempt", i, "error", err)
	}

	return nil, fmt.Errorf("failed to connect to database after %d attempts: %w", maxRetries, err)
}

func startTempHealthServer(addr string) *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte("false"))
	})

	srv := &http.Server{
		Addr:    addr,
		Handler: mux,
	}

	go func() {
		slog.Info("starting temporary health server", "address", addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("temporary health server error", "error", err)
		}
	}()

	return srv
}

func stopTempHealthServer(srv *http.Server, ctx context.Context) {
	if srv == nil {
		return
	}

	slog.Info("stopping temporary health server")
	if err := srv.Shutdown(ctx); err != nil {
		slog.Error("temporary health server shutdown error", "error", err)
	}
}

func main() {
	config := config.LoadConfig()
	logger.SetupLogger(config.ProductionEnv)

	tempHealthSrv := startTempHealthServer(config.Addr)

	db, err := retryConnectDB(config, 18, 10*time.Second)
	if err != nil {
		slog.Error("database connection error", "error", err)
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		stopTempHealthServer(tempHealthSrv, shutdownCtx)
		return
	}

	startupShutdownCtx, startupShutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	stopTempHealthServer(tempHealthSrv, startupShutdownCtx)
	startupShutdownCancel()

	srv := server.NewServer(config, db)
	jobCtx, stopJobs := context.WithCancel(context.Background())
	scheduler := sourcecron.New(db, config.SourceCatalog, config)
	scheduler.Start(jobCtx)

	go func() {
		slog.Info("listening", "address", config.Addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("listen error", "error", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	slog.Warn("shutting down...")
	stopJobs()
	if err := srv.Shutdown(ctx); err != nil {
		slog.Error("shutdown error", "error", err)
	}
	scheduler.Wait()
}
