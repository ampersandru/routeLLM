package server

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/routellm/routellm/internal/auth"
	"github.com/routellm/routellm/internal/store"
	"github.com/routellm/routellm/internal/sysinfo"
)

// IsHelperMode reports whether HELPER=true (or 1) is set in the container environment.
func IsHelperMode() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("HELPER")))
	return v == "true" || v == "1" || v == "yes"
}

type helperState struct {
	mu      sync.RWMutex
	snaps   map[string]*sysinfo.Snapshot
	errors  map[string]string
	checked map[string]string
}

func newHelperState() *helperState {
	return &helperState{
		snaps:   map[string]*sysinfo.Snapshot{},
		errors:  map[string]string{},
		checked: map[string]string{},
	}
}

func genHelperKey() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return "rlm-hlp-" + hex.EncodeToString(b)
}

func (s *Server) helperKeyPath() string {
	dataDir := strings.TrimSpace(os.Getenv("ROUTELLM_DATA_DIR"))
	if dataDir == "" {
		dataDir = "/data"
	}
	return filepath.Join(dataDir, ".helper_key")
}

func (s *Server) loadOrCreateHelperKey() string {
	if env := strings.TrimSpace(os.Getenv("HELPER_API_KEY")); env != "" {
		return env
	}
	p := s.helperKeyPath()
	if b, err := os.ReadFile(p); err == nil && len(strings.TrimSpace(string(b))) >= 12 {
		return strings.TrimSpace(string(b))
	}
	k := genHelperKey()
	_ = os.MkdirAll(filepath.Dir(p), 0o750)
	_ = os.WriteFile(p, []byte(k+"\n"), 0o600)
	return k
}

func (s *Server) rotateHelperKey() string {
	k := genHelperKey()
	p := s.helperKeyPath()
	_ = os.MkdirAll(filepath.Dir(p), 0o750)
	_ = os.WriteFile(p, []byte(k+"\n"), 0o600)
	s.helperKey.Store(k)
	return k
}

// registerHelperRoutes configures a minimal server when HELPER=true.
func (s *Server) registerHelperRoutes() {
	s.helperKey.Store(s.loadOrCreateHelperKey())
	s.mux.HandleFunc("GET /health/live", s.handleHealthLive)
	s.mux.HandleFunc("GET /helper/telemetry", s.handleHelperTelemetry)
	s.mux.HandleFunc("POST /helper/rotate-key", s.handleHelperRotateKey)
	s.mux.HandleFunc("GET /", s.handleHelperUI)
}

func (s *Server) handleHelperTelemetry(w http.ResponseWriter, r *http.Request) {
	expected, _ := s.helperKey.Load().(string)
	tok := auth.ExtractBearer(r)
	if expected == "" || tok == "" || subtle.ConstantTimeCompare([]byte(tok), []byte(expected)) != 1 {
		w.Header().Set("WWW-Authenticate", `Bearer realm="routeLLM Helper"`)
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid or missing helper API key"})
		return
	}
	hw := s.sysCol.Collect(r.Context())
	writeJSON(w, http.StatusOK, hw)
}

func (s *Server) handleHelperRotateKey(w http.ResponseWriter, r *http.Request) {
	k := s.rotateHelperKey()
	writeJSON(w, http.StatusOK, map[string]any{"api_key": k})
}

