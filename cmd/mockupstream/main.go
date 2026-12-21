package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Mock upstream OpenAI-compatible server emulating Strata or Basalt for local dev & automated tests.
func main() {
	name := flag.String("name", envOr("MOCK_NAME", "strata"), "Backend name (strata|basalt)")
	model := flag.String("model", envOr("MOCK_MODEL", "qwen3.8-flash-next"), "Upstream model ID")
	listen := flag.String("listen", envOr("MOCK_LISTEN", "0.0.0.0:18020"), "Listen address")
	apiKey := flag.String("api-key", os.Getenv("MOCK_API_KEY"), "Optional required Bearer API key")
	delayMS := flag.Int("delay-ms", 120, "Simulated prefill/latency ms")
	flag.Parse()

	var loaded atomic.Bool
	loaded.Store(true)
	var mu sync.Mutex
	var lastReq map[string]any
	var reqCount atomic.Int64

	mux := http.NewServeMux()
	checkAuth := func(w http.ResponseWriter, r *http.Request) bool {
		if *apiKey == "" {
			return true
		}
		if r.Header.Get("Authorization") != "Bearer "+*apiKey {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": "invalid mock api key"}})
			return false
		}
		return true
	}

	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"object": "list",
			"data":   []map[string]any{{"id": *model, "object": "model", "owned_by": *name}},
		})
	})

	mux.HandleFunc("POST /v1/unload", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		loaded.Store(false)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "loaded": false})
	})

	mux.HandleFunc("GET /debug/last-request", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		cp := lastReq
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"backend": *name, "count": reqCount.Load(), "loaded": loaded.Load(), "last_request": cp})
	})

	mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		lastReq = body
		mu.Unlock()
		reqCount.Add(1)
		loaded.Store(true)

		stream, _ := body["stream"].(bool)
		if d := time.Duration(*delayMS) * time.Millisecond; d > 0 {
			select {
			case <-time.After(d):
			case <-r.Context().Done():
				return
			}
		}

		// Echo summary including received reasoning settings for easy verification
		summary := fmt.Sprintf("Mock %s (%s) ok [reasoning=%v budget=%v max_tokens=%v]",
			*name, *model, body["reasoning_effort"], body["reasoning_budget_tokens"], body["max_tokens"])

		if stream {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			flusher, _ := w.(http.Flusher)

			// Emit reasoning delta if not disabled
			if eff, _ := body["reasoning_effort"].(string); eff != "none" && eff != "" {
				chunk := map[string]any{
					"id": "chatcmpl-mock", "object": "chat.completion.chunk", "model": *model,
					"choices": []map[string]any{{"index": 0, "delta": map[string]any{"reasoning_content": "Thinking on " + *name + "... "}}},
				}
				b, _ := json.Marshal(chunk)
				fmt.Fprintf(w, "data: %s\n\n", b)
				if flusher != nil {
					flusher.Flush()
				}
				time.Sleep(25 * time.Millisecond)
			}

			words := strings.Split(summary, " ")
			for _, wd := range words {
				chunk := map[string]any{
					"id": "chatcmpl-mock", "object": "chat.completion.chunk", "model": *model,
					"choices": []map[string]any{{"index": 0, "delta": map[string]any{"content": wd + " "}}},
				}
				b, _ := json.Marshal(chunk)
				fmt.Fprintf(w, "data: %s\n\n", b)
				if flusher != nil {
					flusher.Flush()
				}
			}

			final := map[string]any{
				"id": "chatcmpl-mock", "object": "chat.completion.chunk", "model": *model,
				"choices": []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
				"usage": map[string]any{
					"prompt_tokens": 128, "completion_tokens": 24, "total_tokens": 152,
					"prompt_tokens_details": map[string]any{"cached_tokens": 32},
				},
				"timings": map[string]any{
					"prompt_per_second": 4200.5, "predicted_per_second": 295.4,
				},
			}
			if *name == "basalt" {
				final["basalt_metrics"] = map[string]any{
					"draft_acceptance": 0.81, "expert_vram_pct": 97.6, "expert_pcie_pct": 0.4,
				}
			}
			b, _ := json.Marshal(final)
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", b)
			if flusher != nil {
				flusher.Flush()
			}
			return
		}

		resp := map[string]any{
			"id": "chatcmpl-mock", "object": "chat.completion", "model": *model,
			"choices": []map[string]any{{
				"index":         0,
				"message":       map[string]any{"role": "assistant", "content": summary},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{
				"prompt_tokens": 128, "completion_tokens": 24, "total_tokens": 152,
				"prompt_tokens_details": map[string]any{"cached_tokens": 32},
			},
			"timings": map[string]any{
				"prompt_per_second": 4200.5, "predicted_per_second": 295.4,
			},
		}
		if *name == "basalt" {
			resp["basalt_metrics"] = map[string]any{
				"draft_acceptance": 0.81, "expert_vram_pct": 97.6, "expert_pcie_pct": 0.4,
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})

	log.Printf("mockupstream (%s, model=%s) listening on %s", *name, *model, *listen)
	if err := http.ListenAndServe(*listen, mux); err != nil {
		log.Fatal(err)
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
