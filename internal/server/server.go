package server

import (
	"context"
	"crypto/rand"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/routellm/routellm/internal/admission"
	"github.com/routellm/routellm/internal/auth"
	"github.com/routellm/routellm/internal/config"
	"github.com/routellm/routellm/internal/metrics"
	"github.com/routellm/routellm/internal/notify"
	"github.com/routellm/routellm/internal/params"
	"github.com/routellm/routellm/internal/proxy"
	"github.com/routellm/routellm/internal/router"
	"github.com/routellm/routellm/internal/store"
	"github.com/routellm/routellm/internal/sysinfo"
	"github.com/routellm/routellm/internal/telemetry"
	"github.com/routellm/routellm/internal/ui"
)

type Server struct {
	store      *store.Store
	snap       atomic.Pointer[config.Snapshot]
	adm        *admission.Manager
	tel        *telemetry.Provider
	sysCol     *sysinfo.Collector
	lastSys    atomic.Pointer[sysinfo.Snapshot]
	px         *proxy.Handler
	oidc       *auth.OIDCManager
	keySecret  []byte
	loginLimit *auth.RateLimiter
	appRL      *rateLimiter
	notifier   *notify.Dispatcher
	epHealth   *healthTracker
	helpers    *helperState
	helperKey  atomic.Value
	mux        *http.ServeMux
	startAt    time.Time
	version    string
	spendMu    sync.Mutex
	spendAt    time.Time
	spendVer   int64
	spendCache map[string]float64
	hwPrevMu   sync.Mutex
	hwPrevAt   time.Time
	hwPrevW    float64
	hwPrevGPUs []sysinfo.GPUInfo
}

func New(st *store.Store, initial *config.Snapshot, keySecret []byte, version string) (*Server, error) {
	if err := initial.Validate(); err != nil {
		return nil, fmt.Errorf("invalid initial config: %w", err)
	}
	s := &Server{
		store:      st,
		adm:        admission.NewManager(initial.Groups),
		tel:        telemetry.NewProvider(initial.Telemetry),
		sysCol:     sysinfo.NewCollector(),
		oidc:       auth.NewOIDCManager(),
		keySecret:  keySecret,
		loginLimit: auth.NewRateLimiter(15, time.Minute),
		appRL:      newRateLimiter(),
		notifier:   notify.NewDispatcher(),
		epHealth:   newHealthTracker(),
		helpers:    newHelperState(),
		mux:        http.NewServeMux(),
		startAt:    time.Now().UTC(),
		version:    version,
	}
	s.snap.Store(initial)
	s.px = proxy.NewHandler(func() *config.Snapshot { return s.snap.Load() }, s.adm, s.tel, st, keySecret)
	s.px.OnCircuitOpen = func(groupID, endpointID, reason string) {
		nc := s.snap.Load().Notifications
		s.notifier.SendEvent(nc, "circuit_open", "cb:"+groupID, fmt.Sprintf("routeLLM circuit breaker open: %s", groupID), fmt.Sprintf("Endpoint %s (group %s) opened its circuit breaker: %s", endpointID, groupID, reason), false, 0)
	}
	s.px.OnVRAMBlock = func(endpointID, reason string) {
		nc := s.snap.Load().Notifications
		s.notifier.SendEvent(nc, "vram_block", "vram:"+endpointID, fmt.Sprintf("routeLLM VRAM guard blocked wake: %s", endpointID), reason, false, 0)
	}
	s.px.OnTokenUsage = func(appID string, totalTokens int64) {
		s.appRL.RecordTokens(appID, totalTokens)
	}
	s.px.OnRequestRecorded = func(rec proxy.RequestRecord) {
		snap := s.snap.Load()
		var pIn, pOut float64
		mdl := rec.UpstreamModel
		if mdl == "" {
			mdl = rec.PublicModel
		}
		if snap != nil {
			for _, m := range snap.Models {
				if m.UpstreamModel == mdl || m.ID == mdl {
					pIn = m.PriceInPerMTok
					pOut = m.PriceOutPerMTok
					break
				}
			}
		}
		var inT, caT, outT int64
		if rec.InputTokens != nil {
			inT = int64(*rec.InputTokens)
		}
		if rec.CachedTokens != nil {
			caT = int64(*rec.CachedTokens)
		}
		if rec.OutputTokens != nil {
			outT = int64(*rec.OutputTokens)
		}
		go func() {
			_ = s.store.AddStatsHourlyDelta(
				rec.StartedAt, rec.StatusClass, rec.State,
				rec.AppName, rec.EndpointID, rec.VirtualModel, rec.ResolvedAlias, mdl,
				inT, caT, outT, pIn, pOut,
			)
		}()
	}
	s.px.GetModelSpend = s.cachedModelSpendUSD
	if IsHelperMode() {
		s.registerHelperRoutes()
	} else {
		s.registerRoutes()
	}
	return s, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Security headers
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	s.mux.ServeHTTP(w, r)
}

func (s *Server) CurrentSnapshot() *config.Snapshot { return s.snap.Load() }

// StartBackgroundJobs runs optional telemetry polling, hardware sampling, WAL checkpoints, and retention pruning.
func (s *Server) StartBackgroundJobs(ctx context.Context) {
	if IsHelperMode() {
		return
	}
	log.Printf("[startup] starting background jobs (version=%s, policy_v=%d)", s.version, s.snap.Load().Version)
	s.startEndpointHealthLoop(ctx)
	s.startOpenRouterPricingLoop(ctx)
	// Run historic rollups asynchronously so HTTP listening is never blocked.
	go func() {
		snap := s.snap.Load()
		log.Printf("[startup] checking power_hourly backfill...")
		if err := s.store.BackfillPowerHourlyIfEmpty(snap.Power); err != nil {
			log.Printf("[startup] power_hourly backfill error: %v", err)
		}
		log.Printf("[startup] checking stats_hourly backfill...")
		if err := s.store.BackfillStatsHourlyIfEmpty(snap); err != nil {
			log.Printf("[startup] stats_hourly backfill error: %v", err)
		}
		log.Printf("[startup] backfill checks complete")
	}()
	// Take initial hardware sample asynchronously so startup never stalls on slow nvidia-smi/helpers.
	go s.sampleHardware(ctx)
	go func() {
		telTicker := time.NewTicker(10 * time.Second)
		hwTicker := time.NewTicker(30 * time.Second)
		cpTicker := time.NewTicker(60 * time.Second)
		defer telTicker.Stop()
		defer hwTicker.Stop()
		defer cpTicker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-telTicker.C:
				snap := s.snap.Load()
				if snap.Telemetry.Mode == "http" {
					_ = s.tel.Poll(ctx)
				}
			case <-hwTicker.C:
				s.sampleHardware(ctx)
			case <-cpTicker.C:
				_ = s.store.Checkpoint()
				st := s.snap.Load().Storage
				if st.RequestRetentionHours > 0 {
					if n, err := s.store.PruneRequestsByHours(st.RequestRetentionHours); err == nil && n > 0 {
						log.Printf("[prune] removed %d raw requests older than %dh (stats_hourly preserved)", n, st.RequestRetentionHours)
					}
				} else if st.RetentionDays > 0 {
					_, _ = s.store.Prune(st.RetentionDays)
				}
				if n, err := s.store.PruneHardwareSamples24h(); err == nil && n > 0 {
					log.Printf("[prune] removed %d hardware_samples older than 24h (power_hourly preserved)", n)
				}
				s.maybeAutoBackup(ctx)
			}
		}
	}()
}

