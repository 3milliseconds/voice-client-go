package web

import (
	"errors"
	"io/fs"
	"log/slog"
	"net/http"

	"voice-client-go/internal/session"
)

type Config struct {
	StaticDir string
	Logger    *slog.Logger
}

func NewHandler(cfg Config) (http.Handler, error) {
	if cfg.Logger == nil {
		return nil, errors.New("logger is required")
	}
	sessions := session.NewManager()

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})

	mux.Handle("/ws", wsHandler(cfg.Logger, sessions))

	if cfg.StaticDir != "" {
		cfg.Logger.Info("serving static assets from filesystem", "path", cfg.StaticDir)
		mux.Handle("/", http.FileServer(http.Dir(cfg.StaticDir)))
		return loggingMiddleware(cfg.Logger, mux), nil
	}

	subFS, err := fs.Sub(StaticFiles, "static")
	if err != nil {
		return nil, err
	}
	cfg.Logger.Info("serving static assets from embedded filesystem")
	mux.Handle("/", http.FileServer(http.FS(subFS)))

	return loggingMiddleware(cfg.Logger, mux), nil
}

func loggingMiddleware(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		logger.Debug("http request", "method", r.Method, "path", r.URL.Path, "remote", r.RemoteAddr)
		next.ServeHTTP(w, r)
	})
}
