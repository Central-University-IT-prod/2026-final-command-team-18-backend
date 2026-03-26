package logger

import (
	"island/internal/metrics"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

func HTTPMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		startedAt := time.Now()
		path := c.Request.URL.Path
		rawQuery := c.Request.URL.RawQuery

		c.Next()

		route := c.FullPath()
		if route == "" {
			route = path
		}

		if rawQuery != "" {
			path += "?" + rawQuery
		}

		attrs := []any{
			"status", c.Writer.Status(),
			"method", c.Request.Method,
			"route", route,
			"path", path,
			"latency_ms", time.Since(startedAt).Milliseconds(),
			"client_ip", c.ClientIP(),
			"user_agent", c.Request.UserAgent(),
			"response_bytes", c.Writer.Size(),
		}

		if errText := c.Errors.String(); errText != "" {
			attrs = append(attrs, "errors", errText)
		}

		metrics.ObserveHTTPRequest(c.Request.Method, route, c.Writer.Status(), time.Since(startedAt))

		slog.Log(c.Request.Context(), statusLevel(c.Writer.Status()), "http request completed", attrs...)
	}
}

func statusLevel(status int) slog.Level {
	switch {
	case status >= http.StatusInternalServerError:
		return slog.LevelError
	case status >= http.StatusBadRequest:
		return slog.LevelWarn
	default:
		return slog.LevelInfo
	}
}
