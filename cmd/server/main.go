package main

import (
	"flag"
	"log/slog"
	"net/http"
	"os"

	"voice-client-go/internal/web"
)

func main() {
	var (
		addr      string
		staticDir string
	)

	flag.StringVar(&addr, "addr", ":2222", "HTTP listen address")
	flag.StringVar(&staticDir, "static", "", "serve static files from directory instead of embedded assets")
	flag.Parse()

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	handler, err := web.NewHandler(web.Config{
		StaticDir: staticDir,
		Logger:    logger,
	})
	if err != nil {
		logger.Error("failed to initialize web handler", "error", err)
		os.Exit(1)
	}

	server := &http.Server{
		Addr:    addr,
		Handler: handler,
	}

	logger.Info("server starting", "addr", addr, "static_dir", staticDir)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		logger.Error("server stopped", "error", err)
		os.Exit(1)
	}
}
