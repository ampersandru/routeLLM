package server

import (
	"context"
	"crypto/tls"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/routellm/routellm/internal/auth"
	"github.com/routellm/routellm/internal/config"
	"github.com/routellm/routellm/internal/store"
)

type EndpointHealth struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Up         bool   `json:"up"`
	StatusCode int    `json:"status_code,omitempty"`
	LatencyMS  int64  `json:"latency_ms"`
	Error      string `json:"error,omitempty"`
	CheckedAt  string `json:"checked_at"`
}

type healthTracker struct {
	mu     sync.RWMutex
	states map[string]EndpointHealth
}

func newHealthTracker() *healthTracker {
	return &healthTracker{states: map[string]EndpointHealth{}}
}

func (ht *healthTracker) list() []EndpointHealth {
	ht.mu.RLock()
	defer ht.mu.RUnlock()
	out := make([]EndpointHealth, 0, len(ht.states))
	for _, v := range ht.states {
		out = append(out, v)
	}
	return out
}

func (s *Server) startEndpointHealthLoop(ctx context.Context) {
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}
		lastRun := map[string]time.Time{}
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			snap := s.snap.Load()
			nc := snap.Notifications
			now := time.Now()
			for _, ep := range snap.Endpoints {
				if !ep.Enabled || !ep.HealthCheckEnabled {
					continue
				}
				minInt := ep.HealthCheckMin
				if minInt <= 0 {
					minInt = 5
				}
				if prev, ok := lastRun[ep.ID]; ok && now.Sub(prev) < time.Duration(minInt)*time.Minute {
					continue
				}
				lastRun[ep.ID] = now
				h := s.probeEndpoint(ctx, ep)
				s.epHealth.mu.Lock()
				prevState, hadPrev := s.epHealth.states[ep.ID]
				s.epHealth.states[ep.ID] = h
				s.epHealth.mu.Unlock()
				if hadPrev && prevState.Up != h.Up {
					if !h.Up {
						msg := fmt.Sprintf("Endpoint %s (%s) is DOWN: %s", ep.Name, ep.BaseURL, h.Error)
						go s.notifier.SendEvent(nc, "endpoint_down", "epdown:"+ep.ID, fmt.Sprintf("routeLLM Endpoint DOWN: %s", ep.Name), msg, false, 0)
					} else {
						msg := fmt.Sprintf("Endpoint %s (%s) is back UP (%dms).", ep.Name, ep.BaseURL, h.LatencyMS)
						go s.notifier.SendEvent(nc, "endpoint_up", "epup:"+ep.ID, fmt.Sprintf("routeLLM Endpoint UP: %s", ep.Name), msg, false, 0)
					}
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (s *Server) checkAllEndpoints(ctx context.Context) {
	snap := s.snap.Load()
	nc := snap.Notifications
	for _, ep := range snap.Endpoints {
		if !ep.Enabled || !ep.HealthCheckEnabled {
			continue
		}
		h := s.probeEndpoint(ctx, ep)

		s.epHealth.mu.Lock()
		prev, hadPrev := s.epHealth.states[ep.ID]
		s.epHealth.states[ep.ID] = h
		s.epHealth.mu.Unlock()

		// Notify only on transitions (up->down or down->up)
		if hadPrev && prev.Up != h.Up {
			if !h.Up {
				msg := fmt.Sprintf("Endpoint %s (%s) is DOWN: %s", ep.Name, ep.BaseURL, h.Error)
				go s.notifier.SendEvent(nc, "endpoint_down", "epdown:"+ep.ID, fmt.Sprintf("routeLLM Endpoint DOWN: %s", ep.Name), msg, false, 0)
			} else {
				msg := fmt.Sprintf("Endpoint %s (%s) is back UP (%dms).", ep.Name, ep.BaseURL, h.LatencyMS)
				go s.notifier.SendEvent(nc, "endpoint_up", "epup:"+ep.ID, fmt.Sprintf("routeLLM Endpoint UP: %s", ep.Name), msg, false, 0)
			}
		}
	}
}

func (s *Server) probeEndpoint(ctx context.Context, ep config.Endpoint) EndpointHealth {
	p := strings.TrimSpace(ep.HealthPath)
	if p == "" {
		switch ep.Adapter {
		case "rerank":
			p = "/info"
		case "passthrough":
			p = "/health"
		default:
			p = "/models"
		}
	}
	target := config.JoinEndpointURL(ep.BaseURL, p)
	pctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	start := time.Now()
	req, err := http.NewRequestWithContext(pctx, http.MethodGet, target, nil)
	if err != nil {
		return EndpointHealth{ID: ep.ID, Name: ep.Name, Up: false, Error: err.Error(), CheckedAt: time.Now().UTC().Format(time.RFC3339)}
	}
	// Resolve optional API key
	if ep.APIKeyEnc != "" {
		if key, err := auth.DecryptSecret(s.keySecret, ep.APIKeyEnc); err == nil && key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	} else if ep.APIKeyRef != "" {
		if key, err := config.ResolveSecret(ep.APIKeyRef); err == nil && key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}

	client := &http.Client{
		Timeout: 8 * time.Second,
		Transport: &http.Transport{
			Proxy:           nil,
			TLSClientConfig: &tls.Config{InsecureSkipVerify: ep.TLSInsecureSkip},
		},
	}
	resp, err := client.Do(req)
	lat := time.Since(start).Milliseconds()
	now := time.Now().UTC().Format(time.RFC3339)
	if err != nil {
		return EndpointHealth{ID: ep.ID, Name: ep.Name, Up: false, LatencyMS: lat, Error: err.Error(), CheckedAt: now}
	}
	defer resp.Body.Close()
	up := resp.StatusCode < 500
	errMsg := ""
	if !up {
		errMsg = fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	return EndpointHealth{ID: ep.ID, Name: ep.Name, Up: up, StatusCode: resp.StatusCode, LatencyMS: lat, Error: errMsg, CheckedAt: now}
}

func (s *Server) handleEndpointsHealth(w http.ResponseWriter, r *http.Request, _ store.Session) {
	writeJSON(w, http.StatusOK, map[string]any{"items": s.epHealth.list()})
}

func (s *Server) handleEndpointsHealthCheckNow(w http.ResponseWriter, r *http.Request, _ store.Session) {
	s.checkAllEndpoints(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"items": s.epHealth.list()})
}