func (s *Server) sampleHardware(ctx context.Context) {
	snap := s.snap.Load()
	var hw sysinfo.Snapshot
	if snap.Telemetry.Mode == "http" && snap.Telemetry.AgentURL != "" {
		// Try fetching rich GPU+System payload from standalone telemetryagent.
		if fetched, err := s.fetchAgentSysinfo(ctx, snap.Telemetry); err == nil {
			hw = fetched
		} else {
			hw = s.sysCol.Collect(ctx)
			if hw.GPUError == "" {
				hw.GPUError = err.Error()
			}
		}
	} else {
		hw = s.sysCol.Collect(ctx)
		if snap.Telemetry.Mode == "mock" {
			_, r, _, _, _ := s.tel.Status()
			if r != nil {
				hw.Source = "mock"
				hw.GPUs = []sysinfo.GPUInfo{{
					Index: 0, UUID: r.UUID, Name: r.Name,
					UtilPct: r.UtilPct, MemFreeMiB: r.FreeVRAMMiB, MemUsedMiB: r.UsedVRAMMiB, MemTotalMiB: r.TotalMiB,
					TempC: r.TempC, PowerW: float64(r.PowerW), ModelLoaded: r.ModelLoaded,
				}}
				hw.TotalPowerW = float64(r.PowerW)
				hw.GPUError = ""
			}
		}
	}
	s.pollHelperNodes()
	if curSnap := s.snap.Load(); curSnap != nil && len(curSnap.Helpers) > 0 {
		s.helpers.mu.RLock()
		for _, hn := range curSnap.Helpers {
			if !hn.Enabled {
				continue
			}
			hs := s.helpers.snaps[hn.ID]
			errStr := s.helpers.errors[hn.ID]
			isOffline := hs == nil || errStr != ""
			if hs != nil {
				for _, g := range hs.GPUs {
					gc := g
					gc.Name = "[" + hn.Name + "] " + gc.Name
					if gc.UUID == "" {
						gc.UUID = hn.ID + "-" + fmt.Sprintf("%d", gc.Index)
					}
					if isOffline {
						gc.Offline = true
						gc.OfflineError = errStr
						gc.UtilPct = 0
						gc.PowerW = 0
						gc.Processes = nil
					} else {
						hw.TotalPowerW += gc.PowerW
					}
					hw.GPUs = append(hw.GPUs, gc)
				}
			} else {
				hw.GPUs = append(hw.GPUs, sysinfo.GPUInfo{
					Index:        0,
					UUID:         hn.ID + "-offline",
					Name:         "[" + hn.Name + "] GPU (offline)",
					Offline:      true,
					OfflineError: errStr,
				})
			}
		}
		s.helpers.mu.RUnlock()
	}
	s.lastSys.Store(&hw)
	if nc := s.snap.Load().Notifications; nc.Enabled || len(nc.Channels) > 0 {
		for _, g := range hw.GPUs {
			if (nc.OnGPUTempC > 0 && float64(g.TempC) >= nc.OnGPUTempC) || len(nc.Channels) > 0 {
				go s.notifier.SendEvent(nc, "gpu_temp", "temp:"+g.UUID, fmt.Sprintf("routeLLM GPU Temp Alert: %s", g.Name), fmt.Sprintf("%s reached %d°C.", g.Name, g.TempC), false, float64(g.TempC))
			}
		}
	}
	// Strip volatile/process fields before persisting hardware_samples so DB stays compact.
	slimGPUs := make([]map[string]any, 0, len(hw.GPUs))
	for _, g := range hw.GPUs {
		if g.Offline {
			continue
		}
		slimGPUs = append(slimGPUs, map[string]any{
			"uuid":          g.UUID,
			"name":          g.Name,
			"power_w":       g.PowerW,
			"temp_c":        g.TempC,
			"util_pct":      g.UtilPct,
			"mem_used_mib":  g.MemUsedMiB,
			"mem_total_mib": g.MemTotalMiB,
		})
	}
	gpusJSON, _ := json.Marshal(slimGPUs)
	_ = s.store.RecordHardwareSample(sysinfo.HardwareSample{
		SampledAt:   hw.ObservedAt,
		TotalPowerW: hw.TotalPowerW,
		CPUPct:      hw.System.CPUPct,
		MemUsedMiB:  hw.System.MemUsedMiB,
		MemTotalMiB: hw.System.MemTotalMiB,
		GPUsJSON:    string(gpusJSON),
	})
	// Integrate incremental kWh & FROZEN cost into power_hourly using the active rate right now.
	s.hwPrevMu.Lock()
	prevAt, prevW, prevGPUs := s.hwPrevAt, s.hwPrevW, s.hwPrevGPUs
	s.hwPrevAt = hw.ObservedAt
	s.hwPrevW = hw.TotalPowerW
	s.hwPrevGPUs = hw.GPUs
	s.hwPrevMu.Unlock()
	if !prevAt.IsZero() {
		dt := hw.ObservedAt.Sub(prevAt).Hours()
		if dt > 0 && dt <= 0.25 {
			pCfg := s.snap.Load().Power
			tier, rate := sysinfo.LookupRate(pCfg, prevAt)
			avgW := (prevW + hw.TotalPowerW) / 2.0
			dKWh := (avgW / 1000.0) * dt
			dCost := dKWh * rate
			gd := map[string]store.GPUHourlyEntry{}
			for _, g := range prevGPUs {
				if g.Offline {
					continue
				}
				gk := (g.PowerW / 1000.0) * dt
				gd[g.UUID] = store.GPUHourlyEntry{
					Name:    g.Name,
					KWh:     gk,
					Cost:    gk * rate,
					PowerW:  g.PowerW,
					Samples: 1,
				}
			}
			_ = s.store.AddPowerHourlyDelta(prevAt, dKWh, dCost, hw.TotalPowerW, tier, rate, gd)
		}
	}
}

func (s *Server) fetchAgentSysinfo(ctx context.Context, cfg config.TelemetryConfig) (sysinfo.Snapshot, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.AgentURL, nil)
	if err != nil {
		return sysinfo.Snapshot{}, err
	}
	if cfg.TokenRef != "" {
		if tok, err := config.ResolveSecret(cfg.TokenRef); err == nil && tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
	}
	c := &http.Client{Timeout: 4 * time.Second}
	resp, err := c.Do(req)
	if err != nil {
		return sysinfo.Snapshot{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return sysinfo.Snapshot{}, fmt.Errorf("telemetry agent HTTP %d", resp.StatusCode)
	}
	var hw sysinfo.Snapshot
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&hw); err != nil {
		return sysinfo.Snapshot{}, err
	}
	if hw.ObservedAt.IsZero() {
		hw.ObservedAt = time.Now().UTC()
	}
	hw.Source = "http"
	if hw.TotalPowerW == 0 {
		for _, g := range hw.GPUs {
			hw.TotalPowerW += g.PowerW
		}
	}
	// Backfill missing mem_free_mib and host CPU % if the external agent omitted them.
	for i := range hw.GPUs {
		if hw.GPUs[i].MemFreeMiB == 0 && hw.GPUs[i].MemTotalMiB > hw.GPUs[i].MemUsedMiB {
			hw.GPUs[i].MemFreeMiB = hw.GPUs[i].MemTotalMiB - hw.GPUs[i].MemUsedMiB
		}
	}
	if hw.System.CPUPct == 0 {
		localSys := s.sysCol.Collect(ctx).System
		if localSys.CPUPct > 0 {
			hw.System.CPUPct = localSys.CPUPct
		}
		if hw.System.CPUCores == 0 {
			hw.System.CPUCores = localSys.CPUCores
		}
	}
	// Feed primary/first GPU reading into advisory VRAM guard if present.
	if len(hw.GPUs) > 0 {
		g := hw.GPUs[0]
		for _, cand := range hw.GPUs {
			if cfg.SecondaryGPUUUID != "" && cand.UUID == cfg.SecondaryGPUUUID {
				g = cand
				break
			}
		}
		s.tel.SetMock(telemetry.GPUReading{
			UUID: g.UUID, PCIAddress: g.PCIAddress, Name: g.Name,
			FreeVRAMMiB: g.MemFreeMiB, UsedVRAMMiB: g.MemUsedMiB, TotalMiB: g.MemTotalMiB,
			ModelLoaded: g.ModelLoaded, TempC: g.TempC, UtilPct: g.UtilPct, PowerW: int(g.PowerW),
			ObservedAt: hw.ObservedAt, Source: "http",
		})
	}
	return hw, nil
}

