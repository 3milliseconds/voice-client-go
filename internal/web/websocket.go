package web

import (
	"fmt"
	"log/slog"
	"net/http"
)

func wsHandler(logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		logger.Info("websocket endpoint hit (stub)", "remote", r.RemoteAddr)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusNotImplemented)
		_, _ = fmt.Fprint(w, `{"type":"error","message":"websocket signaling not implemented yet"}`)
	})
}
