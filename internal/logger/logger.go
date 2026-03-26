package logger

import (
	"context"
	"log/slog"
	"os"

	"github.com/lmittmann/tint"
)

type multiHandler struct {
	handlers []slog.Handler
}

func (m *multiHandler) Enabled(ctx context.Context, level slog.Level) bool {
	for _, h := range m.handlers {
		if h.Enabled(ctx, level) {
			return true
		}
	}
	return false
}

func (m *multiHandler) Handle(ctx context.Context, r slog.Record) error {
	for _, h := range m.handlers {
		if h.Enabled(ctx, r.Level) {
			if err := h.Handle(ctx, r.Clone()); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *multiHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	handlers := make([]slog.Handler, len(m.handlers))
	for i, h := range m.handlers {
		handlers[i] = h.WithAttrs(attrs)
	}
	return &multiHandler{handlers: handlers}
}

func (m *multiHandler) WithGroup(name string) slog.Handler {
	handlers := make([]slog.Handler, len(m.handlers))
	for i, h := range m.handlers {
		handlers[i] = h.WithGroup(name)
	}
	return &multiHandler{handlers: handlers}
}

func SetupLogger(productionEnv bool) {
	opts := &slog.HandlerOptions{
		AddSource: true,
	}

	var outHandler slog.Handler
	if productionEnv {
		outHandler = slog.NewJSONHandler(os.Stdout, opts)
	} else {
		outHandler = tint.NewHandler(os.Stdout, &tint.Options{
			AddSource: opts.AddSource,
		})
	}

	logFile, err := os.OpenFile("app.log", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		slog.Error("failed to open log file, logging to stdout only", "error", err)
		slog.SetDefault(slog.New(outHandler).With("service", "API"))
		return
	}

	jsonHandler := slog.NewJSONHandler(logFile, opts)

	l := slog.New(&multiHandler{
		handlers: []slog.Handler{outHandler, jsonHandler},
	}).With("service", "MAIN")

	slog.SetDefault(l)
}