func (s *Server) registerRoutes() {
	// Health
	s.mux.HandleFunc("GET /health/live", s.handleHealthLive)
	s.mux.HandleFunc("GET /health/ready", s.handleHealthReady)

	// Prometheus metrics
	s.mux.HandleFunc("GET /metrics", s.handleMetrics)

	// Built-in MCP Streamable HTTP server (reuses existing port)
	s.mux.HandleFunc("GET /mcp", s.handleMCP)
	s.mux.HandleFunc("POST /mcp", s.handleMCP)
	s.mux.HandleFunc("DELETE /mcp", s.handleMCP)

	// OpenAI-compatible proxy API
	s.mux.HandleFunc("GET /v1/models", s.requireAppKey(s.px.HandleModels))
	s.mux.HandleFunc("POST /v1/chat/completions", s.requireAppKey(s.px.HandleChatCompletions))
	s.mux.HandleFunc("POST /v1/embeddings", s.requireAppKey(s.px.HandlePassthrough("/v1/embeddings")))
	s.mux.HandleFunc("POST /embeddings", s.requireAppKey(s.px.HandlePassthrough("/embeddings")))
	s.mux.HandleFunc("GET /props", s.requireAppKey(s.handleLlamaCppProps))
	s.mux.HandleFunc("GET /v1/props", s.requireAppKey(s.handleLlamaCppProps))
	s.mux.HandleFunc("GET /upstream/{model}/props", s.requireAppKey(s.handleLlamaCppProps))
	s.mux.HandleFunc("POST /v1/rerank", s.requireAppKeyOrLANRerank(s.px.HandlePassthrough("/v1/rerank")))
	s.mux.HandleFunc("POST /rerank", s.requireAppKeyOrLANRerank(s.px.HandlePassthrough("/rerank")))
	s.mux.HandleFunc("GET /info", s.requireAppKeyOrLANRerank(s.handleTEIInfo))
	s.mux.HandleFunc("POST /v1/decisions", s.requireAppKey(s.px.HandlePassthrough("/v1/decisions")))
	s.mux.HandleFunc("POST /v1/systemone", s.requireAppKey(s.px.HandlePassthrough("/v1/systemone")))

	// Explicit 501 for unimplemented MVP endpoints
	notImpl := func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusNotImplemented, map[string]any{
			"error": map[string]any{
				"message": "This endpoint is not implemented in routeLLM yet",
				"type":    "not_implemented",
			},
		})
	}
	s.mux.HandleFunc("POST /v1/responses", notImpl)
	s.mux.HandleFunc("POST /v1/messages", s.requireAppKey(s.handleAnthropicMessages))

	// Auth API
	s.mux.HandleFunc("GET /api/v1/auth/status", s.handleAuthStatus)
	s.mux.HandleFunc("POST /api/v1/auth/bootstrap", s.handleAuthBootstrap)
	s.mux.HandleFunc("POST /api/v1/auth/login", s.handleAuthLogin)
	s.mux.HandleFunc("POST /api/v1/auth/logout", s.handleAuthLogout)
	s.mux.HandleFunc("GET /api/v1/auth/oidc/login", s.handleOIDCLogin)
	s.mux.HandleFunc("GET /api/v1/auth/oidc/callback", s.handleOIDCCallback)
	s.mux.HandleFunc("GET /api/v1/auth/me", s.requireSession(false, s.handleAuthMe))

	// Dashboard & Admin API
	s.mux.HandleFunc("GET /api/v1/overview", s.requireSession(false, s.handleOverview))
	s.mux.HandleFunc("GET /api/v1/self/stats", s.requireSession(false, s.handleSelfStats))
	s.mux.HandleFunc("GET /api/v1/system", s.requireSession(false, s.handleSystem))
	s.mux.HandleFunc("GET /api/v1/requests", s.requireSession(false, s.handleListRequests))
	s.mux.HandleFunc("GET /api/v1/requests/export", s.requireSession(false, s.handleExportRequests))
	s.mux.HandleFunc("GET /api/v1/requests/{id}/content", s.requireSession(true, s.handleGetRequestContent))
	s.mux.HandleFunc("GET /api/v1/stats", s.requireSession(false, s.handleStats))
	s.mux.HandleFunc("GET /api/v1/apps", s.requireSession(false, s.handleListApps))
	s.mux.HandleFunc("POST /api/v1/apps", s.requireSession(true, s.handleUpsertApp))
	s.mux.HandleFunc("PUT /api/v1/apps/{id}", s.requireSession(true, s.handleUpsertApp))
	s.mux.HandleFunc("PATCH /api/v1/apps/{id}", s.requireSession(true, s.handleUpsertApp))
	s.mux.HandleFunc("DELETE /api/v1/apps/{id}", s.requireSession(true, s.handleDeleteApp))
	s.mux.HandleFunc("GET /api/v1/apps/{id}/credentials", s.requireSession(false, s.handleListCreds))
	s.mux.HandleFunc("POST /api/v1/apps/{id}/credentials", s.requireSession(true, s.handleCreateCred))
	s.mux.HandleFunc("GET /api/v1/credentials/{id}/reveal", s.requireSession(true, s.handleRevealCred))
	s.mux.HandleFunc("POST /api/v1/credentials/{id}/revoke", s.requireSession(true, s.handleRevokeCred))
	s.mux.HandleFunc("DELETE /api/v1/credentials/{id}", s.requireSession(true, s.handleDeleteCred))
	s.mux.HandleFunc("GET /api/v1/config", s.requireSession(false, s.handleGetConfig))
	s.mux.HandleFunc("PUT /api/v1/config", s.requireSession(true, s.handlePutConfig))
	s.mux.HandleFunc("GET /api/v1/config/export", s.requireSession(true, s.handleExportConfig))
	s.mux.HandleFunc("POST /api/v1/simulate", s.requireSession(false, s.handleSimulate))
	s.mux.HandleFunc("GET /api/v1/endpoints/health", s.requireSession(false, s.handleEndpointsHealth))
	s.mux.HandleFunc("POST /api/v1/endpoints/health/check", s.requireSession(true, s.handleEndpointsHealthCheckNow))
	s.mux.HandleFunc("GET /api/v1/endpoints/{id}/models", s.requireSession(true, s.handleDiscoverModels))
	s.mux.HandleFunc("POST /api/v1/models/openrouter-sync", s.requireSession(true, s.handleOpenRouterSync))
	s.mux.HandleFunc("POST /api/v1/endpoints/{id}/unload", s.requireSession(true, s.handleUnloadEndpoint))
	s.mux.HandleFunc("GET /api/v1/audit", s.requireSession(false, s.handleListAudit))
	s.mux.HandleFunc("GET /api/v1/backups", s.requireSession(true, s.handleListBackups))
	s.mux.HandleFunc("GET /api/v1/backups/download/{name}", s.requireSession(true, s.handleDownloadBackup))
	s.mux.HandleFunc("POST /api/v1/backup", s.requireSession(true, s.handleBackup))
	s.mux.HandleFunc("POST /api/v1/backups/restore", s.requireSession(true, s.handleRestoreBackup))
	s.mux.HandleFunc("DELETE /api/v1/backups/{name}", s.requireSession(true, s.handleDeleteBackup))
	s.mux.HandleFunc("POST /api/v1/chat", s.requireSession(true, s.handleAIChat))
	s.mux.HandleFunc("GET /api/v1/helpers", s.requireSession(false, s.handleListHelpersStatus))
	s.mux.HandleFunc("POST /api/v1/notifications/test", s.requireSession(true, s.handleTestNotifications))
	s.mux.HandleFunc("POST /api/v1/telemetry/mock", s.requireSession(true, s.handleSetMockTelemetry))

	// Embedded UI SPA
	s.mux.Handle("/", ui.Handler())
}

// --- Health & Metrics ---

func (s *Server) handleHealthLive(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"version": s.version,
		"uptime":  time.Since(s.startAt).Round(time.Second).String(),
	})
}

func (s *Server) handleHealthReady(w http.ResponseWriter, r *http.Request) {
	ok, dropped, lastErr := s.store.Health()
	snap := s.snap.Load()
	status := http.StatusOK
	state := "ready"
	if !ok || snap == nil {
		status = http.StatusServiceUnavailable
		state = "degraded"
	}
	writeJSON(w, status, map[string]any{
		"status":         state,
		"storage_ok":     ok,
		"dropped_logs":   dropped,
		"storage_error":  lastErr,
		"policy_version": snap.Version,
	})
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	snap := s.snap.Load()
	if snap.Server.MetricsRequireAuth {
		// Accept either a valid app API key or an authenticated dashboard session.
		rawKey := auth.ExtractBearer(r)
		authed := false
		if rawKey != "" {
			digest := auth.KeyDigest(s.keySecret, rawKey)
			if _, _, ok := s.store.LookupAppByKeyDigest(digest); ok {
				authed = true
			}
		}
		if !authed {
			if _, ok := s.sessionFromRequest(r); ok {
				authed = true
			}
		}
		if !authed {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "authentication required for /metrics"})
			return
		}
	}
	metrics.WritePrometheus(w, s.adm, s.store, s.lastSys.Load())
}

// --- Auth Middleware ---

func isPrivateLANAddr(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate()
}

// requireAppKeyOrLANRerank accepts normal Bearer app keys, OR allows keyless requests
// from private RFC1918/loopback IPs when a rerank endpoint explicitly sets allow_keyless_lan=true.
func (s *Server) requireAppKeyOrLANRerank(next func(http.ResponseWriter, *http.Request, proxy.AppIdentity)) http.HandlerFunc {
	strict := s.requireAppKey(next)
	return func(w http.ResponseWriter, r *http.Request) {
		if auth.ExtractBearer(r) != "" {
			strict(w, r)
			return
		}
		if isPrivateLANAddr(r.RemoteAddr) {
			snap := s.snap.Load()
			for _, ep := range snap.Endpoints {
				if ep.Enabled && ep.Adapter == "rerank" && ep.AllowKeylessLAN {
					next(w, r, proxy.AppIdentity{
						AppID:         "lan-rerank",
						AppName:       "LAN Rerank (keyless)",
						CredentialID:  "",
						AllowedModels: []string{"*"},
					})
					return
				}
			}
		}
		strict(w, r)
	}
}

func (s *Server) requireAppKey(next func(http.ResponseWriter, *http.Request, proxy.AppIdentity)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw := auth.ExtractBearer(r)
		if raw == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error": map[string]any{"message": "Missing Authorization Bearer API key", "type": "authentication_error"},
			})
			return
		}
		digest := auth.KeyDigest(s.keySecret, raw)
		app, credID, ok := s.store.LookupAppByKeyDigest(digest)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error": map[string]any{"message": "Invalid, expired, or revoked API key", "type": "authentication_error"},
			})
			return
		}
		if allowed, retrySec, reason := s.appRL.Allow(app.ID, app.RPMLimit, app.TPMLimit, app.DailyTokenLimit); !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(retrySec))
			writeJSON(w, http.StatusTooManyRequests, map[string]any{
				"error": map[string]any{"message": reason, "type": "rate_limit_exceeded"},
			})
			return
		}
		next(w, r, proxy.AppIdentity{
			AppID:         app.ID,
			AppName:       app.Name,
			CredentialID:  credID,
			AllowedModels: app.AllowedModels,
		})
	}
}

