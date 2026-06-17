package main

import (
	"log/slog"
	"net/http"
	"os"

	"yi-flow/project-dashboard-server/internal/app"
)

func main() {
	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = ":8080"
	}

	handler, err := app.NewServerFromEnvironment()
	if err != nil {
		slog.Error("project-dashboard-server configuration failed", "error", err)
		os.Exit(1)
	}

	slog.Info("starting project-dashboard-server", "addr", addr)
	if err := http.ListenAndServe(addr, handler); err != nil {
		slog.Error("project-dashboard-server stopped", "error", err)
		os.Exit(1)
	}
}
