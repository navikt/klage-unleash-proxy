package logging

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/navikt/klage-unleash-proxy/env"
	"go.opentelemetry.io/otel/trace"
)

// Initialize sets up the default JSON logger
func Initialize() *slog.Logger {
	handler := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelDebug,
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if a.Key == slog.MessageKey {
				a.Key = "message"
			}
			return a
		},
	})

	logger := slog.New(handler).With(
		slog.String("app_version", env.AppVersion),
	)

	slog.SetDefault(logger)

	return logger
}

var newlineEscaper = strings.NewReplacer("\r", `\r`, "\n", `\n`)

// Sanitize escapes CR and LF characters in user-controlled values before they are logged.
func Sanitize(s string) string {
	return newlineEscaper.Replace(s)
}

// FromContext returns a logger with trace_id and span_id attributes if available in the context.
// Use this when logging from handlers to correlate logs with traces.
func FromContext(ctx context.Context) *slog.Logger {
	spanCtx := trace.SpanContextFromContext(ctx)

	if !spanCtx.HasTraceID() && !spanCtx.HasSpanID() {
		return slog.Default()
	}

	var attrs []any
	if spanCtx.HasTraceID() {
		attrs = append(attrs, slog.String("trace_id", spanCtx.TraceID().String()))
	}
	if spanCtx.HasSpanID() {
		attrs = append(attrs, slog.String("span_id", spanCtx.SpanID().String()))
	}

	return slog.Default().With(attrs...)
}

// responseWriter wraps http.ResponseWriter to capture the status code.
type responseWriter struct {
	http.ResponseWriter
	statusCode int
}

func (rw *responseWriter) WriteHeader(code int) {
	rw.statusCode = code
	rw.ResponseWriter.WriteHeader(code)
}

// Unwrap returns the underlying ResponseWriter so http.ResponseController
// can discover optional interfaces like http.Flusher.
func (rw *responseWriter) Unwrap() http.ResponseWriter {
	return rw.ResponseWriter
}

// shouldSkipLogging returns true for health check endpoints that should not be logged
func shouldSkipLogging(path string) bool {
	return path == "/isAlive" || path == "/isReady" || path == "/metrics"
}

// Middleware returns an HTTP middleware that logs each request with timing information
func Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Skip logging for health check endpoints
		if shouldSkipLogging(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}

		start := time.Now()

		wrapped := &responseWriter{
			ResponseWriter: w,
			statusCode:     http.StatusOK,
		}

		next.ServeHTTP(wrapped, r)

		duration := time.Since(start)

		path := Sanitize(r.URL.Path)

		// Get trace ID from context if available
		spanCtx := trace.SpanContextFromContext(r.Context())
		logAttrs := []any{
			slog.String("method", r.Method),
			slog.String("path", path),
			slog.Int("status", wrapped.statusCode),
			slog.Int64("duration", duration.Milliseconds()),
			slog.String("remote_addr", r.RemoteAddr),
			slog.String("user_agent", Sanitize(r.UserAgent())),
		}

		if spanCtx.HasTraceID() {
			logAttrs = append(logAttrs, slog.String("trace_id", spanCtx.TraceID().String()))
		}
		if spanCtx.HasSpanID() {
			logAttrs = append(logAttrs, slog.String("span_id", spanCtx.SpanID().String()))
		}

		slog.Info(fmt.Sprintf("%s %s - %d %s (%dms)", r.Method, path, wrapped.statusCode, http.StatusText(wrapped.statusCode), duration.Milliseconds()), logAttrs...)
	})
}