func (s *Server) sessionFromRequest(r *http.Request) (store.Session, bool) {
	if c, err := r.Cookie(auth.SessionCookie); err == nil && c.Value != "" {
		return s.store.GetSessionByDigest(auth.TokenDigest(c.Value))
	}
	// Optional trusted-header SSO ONLY from allowlisted proxy CIDRs.
	if u, role, ok := auth.TrustedHeaderIdentity(r, s.snap.Load().Security); ok {
		return store.Session{Username: u, Role: role, CSRFToken: "trusted-proxy"}, true
	}
	return store.Session{}, false
}

func (s *Server) requireSession(adminOnly bool, next func(http.ResponseWriter, *http.Request, store.Session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sess, ok := s.sessionFromRequest(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "authentication required"})
			return
		}
		if adminOnly && sess.Role != "admin" {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "admin role required"})
			return
		}
		// CSRF defense for state-changing requests authenticated by cookie.
		if r.Method != http.MethodGet && r.Method != http.MethodHead && sess.CSRFToken != "trusted-proxy" {
			tok := r.Header.Get("X-CSRF-Token")
			if tok == "" || tok != sess.CSRFToken {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "invalid or missing CSRF token"})
				return
			}
		}
		next(w, r, sess)
	}
}

// --- Auth Handlers ---

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	n, _ := s.store.CountUsers()
	sess, loggedIn := s.sessionFromRequest(r)
	resp := map[string]any{
		"needs_bootstrap": n == 0,
		"logged_in":       loggedIn,
		"oidc_enabled":    s.snap.Load().Security.OIDC.Enabled,
	}
	if loggedIn {
		resp["user"] = map[string]any{
			"username":   sess.Username,
			"role":       sess.Role,
			"csrf_token": sess.CSRFToken,
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleAuthBootstrap(w http.ResponseWriter, r *http.Request) {
	n, err := s.store.CountUsers()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if n > 0 {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "already bootstrapped"})
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	if body.Username == "" || len(body.Password) < 8 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "username required and password must be >= 8 characters"})
		return
	}
	hash, err := auth.HashPassword(body.Password)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "failed to hash password"})
		return
	}
	u, err := s.store.CreateUser(store.User{
		Username:     body.Username,
		PasswordHash: hash,
		Role:         "admin",
		AuthSource:   "local",
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.store.AddAudit(u.Username, "auth.bootstrap", "user", u.ID, "Created initial admin account", nil)
	s.issueSessionCookie(w, r, u)
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	if !s.loginLimit.Allow(r.RemoteAddr) {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "too many login attempts; retry shortly"})
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	u, err := s.store.GetUserByUsername(body.Username)
	if err != nil || u.Disabled || !auth.VerifyPassword(body.Password, u.PasswordHash) {
		s.store.AddAudit(body.Username, "auth.login_failed", "user", "", "Invalid login attempt", nil)
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid username or password"})
		return
	}
	s.store.AddAudit(u.Username, "auth.login", "user", u.ID, "Local login succeeded", nil)
	s.issueSessionCookie(w, r, u)
}

func (s *Server) issueSessionCookie(w http.ResponseWriter, r *http.Request, u store.User) {
	rawTok, err := auth.GenerateToken()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "session error"})
		return
	}
	csrf, _ := auth.GenerateToken()
	ttl := time.Duration(s.snap.Load().Security.SessionTTLHours) * time.Hour
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	sess := store.Session{
		ID:          randID("sess"),
		UserID:      u.ID,
		TokenDigest: auth.TokenDigest(rawTok),
		CSRFToken:   csrf,
		ExpiresAt:   time.Now().UTC().Add(ttl),
	}
	if err := s.store.CreateSession(sess, r.RemoteAddr, r.UserAgent()); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "failed to store session"})
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     auth.SessionCookie,
		Value:    rawTok,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.snap.Load().Security.CookieSecure,
		Expires:  sess.ExpiresAt,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"username":   u.Username,
		"role":       u.Role,
		"csrf_token": csrf,
	})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(auth.SessionCookie); err == nil && c.Value != "" {
		_ = s.store.RevokeSession(auth.TokenDigest(c.Value))
	}
	http.SetCookie(w, &http.Cookie{
		Name:     auth.SessionCookie,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		MaxAge:   -1,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request, sess store.Session) {
	writeJSON(w, http.StatusOK, map[string]any{
		"username":   sess.Username,
		"role":       sess.Role,
		"csrf_token": sess.CSRFToken,
	})
}

func (s *Server) handleOIDCLogin(w http.ResponseWriter, r *http.Request) {
	cfg := s.snap.Load().Security.OIDC
	redirectURL, err := s.oidc.StartAuth(r.Context(), cfg)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	http.Redirect(w, r, redirectURL, http.StatusFound)
}

func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	cfg := s.snap.Load().Security.OIDC
	state := r.URL.Query().Get("state")
	code := r.URL.Query().Get("code")
	if errMsg := r.URL.Query().Get("error"); errMsg != "" {
		http.Redirect(w, r, "/?oidc_error="+errMsg, http.StatusFound)
		return
	}
	oidcUser, err := s.oidc.HandleCallback(r.Context(), cfg, state, code)
	if err != nil {
		s.store.AddAudit("oidc", "auth.oidc_failed", "user", "", err.Error(), nil)
		http.Redirect(w, r, "/?oidc_error=callback_failed", http.StatusFound)
		return
	}
	u, err := s.store.UpsertOIDCUser(oidcUser.Subject, oidcUser.Username, oidcUser.Role)
	if err != nil {
		http.Redirect(w, r, "/?oidc_error=user_store_failed", http.StatusFound)
		return
	}
	s.store.AddAudit(u.Username, "auth.oidc_login", "user", u.ID, "OIDC login succeeded", map[string]any{"role": u.Role})

	rawTok, err := auth.GenerateToken()
	if err != nil {
		http.Redirect(w, r, "/?oidc_error=session_failed", http.StatusFound)
		return
	}
	csrf, _ := auth.GenerateToken()
	ttl := time.Duration(s.snap.Load().Security.SessionTTLHours) * time.Hour
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	sess := store.Session{
		ID:          randID("sess"),
		UserID:      u.ID,
		TokenDigest: auth.TokenDigest(rawTok),
		CSRFToken:   csrf,
		ExpiresAt:   time.Now().UTC().Add(ttl),
	}
	if err := s.store.CreateSession(sess, r.RemoteAddr, r.UserAgent()); err != nil {
		http.Redirect(w, r, "/?oidc_error=session_store_failed", http.StatusFound)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     auth.SessionCookie,
		Value:    rawTok,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.snap.Load().Security.CookieSecure,
		Expires:  sess.ExpiresAt,
	})
	http.Redirect(w, r, "/", http.StatusFound)
}

// --- Dashboard & Admin Handlers ---

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request, sess store.Session) {
	snap := s.snap.Load()
	telMode, telReading, telAge, telFresh, telErr := s.tel.Status()
	since24h := time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339)
	stats24h, _ := s.store.ComputeStats(store.RequestFilter{From: since24h})
	recentLimit := 20
	if lim, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && lim > 0 && lim <= 200 {
		recentLimit = lim
	}
	splitCSV := func(raw string) []string {
		if strings.TrimSpace(raw) == "" {
			return nil
		}
		var out []string
		for _, p := range strings.Split(raw, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
		return out
	}
	recentExclude := splitCSV(r.URL.Query().Get("exclude_groups"))
	latestExclude := splitCSV(r.URL.Query().Get("latest_exclude_groups"))
	recent, _, _ := s.store.QueryRequests(store.RequestFilter{Limit: recentLimit, ExcludeGroups: recentExclude})
	var latestReq *proxy.RequestRecord
	if len(latestExclude) == 0 && len(recentExclude) == 0 && len(recent) > 0 {
		cp := recent[0]
		latestReq = &cp
	} else if rows, _, err := s.store.QueryRequests(store.RequestFilter{Limit: 1, ExcludeGroups: latestExclude}); err == nil && len(rows) > 0 {
		cp := rows[0]
		latestReq = &cp
	}
	ok, dropped, dbErr := s.store.Health()

	writeJSON(w, http.StatusOK, map[string]any{
		"version":         s.version,
		"policy_version":  snap.Version,
		"uptime":          time.Since(s.startAt).Round(time.Second).String(),
		"groups":          s.adm.Status(),
		"active_requests": s.px.ActiveRequests(),
		"telemetry": map[string]any{
			"mode":    telMode,
			"reading": telReading,
			"age_sec": telAge,
			"fresh":   telFresh,
			"error":   telErr,
		},
		"storage": map[string]any{
			"ok":           ok,
			"dropped_logs": dropped,
			"error":        dbErr,
		},
		"stats_24h":       stats24h,
		"latest_request":  latestReq,
		"recent_requests": recent,
		"endpoints":       snap.Endpoints,
		"system":          s.lastSys.Load(),
		"helpers":         s.helperSystems("overview"),
		"process":         readSelfProcessStats(),
	})
}

