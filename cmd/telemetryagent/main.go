package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/routellm/routellm/internal/sysinfo"
)

// Standalone authenticated read-only telemetry agent for Linux hosts (Unraid, Ubuntu, etc.).
// Exposes GET /telemetry returning nvidia-smi GPU metrics + host /proc CPU/RAM/load/uptime.
func main() {
	listen := flag.String("listen", envOr("AGENT_LISTEN", "0.0.0.0:18035"), "HTTP listen address")
	token := flag.String("token", os.Getenv("TELEMETRY_TOKEN"), "Optional Bearer token for auth")
	flag.Parse()

	collector := sysinfo.NewCollector()
	// Prime CPU delta so the first HTTP scrape reports real CPU % instead of 0.
	_ = collector.Collect(context.Background())

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
	})
	mux.HandleFunc("GET /telemetry", func(w http.ResponseWriter, r *http.Request) {
		if *token != "" {
			got := r.Header.Get("Authorization")
			want := "Bearer " + *token
			if subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
				http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
				return
			}
		}
		snap := collector.Collect(r.Context())
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(snap)
	})

	srv := &http.Server{
		Addr:              *listen,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("routeLLM telemetryagent listening on %s (auth=%v)", *listen, *token != "")
	if err := srv.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
