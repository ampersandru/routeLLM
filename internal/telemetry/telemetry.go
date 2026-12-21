package telemetry

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/routellm/routellm/internal/config"
)

// GPUReading represents an optional advisory telemetry snapshot for a GPU.
type GPUReading struct {
	UUID        string    `json:"uuid"`
	PCIAddress  string    `json:"pci_address,omitempty"`
	Name        string    `json:"name,omitempty"`
	FreeVRAMMiB int       `json:"free_vram_mib"`
	UsedVRAMMiB int       `json:"used_vram_mib"`
	TotalMiB    int       `json:"total_vram_mib"`
	ModelLoaded bool      `json:"model_loaded"`
	TempC       int       `json:"temp_c,omitempty"`
	UtilPct     int       `json:"util_pct,omitempty"`
	PowerW      int       `json:"power_w,omitempty"`
	ObservedAt  time.Time `json:"observed_at"`
	Source      string    `json:"source"` // disabled | mock | http
}

// Provider supplies advisory GPU telemetry. It never blocks routing on error.
type Provider struct {
	mu      sync.RWMutex
	cfg     config.TelemetryConfig
	reading *GPUReading
	lastErr string
	client  *http.Client
}

func NewProvider(cfg config.TelemetryConfig) *Provider {
	p := &Provider{
		cfg:    cfg,
		client: &http.Client{Timeout: 3 * time.Second},
	}
	if cfg.Mode == "mock" {
		ts := time.Now().UTC()
		if cfg.MockStale {
			ts = ts.Add(-time.Duration(cfg.MaxStaleSec+60) * time.Second)
		}
		p.reading = &GPUReading{
			UUID:        cfg.SecondaryGPUUUID,
			Name:        "Mock RTX 5060 Ti",
			FreeVRAMMiB: cfg.MockFreeVRAMMiB,
			TotalMiB:    16384,
			UsedVRAMMiB: 16384 - cfg.MockFreeVRAMMiB,
			ModelLoaded: cfg.MockLoaded,
			ObservedAt:  ts,
			Source:      "mock",
		}
	}
	return p
}

func (p *Provider) UpdateConfig(cfg config.TelemetryConfig) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cfg = cfg
	if cfg.Mode == "mock" {
		ts := time.Now().UTC()
		if cfg.MockStale {
			ts = ts.Add(-time.Duration(cfg.MaxStaleSec+60) * time.Second)
		}
		p.reading = &GPUReading{
			UUID:        cfg.SecondaryGPUUUID,
			Name:        "Mock RTX 5060 Ti",
			FreeVRAMMiB: cfg.MockFreeVRAMMiB,
			TotalMiB:    16384,
			UsedVRAMMiB: 16384 - cfg.MockFreeVRAMMiB,
			ModelLoaded: cfg.MockLoaded,
			ObservedAt:  ts,
			Source:      "mock",
		}
		p.lastErr = ""
	} else if cfg.Mode == "disabled" || cfg.Mode == "" {
		p.reading = nil
		p.lastErr = ""
	}
}

// SetMock allows tests to inject exact VRAM/loaded/staleness states dynamically.
func (p *Provider) SetMock(r GPUReading) {
	p.mu.Lock()
	defer p.mu.Unlock()
	r.Source = "mock"
	p.reading = &r
	p.lastErr = ""
}

// Poll refreshes telemetry from the configured authenticated HTTP agent.
func (p *Provider) Poll(ctx context.Context) error {
	p.mu.RLock()
	cfg := p.cfg
	p.mu.RUnlock()

	if cfg.Mode != "http" || cfg.AgentURL == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.AgentURL, nil)
	if err != nil {
		return err
	}
	if cfg.TokenRef != "" {
		if tok, err := config.ResolveSecret(cfg.TokenRef); err == nil && tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
	}
	resp, err := p.client.Do(req)
	if err != nil {
		p.mu.Lock()
		p.lastErr = err.Error()
		p.mu.Unlock()
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		err = fmt.Errorf("telemetry agent returned HTTP %d", resp.StatusCode)
		p.mu.Lock()
		p.lastErr = err.Error()
		p.mu.Unlock()
		return err
	}
	var r GPUReading
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		p.mu.Lock()
		p.lastErr = err.Error()
		p.mu.Unlock()
		return err
	}
	if r.ObservedAt.IsZero() {
		r.ObservedAt = time.Now().UTC()
	}
	r.Source = "http"
	p.mu.Lock()
	p.reading = &r
	p.lastErr = ""
	p.mu.Unlock()
	return nil
}

// Status returns the current reading, age in seconds, whether it is fresh, and any error.
func (p *Provider) Status() (mode string, reading *GPUReading, ageSec float64, fresh bool, lastErr string) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	mode = p.cfg.Mode
	if mode == "" {
		mode = "disabled"
	}
	lastErr = p.lastErr
	if p.reading == nil {
		return mode, nil, 0, false, lastErr
	}
	cp := *p.reading
	ageSec = time.Since(cp.ObservedAt).Seconds()
	maxStale := p.cfg.MaxStaleSec
	if maxStale <= 0 {
		maxStale = 30
	}
	fresh = ageSec >= 0 && ageSec <= float64(maxStale)
	return mode, &cp, ageSec, fresh, lastErr
}

// CanWakeSecondary evaluates the advisory VRAM wake guard for an unloaded secondary GPU.
// Returns (allowed, reason).
func (p *Provider) CanWakeSecondary(minFreeMiB int) (bool, string) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if minFreeMiB <= 0 {
		minFreeMiB = p.cfg.MinFreeVRAMMiB
	}
	if minFreeMiB <= 0 {
		minFreeMiB = 15360
	}
	mode := p.cfg.Mode
	if mode == "" || mode == "disabled" {
		return false, "telemetry_disabled"
	}
	if p.reading == nil {
		return false, "telemetry_unavailable"
	}
	maxStale := p.cfg.MaxStaleSec
	if maxStale <= 0 {
		maxStale = 30
	}
	age := time.Since(p.reading.ObservedAt).Seconds()
	if age > float64(maxStale) {
		return false, fmt.Sprintf("telemetry_stale_%.0fs", age)
	}
	if p.reading.ModelLoaded {
		return true, "model_already_loaded"
	}
	if p.reading.FreeVRAMMiB < minFreeMiB {
		return false, fmt.Sprintf("vram_insufficient_%d_lt_%d_mib", p.reading.FreeVRAMMiB, minFreeMiB)
	}
	return true, fmt.Sprintf("vram_ok_%d_mib", p.reading.FreeVRAMMiB)
}