func (s *Server) handleSystem(w http.ResponseWriter, r *http.Request, sess store.Session) {
	snap := s.snap.Load()
	from := r.URL.Query().Get("from")
	to := r.URL.Query().Get("to")
	rng := r.URL.Query().Get("range")
	if from == "" {
		switch rng {
		case "24h", "":
			from = time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339)
		case "7d":
			from = time.Now().UTC().AddDate(0, 0, -7).Format(time.RFC3339)
		case "30d":
			from = time.Now().UTC().AddDate(0, 0, -30).Format(time.RFC3339)
		case "365d":
			from = time.Now().UTC().AddDate(-1, 0, 0).Format(time.RFC3339)
		case "all":
			from = ""
		}
	}
	// CPU / Memory / GPU sparklines are always precise for the last 24 hours.
	last24From := time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339)
	samples, _ := s.store.QueryHardwareSamples(last24From, "", 3000)
	// Electricity cost uses frozen power_hourly rollups across the selected timeframe.
	powerSum, hrCnt, _ := s.store.ComputePowerSummaryFromHourly(from, to, snap.Power)
	if hrCnt == 0 {
		powerSum = sysinfo.ComputePowerSummary(samples, snap.Power)
	}
	// Also return the union of all known GPUs (live + historic) so System settings can toggle any GPU.
	allKnownMap := map[string]string{}
	if cur := s.lastSys.Load(); cur != nil {
		for _, g := range cur.GPUs {
			if g.UUID != "" && !g.Offline {
				allKnownMap[g.UUID] = g.Name
			}
		}
	}
	if allPS, _, err := s.store.ComputePowerSummaryFromHourly(from, to, config.PowerConfig{}); err == nil {
		for _, g := range allPS.ByGPU {
			if g.UUID != "" {
				if _, exists := allKnownMap[g.UUID]; !exists {
					allKnownMap[g.UUID] = g.Name
				}
			}
		}
	}
	knownGPUs := make([]map[string]string, 0, len(allKnownMap))
	for uuid, name := range allKnownMap {
		knownGPUs = append(knownGPUs, map[string]string{"uuid": uuid, "name": name})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"current":       s.lastSys.Load(),
		"helpers":       s.helperSystems("system"),
		"samples":       samples,
		"power_summary": powerSum,
		"power_config":  snap.Power,
		"known_gpus":    knownGPUs,
		"telemetry":     snap.Telemetry,
	})
}

func (s *Server) handleListRequests(w http.ResponseWriter, r *http.Request, sess store.Session) {
	f := parseFilter(r)
	rows, total, err := s.store.QueryRequests(f)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":  rows,
		"total":  total,
		"limit":  f.Limit,
		"offset": f.Offset,
	})
}

func (s *Server) handleGetRequestContent(w http.ResponseWriter, r *http.Request, sess store.Session) {
	id := r.PathValue("id")
	p, resp, ok := s.store.GetRequestContent(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "no stored content preview for this request (per-app log_content is off by default)"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"request_id": id, "prompt_preview": p, "response_preview": resp})
}