func (s *Server) handleHelperUI(w http.ResponseWriter, r *http.Request) {
	key, _ := s.helperKey.Load().(string)
	host := r.Host
	if host == "" {
		host = "localhost:8080"
	}
	port := "8080"
	if idx := strings.LastIndex(host, ":"); idx >= 0 {
		port = host[idx+1:]
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	helperURL := scheme + "://" + host
	hw := s.sysCol.Collect(r.Context())

	var gpuRows strings.Builder
	for _, g := range hw.GPUs {
		fmt.Fprintf(&gpuRows, `<div class="row"><strong>%s</strong><span>%d°C · %.0fW · %d%% · %d/%d MiB</span></div>`,
			html.EscapeString(g.Name), g.TempC, g.PowerW, g.UtilPct, g.MemUsedMiB, g.MemTotalMiB)
	}
	if gpuRows.Len() == 0 {
		gpuRows.WriteString(`<div class="muted">No NVIDIA GPUs detected (nvidia-smi unavailable or not passed through).</div>`)
	}

	page := fmt.Sprintf(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>routeLLM Helper Node</title>
<style>
body{margin:0;padding:32px;background:#0b0d10;color:#f3f5f8;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;}
.card{max-width:560px;margin:0 auto;background:#12151a;border:1px solid #232934;border-radius:10px;padding:24px;}
h1{margin:0 0 4px;font-size:18px;display:flex;align-items:center;gap:8px;}
.dot{width:10px;height:10px;border-radius:50%%;background:#f07c36;display:inline-block;}
.muted{color:#8a94a6;font-size:12px;}
label{display:block;font-size:11px;color:#8a94a6;text-transform:uppercase;letter-spacing:.06em;margin:14px 0 4px;}
.val{font-family:ui-monospace,SFMono-Regular,Menlo,monospace;background:#0b0d10;border:1px solid #232934;border-radius:6px;padding:8px 10px;font-size:13px;display:flex;justify-content:space-between;align-items:center;gap:8px;word-break:break-all;}
button{background:#181c23;color:#f3f5f8;border:1px solid #232934;border-radius:6px;padding:6px 12px;cursor:pointer;font-size:12px;}
button.primary{background:#f07c36;color:#fff;border-color:#f07c36;}
.row{display:flex;justify-content:space-between;gap:8px;font-size:12px;padding:6px 0;border-bottom:1px solid #232934;}
.actions{display:flex;gap:8px;margin-top:16px;flex-wrap:wrap;}
</style></head><body><div class="card">
<h1><span class="dot"></span>routeLLM Helper Node <span class="muted">v%s</span></h1>
<div class="muted">HELPER=true · Add this node in your main routeLLM → Settings → Helper Nodes</div>
<label>URL</label><div class="val"><span id="u">%s</span><button onclick="navigator.clipboard.writeText('%s')">Copy</button></div>
<label>Port</label><div class="val"><span>%s</span></div>
<label>API Key</label><div class="val"><span id="k">%s</span><button onclick="navigator.clipboard.writeText(document.getElementById('k').textContent)">Copy</button></div>
<div class="actions"><button class="primary" onclick="rotateKey()">Generate New API Key</button></div>
<label style="margin-top:20px;">Local Hardware Detected</label>
<div class="row"><strong>Host CPU</strong><span>%.1f%% · %d cores</span></div>
<div class="row"><strong>Host Memory</strong><span>%.1f / %.1f GiB</span></div>
%s
</div><script>
async function rotateKey(){
  const r = await fetch('/helper/rotate-key',{method:'POST'});
  if(r.ok){ const j = await r.json(); document.getElementById('k').textContent = j.api_key; }
}
</script></body></html>`,
		html.EscapeString(s.version),
		html.EscapeString(helperURL), html.EscapeString(helperURL),
		html.EscapeString(port),
		html.EscapeString(key),
		hw.System.CPUPct, hw.System.CPUCores,
		float64(hw.System.MemUsedMiB)/1024.0, float64(hw.System.MemTotalMiB)/1024.0,
		gpuRows.String(),
	)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(page))
}

func (s *Server) pollHelperNodes() {
	snap := s.snap.Load()
	if snap == nil || len(snap.Helpers) == 0 {
		return
	}
	c := &http.Client{Timeout: 6 * time.Second}
	now := time.Now().UTC().Format(time.RFC3339)
	for _, h := range snap.Helpers {
		if !h.Enabled {
			continue
		}
		target := strings.TrimRight(strings.TrimSpace(h.URL), "/") + "/helper/telemetry"
		req, err := http.NewRequest(http.MethodGet, target, nil)
		if err != nil {
			s.helpers.mu.Lock()
			s.helpers.errors[h.ID] = err.Error()
			s.helpers.checked[h.ID] = now
			s.helpers.mu.Unlock()
			continue
		}
		if h.APIKeyEnc != "" {
			if k, err := auth.DecryptSecret(s.keySecret, h.APIKeyEnc); err == nil && k != "" {
				req.Header.Set("Authorization", "Bearer "+k)
			}
		} else if h.APIKey != "" {
			req.Header.Set("Authorization", "Bearer "+h.APIKey)
		}
		resp, err := c.Do(req)
		if err != nil {
			s.helpers.mu.Lock()
			s.helpers.errors[h.ID] = err.Error()
			s.helpers.checked[h.ID] = now
			s.helpers.mu.Unlock()
			continue
		}
		var hw sysinfo.Snapshot
		decErr := json.NewDecoder(resp.Body).Decode(&hw)
		_ = resp.Body.Close()
		s.helpers.mu.Lock()
		s.helpers.checked[h.ID] = now
		if resp.StatusCode >= 300 {
			s.helpers.errors[h.ID] = fmt.Sprintf("HTTP %d", resp.StatusCode)
		} else if decErr != nil {
			s.helpers.errors[h.ID] = decErr.Error()
		} else {
			s.helpers.snaps[h.ID] = &hw
			s.helpers.errors[h.ID] = ""
		}
		s.helpers.mu.Unlock()
	}
}

func (s *Server) handleListHelpersStatus(w http.ResponseWriter, r *http.Request, _ store.Session) {
	snap := s.snap.Load()
	s.helpers.mu.RLock()
	defer s.helpers.mu.RUnlock()
	items := make([]map[string]any, 0, len(snap.Helpers))
	for _, h := range snap.Helpers {
		st := s.helpers.snaps[h.ID]
		gpuCount := 0
		if st != nil {
			gpuCount = len(st.GPUs)
		}
		items = append(items, map[string]any{
			"id":               h.ID,
			"name":             h.Name,
			"url":              h.URL,
			"enabled":          h.Enabled,
			"show_in_overview": h.ShowInOverview,
			"show_in_system":   h.ShowInSystem,
			"count_power":      h.CountPower,
			"has_api_key":      h.APIKeyEnc != "",
			"up":               st != nil && s.helpers.errors[h.ID] == "",
			"gpu_count":        gpuCount,
			"error":            s.helpers.errors[h.ID],
			"checked_at":       s.helpers.checked[h.ID],
			"snapshot":         st,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// HelperSystemInfo exposes a helper node's host CPU & memory metrics to Overview and System views.
type HelperSystemInfo struct {
	ID      string             `json:"id"`
	Name    string             `json:"name"`
	URL     string             `json:"url"`
	Offline bool               `json:"offline,omitempty"`
	Error   string             `json:"error,omitempty"`
	System  sysinfo.SystemInfo `json:"system"`
}

func (s *Server) helperSystems(scope string) []HelperSystemInfo {
	snap := s.snap.Load()
	if snap == nil || len(snap.Helpers) == 0 {
		return []HelperSystemInfo{}
	}
	s.helpers.mu.RLock()
	defer s.helpers.mu.RUnlock()
	out := make([]HelperSystemInfo, 0, len(snap.Helpers))
	for _, h := range snap.Helpers {
		if !h.Enabled {
			continue
		}
		if scope == "overview" && !h.ShowInOverview {
			continue
		}
		if scope == "system" && !h.ShowInSystem {
			continue
		}
		st := s.helpers.snaps[h.ID]
		errStr := s.helpers.errors[h.ID]
		info := HelperSystemInfo{
			ID:      h.ID,
			Name:    h.Name,
			URL:     h.URL,
			Offline: st == nil || errStr != "",
			Error:   errStr,
		}
		if st != nil {
			info.System = st.System
		}
		out = append(out, info)
	}
	return out
}