func (s *Server) handleExportRequests(w http.ResponseWriter, r *http.Request, sess store.Session) {
	f := parseFilter(r)
	f.Limit = 500
	rows, _, err := s.store.QueryRequests(f)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="routellm-requests.csv"`)
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"id", "started_at", "app", "public_model", "resolved_alias", "endpoint", "status", "duration_ms", "ttft_router_ms", "input_tokens", "cached_tokens", "output_tokens", "prefill_tps", "decode_tps", "draft_acceptance", "expert_vram_pct"})
	for _, x := range rows {
		_ = cw.Write([]string{
			x.ID, x.StartedAt, x.AppName, x.PublicModel, x.ResolvedAlias, x.EndpointID,
			strconv.Itoa(x.StatusCode), strconv.FormatInt(x.TotalMS, 10),
			fmtInt64Ptr(x.TTFTRouterMS), fmtIntPtr(x.InputTokens), fmtIntPtr(x.CachedTokens), fmtIntPtr(x.OutputTokens),
			fmtFloatPtr(x.PrefillTPS), fmtFloatPtr(x.DecodeTPS), fmtFloatPtr(x.DraftAcceptance), fmtFloatPtr(x.ExpertVRAMPct),
		})
	}
	cw.Flush()
}

func (s *Server) cachedModelSpendUSD(snap *config.Snapshot) map[string]float64 {
	if snap == nil {
		return nil
	}
	hasCostRule := false
	for _, r := range snap.Rules {
		if r.Enabled && r.MatchCostModel != "" && r.MatchCostUSD > 0 {
			hasCostRule = true
			break
		}
	}
	if !hasCostRule {
		return nil
	}
	s.spendMu.Lock()
	if s.spendCache != nil && s.spendVer == snap.Version && time.Since(s.spendAt) < 30*time.Second {
		out := s.spendCache
		s.spendMu.Unlock()
		return out
	}
	s.spendMu.Unlock()

	now := time.Now().UTC()
	out := map[string]float64{}
	// Group models by billing cycle start date so we run the minimum number of SQL queries.
	sinceCache := map[string]map[string][2]int64{}
	for _, m := range snap.Models {
		if m.PriceInPerMTok == 0 && m.PriceOutPerMTok == 0 {
			continue
		}
		since := m.BillingCycleStart(now).Format(time.RFC3339)
		toks, ok := sinceCache[since]
		if !ok {
			var err error
			toks, err = s.store.ComputeModelTokensSince(since)
			if err != nil {
				continue
			}
			sinceCache[since] = toks
		}
		var inTok, outTok int64
		if pair, ok := toks[m.UpstreamModel]; ok && m.UpstreamModel != "" {
			inTok += pair[0]
			outTok += pair[1]
		}
		if m.ID != "" && m.ID != m.UpstreamModel {
			if pair, ok := toks[m.ID]; ok {
				inTok += pair[0]
				outTok += pair[1]
			}
		}
		cost := (float64(inTok)/1_000_000)*m.PriceInPerMTok + (float64(outTok)/1_000_000)*m.PriceOutPerMTok
		out[m.ID] = cost
		if m.UpstreamModel != "" {
			out[m.UpstreamModel] = cost
		}
	}
	s.spendMu.Lock()
	s.spendCache = out
	s.spendAt = time.Now()
	s.spendVer = snap.Version
	s.spendMu.Unlock()
	return out
}

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request, sess store.Session) {
	f := parseFilter(r)
	if f.From == "" {
		switch r.URL.Query().Get("range") {
		case "24h":
			f.From = time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339)
		case "7d":
			f.From = time.Now().UTC().AddDate(0, 0, -7).Format(time.RFC3339)
		case "30d":
			f.From = time.Now().UTC().AddDate(0, 0, -30).Format(time.RFC3339)
		case "365d":
			f.From = time.Now().UTC().AddDate(-1, 0, 0).Format(time.RFC3339)
		}
	}
	snap := s.snap.Load()
	sum, epSavings, hrRows, err := s.store.ComputeStatsFromHourly(f, snap)
	if err != nil || hrRows == 0 {
		// Fall back to raw requests table if stats_hourly hasn't finished backfilling yet.
		rawSum, rawErr := s.store.ComputeStats(f)
		if rawErr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": rawErr.Error()})
			return
		}
		sum = rawSum
		prices := map[string]struct {
			in, out float64
			label   string
		}{}
		for _, m := range snap.Models {
			lbl := m.UpstreamModel
			if lbl == "" {
				lbl = m.ID
			}
			pp := struct {
				in, out float64
				label   string
			}{in: m.PriceInPerMTok, out: m.PriceOutPerMTok, label: lbl}
			if m.UpstreamModel != "" {
				prices[m.UpstreamModel] = pp
			}
			prices[m.ID] = pp
		}
		savMap := map[string]*store.ModelSavingSummary{}
		var totalSavings float64
		for _, g := range sum.ByModel {
			if g.Key == "" {
				continue
			}
			pp := prices[g.Key]
			lbl := g.Key
			if pp.label != "" {
				lbl = pp.label
			}
			sUSD := (float64(g.InputTokens)/1_000_000)*pp.in + (float64(g.OutputTokens)/1_000_000)*pp.out
			totalSavings += sUSD
			ms, exists := savMap[lbl]
			if !exists {
				ms = &store.ModelSavingSummary{Key: lbl, PriceInPerMTok: pp.in, PriceOutPerMTok: pp.out}
				savMap[lbl] = ms
			}
			ms.Requests += g.Requests
			ms.InputTokens += g.InputTokens
			ms.OutputTokens += g.OutputTokens
			ms.SavingsUSD += sUSD
		}
		epSavings = make([]store.ModelSavingSummary, 0, len(savMap))
		for _, v := range savMap {
			epSavings = append(epSavings, *v)
		}
		sum.EstimatedCostUSD = totalSavings
	}

	powerSum, hrCnt, _ := s.store.ComputePowerSummaryFromHourly(f.From, f.To, snap.Power)
	if hrCnt == 0 {
		hwSamples, _ := s.store.QueryHardwareSamples(f.From, f.To, 3000)
		powerSum = sysinfo.ComputePowerSummary(hwSamples, snap.Power)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"total_requests":      sum.TotalRequests,
		"success_count":       sum.SuccessCount,
		"error_count":         sum.ErrorCount,
		"canceled_count":      sum.CanceledCount,
		"interrupted_count":   sum.InterruptedCount,
		"input_tokens":        sum.InputTokens,
		"cached_tokens":       sum.CachedTokens,
		"output_tokens":       sum.OutputTokens,
		"unknown_usage_count": sum.UnknownUsageCnt,
		"duration_p50_ms":     sum.DurationP50MS,
		"duration_p95_ms":     sum.DurationP95MS,
		"duration_p99_ms":     sum.DurationP99MS,
		"ttft_p50_ms":         sum.TTFTP50MS,
		"ttft_p95_ms":         sum.TTFTP95MS,
		"ttft_p99_ms":         sum.TTFTP99MS,
		"decode_tps_median":   sum.DecodeTPSMedian,
		"prefill_tps_median":  sum.PrefillTPSMedian,
		"by_app":              sum.ByApp,
		"by_model":            sum.ByModel,
		"by_virtual_model":    sum.ByVirtualModel,
		"by_alias":            sum.ByAlias,
		"by_endpoint":         sum.ByEndpoint,
		"time_series":         sum.TimeSeries,
		"savings_by_endpoint": epSavings,
		"estimated_cost_usd":  sum.EstimatedCostUSD,
		"electricity_cost":    powerSum.TotalCost,
		"electricity_kwh":     powerSum.TotalKWh,
		"currency":            powerSum.Currency,
		"net_savings":         sum.EstimatedCostUSD - powerSum.TotalCost,
	})
}

func (s *Server) handleListApps(w http.ResponseWriter, r *http.Request, sess store.Session) {
	apps, err := s.store.ListApps()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": apps})
}

func (s *Server) handleUpsertApp(w http.ResponseWriter, r *http.Request, sess store.Session) {
	var body struct {
		ID            string   `json:"id"`
		Name          string   `json:"name"`
		Description   string   `json:"description"`
		Enabled       *bool    `json:"enabled"`
		Labels        []string `json:"labels"`
		AllowedModels []string `json:"allowed_models"`
		RPMLimit      int      `json:"rpm_limit"`
		MaxQueue      int      `json:"max_queue"`
		LogContent    bool     `json:"log_content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	if pathID := r.PathValue("id"); pathID != "" {
		body.ID = pathID
	}
	if body.Name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "app name is required"})
		return
	}
	enabled := true // Safe default for newly created apps when omitted
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	a := store.App{
		ID:            body.ID,
		Name:          body.Name,
		Description:   body.Description,
		Enabled:       enabled,
		Labels:        body.Labels,
		AllowedModels: body.AllowedModels,
		RPMLimit:      body.RPMLimit,
		MaxQueue:      body.MaxQueue,
		LogContent:    body.LogContent,
	}
	saved, err := s.store.UpsertApp(a)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	s.store.AddAudit(sess.Username, "app.upsert", "app", saved.ID, "Updated app "+saved.Name, nil)
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleDeleteApp(w http.ResponseWriter, r *http.Request, sess store.Session) {
	id := r.PathValue("id")
	if err := s.store.DeleteApp(id); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.store.AddAudit(sess.Username, "app.delete", "app", id, "Deleted app "+id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleListCreds(w http.ResponseWriter, r *http.Request, sess store.Session) {
	creds, err := s.store.ListCredentials(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": creds})
}

func (s *Server) handleCreateCred(w http.ResponseWriter, r *http.Request, sess store.Session) {
	appID := r.PathValue("id")
	var body struct {
		Label       string `json:"label"`
		ExistingKey string `json:"existing_key"` // Optional operator-supplied migration key
		WeakAck     bool   `json:"weak_ack"`
		ExpiresDays int    `json:"expires_days"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	var plaintext, prefix string
	var err error
	if body.ExistingKey != "" {
		plaintext = body.ExistingKey
		if len(plaintext) < 16 && !body.WeakAck {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "imported key is short (<16 chars); set weak_ack=true to acknowledge"})
			return
		}
		if len(plaintext) > 8 {
			prefix = plaintext[:8] + "..."
		} else {
			prefix = "imported..."
		}
	} else {
		plaintext, prefix, err = auth.GenerateAPIKey()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "failed to generate key"})
			return
		}
	}
	var exp *string
	if body.ExpiresDays > 0 {
		e := time.Now().UTC().AddDate(0, 0, body.ExpiresDays).Format(time.RFC3339)
		exp = &e
	}
	encKey, err := auth.EncryptSecret(s.keySecret, plaintext)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "failed to encrypt key"})
		return
	}
	cred, err := s.store.CreateCredential(store.Credential{
		AppID:     appID,
		Digest:    auth.KeyDigest(s.keySecret, plaintext),
		KeyEnc:    encKey,
		Prefix:    prefix,
		Label:     body.Label,
		ExpiresAt: exp,
		WeakAck:   body.WeakAck,
	})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	s.store.AddAudit(sess.Username, "credential.create", "credential", cred.ID, "Created credential for app "+appID, map[string]any{"prefix": prefix})
	writeJSON(w, http.StatusCreated, map[string]any{
		"credential": cred,
		"api_key":    plaintext, // Shown ONCE only
	})
}

func (s *Server) handleRevealCred(w http.ResponseWriter, r *http.Request, sess store.Session) {
	id := r.PathValue("id")
	enc, err := s.store.GetCredentialEncryptedKey(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "credential not found"})
		return
	}
	if enc == "" {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "this credential was created before reveal support (rotate/recreate to enable reveal)"})
		return
	}
	plain, err := auth.DecryptSecret(s.keySecret, enc)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "failed to decrypt credential"})
		return
	}
	s.store.AddAudit(sess.Username, "credential.reveal", "credential", id, "Revealed API key "+id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"api_key": plain})
}

func (s *Server) handleRevokeCred(w http.ResponseWriter, r *http.Request, sess store.Session) {
	id := r.PathValue("id")
	if err := s.store.RevokeCredential(id); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.store.AddAudit(sess.Username, "credential.revoke", "credential", id, "Revoked credential "+id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleDeleteCred(w http.ResponseWriter, r *http.Request, sess store.Session) {
	id := r.PathValue("id")
	if err := s.store.DeleteCredential(id); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.store.AddAudit(sess.Username, "credential.delete", "credential", id, "Deleted credential "+id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) sanitizeSnapshotForAPI(snap *config.Snapshot) config.Snapshot {
	cp := *snap
	eps := make([]config.Endpoint, len(snap.Endpoints))
	for i, ep := range snap.Endpoints {
		ep.HasAPIKey = ep.APIKeyEnc != ""
		ep.APIKeyEnc = ""
		ep.APIKey = ""
		eps[i] = ep
	}
	cp.Endpoints = eps
	hls := make([]config.HelperNode, len(snap.Helpers))
	for i, hn := range snap.Helpers {
		hn.HasAPIKey = hn.APIKeyEnc != ""
		hn.APIKeyEnc = ""
		hn.APIKey = ""
		hls[i] = hn
	}
	cp.Helpers = hls
	return cp
}

func (s *Server) handleGetConfig(w http.ResponseWriter, r *http.Request, sess store.Session) {
	writeJSON(w, http.StatusOK, s.sanitizeSnapshotForAPI(s.snap.Load()))
}

func (s *Server) handlePutConfig(w http.ResponseWriter, r *http.Request, sess store.Session) {
	var body struct {
		ExpectedVersion int64           `json:"expected_version"`
		Note            string          `json:"note"`
		Snapshot        config.Snapshot `json:"snapshot"`
		Rename          *struct {
			Kind   string `json:"kind"` // group | endpoint | model | alias
			OldKey string `json:"old_key"`
			NewKey string `json:"new_key"`
		} `json:"rename"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	// Cascade ID / alias name renames config-wide when requested.
	if body.Rename != nil && body.Rename.OldKey != "" && body.Rename.NewKey != "" && body.Rename.OldKey != body.Rename.NewKey {
		oldK, newK := body.Rename.OldKey, body.Rename.NewKey
		switch body.Rename.Kind {
		case "group":
			for i := range body.Snapshot.Endpoints {
				if body.Snapshot.Endpoints[i].GroupID == oldK {
					body.Snapshot.Endpoints[i].GroupID = newK
				}
			}
		case "endpoint":
			for i := range body.Snapshot.Models {
				if body.Snapshot.Models[i].EndpointID == oldK {
					body.Snapshot.Models[i].EndpointID = newK
				}
			}
		case "model":
			for i := range body.Snapshot.Aliases {
				if body.Snapshot.Aliases[i].ModelID == oldK {
					body.Snapshot.Aliases[i].ModelID = newK
				}
			}
		case "alias":
			for i := range body.Snapshot.Virtuals {
				for j, c := range body.Snapshot.Virtuals[i].Candidates {
					if c == oldK {
						body.Snapshot.Virtuals[i].Candidates[j] = newK
					}
				}
			}
		}
	}
	// Encrypt any newly supplied inline endpoint API keys; preserve existing encrypted keys when omitted.
	prevSnap := s.snap.Load()
	prevKeys := map[string]string{}
	for _, pe := range prevSnap.Endpoints {
		if pe.APIKeyEnc != "" {
			prevKeys[pe.ID] = pe.APIKeyEnc
		}
	}
	// Preserve encrypted key if an endpoint ID was renamed.
	if body.Rename != nil && body.Rename.Kind == "endpoint" && body.Rename.OldKey != "" && body.Rename.NewKey != "" {
		if enc, ok := prevKeys[body.Rename.OldKey]; ok {
			prevKeys[body.Rename.NewKey] = enc
		}
	}
	for i := range body.Snapshot.Endpoints {
		ep := &body.Snapshot.Endpoints[i]
		if ep.APIKey != "" {
			enc, err := auth.EncryptSecret(s.keySecret, ep.APIKey)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "failed to encrypt endpoint api_key"})
				return
			}
			ep.APIKeyEnc = enc
			ep.APIKey = ""
		} else if ep.APIKeyEnc == "" {
			if prevEnc, ok := prevKeys[ep.ID]; ok {
				ep.APIKeyEnc = prevEnc
			}
		}
	}
	prevHelperKeys := map[string]string{}
	for _, hn := range s.snap.Load().Helpers {
		if hn.APIKeyEnc != "" {
			prevHelperKeys[hn.ID] = hn.APIKeyEnc
		}
	}
	for i := range body.Snapshot.Helpers {
		hn := &body.Snapshot.Helpers[i]
		if hn.APIKey != "" {
			enc, err := auth.EncryptSecret(s.keySecret, hn.APIKey)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "failed to encrypt helper api_key"})
				return
			}
			hn.APIKeyEnc = enc
			hn.APIKey = ""
		} else if hn.APIKeyEnc == "" {
			if prevEnc, ok := prevHelperKeys[hn.ID]; ok {
				hn.APIKeyEnc = prevEnc
			}
		}
	}
	// Never overwrite a real MCP token with the redacted placeholder or empty string.
	if body.Snapshot.MCP.Token == "••••••••" || strings.TrimSpace(body.Snapshot.MCP.Token) == "" {
		if prevSnap.MCP.Token != "" && prevSnap.MCP.Token != "••••••••" {
			body.Snapshot.MCP.Token = prevSnap.MCP.Token
		}
	}
	// Create a lightweight config-only JSON backup before persisting manual configuration edits.
	if bName, bErr := s.createConfigBackup("config-edit", ""); bErr != nil {
		log.Printf("pre-save config backup failed: %v", bErr)
	} else {
		log.Printf("pre-save config backup created: %s", bName)
	}
	saved, err := s.store.SaveSnapshot(&body.Snapshot, body.ExpectedVersion, sess.Username, body.Note)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	s.snap.Store(saved)
	s.adm.Reconfigure(saved.Groups)
	s.tel.UpdateConfig(saved.Telemetry)
	s.store.AddAudit(sess.Username, "config.update", "config", strconv.FormatInt(saved.Version, 10), "Updated config snapshot: "+body.Note, nil)
	if len(saved.Notifications.Channels) > 0 {
		prevModels := map[string]config.RealModel{}
		for _, pm := range prevSnap.Models {
			prevModels[pm.ID] = pm
		}
		nowStr := time.Now().UTC().Format(time.RFC3339)
		for _, nm := range saved.Models {
			pm, ok := prevModels[nm.ID]
			if !ok {
				continue
			}
			if pm.PriceInPerMTok != nm.PriceInPerMTok || pm.PriceOutPerMTok != nm.PriceOutPerMTok {
				label := nm.DisplayName
				if label == "" {
					label = nm.UpstreamModel
				}
				if label == "" {
					label = nm.ID
				}
				title := fmt.Sprintf("routeLLM Price Change: %s", label)
				msg := fmt.Sprintf("Model %s (%s) pricing updated by %s:\nPrevious: $%.4f / $%.4f per 1M\nNew: $%.4f / $%.4f per 1M",
					label, nm.ID, sess.Username, pm.PriceInPerMTok, pm.PriceOutPerMTok, nm.PriceInPerMTok, nm.PriceOutPerMTok)
				go s.notifier.SendEvent(saved.Notifications, "price_change", "price:"+nm.ID+":"+nowStr, title, msg, false, 0)
			}
		}
	}
	if saved.Storage.RequestRetentionHours > 0 && saved.Storage.RequestRetentionHours != prevSnap.Storage.RequestRetentionHours {
		go func(hrs int) {
			if n, err := s.store.PruneRequestsByHours(hrs); err == nil {
				log.Printf("[prune] request retention changed to %dh: purged %d raw requests (stats_hourly preserved)", hrs, n)
			}
		}(saved.Storage.RequestRetentionHours)
	}
	writeJSON(w, http.StatusOK, s.sanitizeSnapshotForAPI(saved))
}

func (s *Server) handleExportConfig(w http.ResponseWriter, r *http.Request, sess store.Session) {
	snap := s.sanitizeSnapshotForAPI(s.snap.Load())
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="routellm-config.json"`)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(snap)
}

func (s *Server) handleSimulate(w http.ResponseWriter, r *http.Request, sess store.Session) {
	var body struct {
		Model        string         `json:"model"`
		AppName      string         `json:"app_name"`
		Date         string         `json:"date"`
		Time         string         `json:"time"`
		PayloadBytes int64          `json:"payload_bytes"`
		RequestType  string         `json:"request_type"`
		BusyGroups     []string           `json:"busy_groups"`
		OnFailure      bool               `json:"on_failure"`
		FailedGroup    string             `json:"failed_group"`
		FailedEndpoint string             `json:"failed_endpoint"`
		FailedModel    string             `json:"failed_model"`
		ModelSpendUSD  map[string]float64 `json:"model_spend_usd"`
		HasMedia       bool               `json:"has_media"`
		HasTools       bool               `json:"has_tools"`
		ClientParams   map[string]any     `json:"client_params"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	simNow := time.Now()
	if body.Date != "" && body.Time != "" {
		if t, err := time.ParseInLocation("2006-01-02 15:04", body.Date+" "+body.Time, simNow.Location()); err == nil {
			simNow = t
		}
	} else if body.Time != "" {
		if t, err := time.ParseInLocation("15:04", body.Time, simNow.Location()); err == nil {
			simNow = time.Date(simNow.Year(), simNow.Month(), simNow.Day(), t.Hour(), t.Minute(), 0, 0, simNow.Location())
		}
	}
	reqType := strings.ToLower(strings.TrimSpace(body.RequestType))
	hasMedia := body.HasMedia || reqType == "image"
	hasTools := body.HasTools || reqType == "tools"
	var busyMap map[string]bool
	if len(body.BusyGroups) > 0 {
		busyMap = map[string]bool{}
		for _, gid := range body.BusyGroups {
			if gid = strings.TrimSpace(gid); gid != "" {
				busyMap[gid] = true
			}
		}
	}
	snap := s.snap.Load()
	spendMap := s.cachedModelSpendUSD(snap)
	if len(body.ModelSpendUSD) > 0 {
		merged := map[string]float64{}
		for k, v := range spendMap {
			merged[k] = v
		}
		for k, v := range body.ModelSpendUSD {
			merged[k] = v
		}
		spendMap = merged
	}
	dec, err := router.Plan(snap, s.adm, s.tel, router.RequestFacts{
		Model:         body.Model,
		AppName:       body.AppName,
		Now:           simNow,
		PayloadBytes:  body.PayloadBytes,
		RequestType:   reqType,
		BusyGroups:     busyMap,
		ModelSpendUSD:  spendMap,
		OnFailure:      body.OnFailure || body.FailedGroup != "" || body.FailedEndpoint != "" || body.FailedModel != "",
		FailedGroup:    strings.TrimSpace(body.FailedGroup),
		FailedEndpoint: strings.TrimSpace(body.FailedEndpoint),
		FailedModel:    strings.TrimSpace(body.FailedModel),
		HasMedia:       hasMedia,
		HasTools:      hasTools,
	})
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	previews := []params.Preview{}
	client := body.ClientParams
	if client == nil {
		client = map[string]any{"model": body.Model}
	}
	for _, ev := range dec.Evaluations {
		alias, okA := snap.FindAliasByName(ev.AliasName)
		if !okA {
			continue
		}
		model, okM := snap.FindModel(alias.ModelID)
		if !okM {
			continue
		}
		ep, okE := snap.FindEndpoint(model.EndpointID)
		if !okE {
			continue
		}
		_, prev, err := params.Transform(client, dec.Virtual, alias, model, ep)
		if err == nil {
			previews = append(previews, prev)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"decision": dec,
		"previews": previews,
	})
}

// handleLlamaCppProps proxies GET /props (and /v1/props, /upstream/{model}/props) to the enabled
// embedding endpoint so Frigate's llama_cpp GenAI plugin reads media markers & model metadata cleanly.
func (s *Server) handleLlamaCppProps(w http.ResponseWriter, r *http.Request, ident proxy.AppIdentity) {
	snap := s.snap.Load()
	var ep *config.Endpoint
	for i := range snap.Endpoints {
		if snap.Endpoints[i].Enabled && snap.Endpoints[i].Adapter == "embedding" {
			ep = &snap.Endpoints[i]
			break
		}
	}
	if ep == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "no enabled embedding endpoint configured"})
		return
	}
	base := strings.TrimRight(ep.BaseURL, "/")
	base = strings.TrimSuffix(base, "/v1")
	u := base + "/props"
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u, nil)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	if ep.APIKeyEnc != "" {
		if key, err := auth.DecryptSecret(s.keySecret, ep.APIKeyEnc); err == nil && key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	} else if ep.APIKeyRef != "" {
		if key, err := config.ResolveSecret(ep.APIKeyRef); err == nil && key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}
	c := &http.Client{Timeout: 8 * time.Second}
	resp, err := c.Do(req)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "embedding /props probe failed: " + err.Error()})
		return
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	} else {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(raw)
}

// handleTEIInfo proxies GET /info to the enabled rerank endpoint so Hindsight's TEICrossEncoder.initialize() succeeds.
func (s *Server) handleTEIInfo(w http.ResponseWriter, r *http.Request, ident proxy.AppIdentity) {
	snap := s.snap.Load()
	var ep *config.Endpoint
	for i := range snap.Endpoints {
		if snap.Endpoints[i].Enabled && snap.Endpoints[i].Adapter == "rerank" {
			ep = &snap.Endpoints[i]
			break
		}
	}
	if ep == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "no enabled rerank endpoint configured"})
		return
	}
	u := config.JoinEndpointURL(ep.BaseURL, "/info")
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u, nil)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	c := &http.Client{Timeout: 8 * time.Second}
	resp, err := c.Do(req)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "rerank /info probe failed: " + err.Error()})
		return
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	} else {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(raw)
}

func (s *Server) handleDiscoverModels(w http.ResponseWriter, r *http.Request, sess store.Session) {
	epID := r.PathValue("id")
	snap := s.snap.Load()
	ep, ok := snap.FindEndpoint(epID)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "endpoint not found"})
		return
	}
	u := config.JoinEndpointURL(ep.BaseURL, "/v1/models")
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u, nil)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if ep.APIKeyEnc != "" {
		if plain, err := auth.DecryptSecret(s.keySecret, ep.APIKeyEnc); err == nil && plain != "" {
			req.Header.Set("Authorization", "Bearer "+plain)
		}
	} else if key, err := config.ResolveSecret(ep.APIKeyRef); err == nil && key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "discovery failed: " + err.Error()})
		return
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": fmt.Sprintf("upstream returned HTTP %d", resp.StatusCode)})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func (s *Server) handleUnloadEndpoint(w http.ResponseWriter, r *http.Request, sess store.Session) {
	epID := r.PathValue("id")
	if err := s.px.UnloadEndpoint(r.Context(), epID); err != nil {
		writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
		return
	}
	s.store.AddAudit(sess.Username, "endpoint.unload", "endpoint", epID, "Invoked vendor unload on "+epID, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleListAudit(w http.ResponseWriter, r *http.Request, sess store.Session) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	items, err := s.store.ListAudit(limit)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleBackup(w http.ResponseWriter, r *http.Request, sess store.Session) {
	name, err := s.createBackup(r.Context(), "manual", sess.Username)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "name": name, "path": filepath.Join(s.backupDir(), name)})
}

func (s *Server) handleSetMockTelemetry(w http.ResponseWriter, r *http.Request, sess store.Session) {
	var body struct {
		FreeVRAMMiB int  `json:"free_vram_mib"`
		ModelLoaded bool `json:"model_loaded"`
		Stale       bool `json:"stale"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	ts := time.Now().UTC()
	if body.Stale {
		ts = ts.Add(-120 * time.Second)
	}
	snap := s.snap.Load()
	cp := *snap
	cp.Telemetry.Mode = "mock"
	cp.Telemetry.MockFreeVRAMMiB = body.FreeVRAMMiB
	cp.Telemetry.MockLoaded = body.ModelLoaded
	cp.Telemetry.MockStale = body.Stale
	s.tel.UpdateConfig(cp.Telemetry)
	s.tel.SetMock(telemetry.GPUReading{
		UUID:        "mock-5060ti",
		Name:        "Mock RTX 5060 Ti",
		FreeVRAMMiB: body.FreeVRAMMiB,
		TotalMiB:    16384,
		UsedVRAMMiB: 16384 - body.FreeVRAMMiB,
		ModelLoaded: body.ModelLoaded,
		ObservedAt:  ts,
	})
	s.store.AddAudit(sess.Username, "telemetry.mock", "telemetry", "mock", "Updated mock GPU telemetry", map[string]any{"free_vram_mib": body.FreeVRAMMiB, "loaded": body.ModelLoaded, "stale": body.Stale})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// --- Helpers ---

func parseFilter(r *http.Request) store.RequestFilter {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	return store.RequestFilter{
		From:        q.Get("from"),
		To:          q.Get("to"),
		AppID:       q.Get("app_id"),
		PublicModel: q.Get("model"),
		Alias:       q.Get("alias"),
		EndpointID:  q.Get("endpoint"),
		StatusClass: q.Get("status"),
		Search:      q.Get("q"),
		Limit:       limit,
		Offset:      offset,
		SortBy:      q.Get("sort"),
		SortDir:     q.Get("dir"),
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("writeJSON error: %v", err)
	}
}

func fmtIntPtr(p *int) string {
	if p == nil {
		return ""
	}
	return strconv.Itoa(*p)
}

func fmtInt64Ptr(p *int64) string {
	if p == nil {
		return ""
	}
	return strconv.FormatInt(*p, 10)
}

func fmtFloatPtr(p *float64) string {
	if p == nil {
		return ""
	}
	return strconv.FormatFloat(*p, 'f', 2, 64)
}

func (s *Server) handleTestNotifications(w http.ResponseWriter, r *http.Request, sess store.Session) {
	var body struct {
		ChannelID string `json:"channel_id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	nc := s.snap.Load().Notifications
	title := "routeLLM Test Notification"
	msg := fmt.Sprintf("Triggered by %s at %s.", sess.Username, time.Now().Format(time.RFC3339))
	if body.ChannelID != "" {
		for _, ch := range nc.Channels {
			if ch.ID == body.ChannelID {
				if err := s.notifier.SendSingleChannel(ch, title, msg); err != nil {
					writeJSON(w, http.StatusOK, map[string]any{"ok": false, "errors": []string{err.Error()}})
					return
				}
				writeJSON(w, http.StatusOK, map[string]any{"ok": true, "errors": []string{}})
				return
			}
		}
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "errors": []string{"notification channel not found"}})
		return
	}
	errs := s.notifier.Send(nc, "", title, msg, true)
	s.store.AddAudit(sess.Username, "notifications.test", "notifications", "", fmt.Sprintf("errors=%d", len(errs)), nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": len(errs) == 0, "errors": errs})
}

func randID(prefix string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return prefix + "_" + hex.EncodeToString(b)
}

// LoadOrCreateSecret reads a persistent HMAC secret from /data/.secret_key (or creates one).
func LoadOrCreateSecret(dataDir string) ([]byte, error) {
	if env := strings.TrimSpace(os.Getenv("ROUTELLM_SECRET_KEY")); env != "" {
		return []byte(env), nil
	}
	if err := os.MkdirAll(dataDir, 0o750); err != nil {
		return nil, err
	}
	p := filepath.Join(dataDir, ".secret_key")
	if b, err := os.ReadFile(p); err == nil && len(strings.TrimSpace(string(b))) >= 16 {
		return []byte(strings.TrimSpace(string(b))), nil
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	hexKey := hex.EncodeToString(b)
	if err := os.WriteFile(p, []byte(hexKey+"\n"), 0o600); err != nil {
		return nil, err
	}
	return []byte(hexKey), nil
}
