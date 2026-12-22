package server

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/routellm/routellm/internal/auth"
	"github.com/routellm/routellm/internal/config"
	"github.com/routellm/routellm/internal/store"
	"github.com/routellm/routellm/internal/sysinfo"
)

type rpcReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func isLoopbackAddr(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// handleMCP serves the Model Context Protocol (MCP) Streamable HTTP JSON-RPC 2.0
// endpoint on routeLLM's existing port at POST /mcp.
func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	cfg := s.snap.Load().MCP
	if !cfg.Enabled {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "MCP agent access is disabled in Settings"})
		return
	}
	if !cfg.AllowLAN && !isLoopbackAddr(r.RemoteAddr) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "MCP is restricted to loopback connections (enable Allow 0.0.0.0 connections in Settings)"})
		return
	}
	if cfg.RequireAuth {
		tok := auth.ExtractBearer(r)
		if cfg.Token == "" || tok == "" || subtle.ConstantTimeCompare([]byte(tok), []byte(cfg.Token)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="routeLLM MCP"`)
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid or missing MCP bearer token"})
			return
		}
	}

	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, map[string]any{
			"name":     "routeLLM",
			"version":  s.version,
			"endpoint": "/mcp",
			"status":   "ready",
		})
		return
	}
	if r.Method == http.MethodDelete {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	var req rpcReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"jsonrpc": "2.0", "id": nil,
			"error": map[string]any{"code": -32700, "message": "parse error: " + err.Error()},
		})
		return
	}

	reply := func(result any) {
		writeJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}
	replyErr := func(code int, msg string) {
		writeJSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0", "id": req.ID,
			"error": map[string]any{"code": code, "message": msg},
		})
	}

	switch req.Method {
	case "initialize":
		reply(map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "routeLLM", "version": s.version},
		})
	case "notifications/initialized":
		w.WriteHeader(http.StatusNoContent)
	case "ping":
		reply(map[string]any{})
	case "tools/list":
		reply(map[string]any{"tools": allMCPToolDefs()})
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			replyErr(-32602, "invalid params: "+err.Error())
			return
		}
		out, err := s.callMCPTool(r, p.Name, p.Arguments)
		if err != nil {
			reply(map[string]any{
				"isError": true,
				"content": []map[string]any{{"type": "text", "text": err.Error()}},
			})
			return
		}
		b, _ := json.MarshalIndent(out, "", "  ")
		reply(map[string]any{
			"content": []map[string]any{{"type": "text", "text": string(b)}},
		})
	default:
		replyErr(-32601, "method not found: "+req.Method)
	}
}

func mcpToolDefs() []map[string]any {
	return []map[string]any{
		{
			"name":        "get_overview",
			"description": "Get live routeLLM overview: active/queued slots per group, circuit breaker states, telemetry status, and 24h summary stats.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "get_stats",
			"description": "Get token usage, request counts, top apps/endpoints/virtual models/aliases, latency percentiles, electricity cost, and net savings for a time window (e.g. hours=48, or range='24h'|'7d'|'30d'|'365d'|'all').",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"hours": map[string]any{"type": "number", "description": "Lookback window in hours (e.g. 48 for the past 48 hours)."},
					"range": map[string]any{"type": "string", "description": "Preset range: 24h, 7d, 30d, 365d, or all."},
					"from":  map[string]any{"type": "string", "description": "Optional RFC3339 start timestamp."},
					"to":    map[string]any{"type": "string", "description": "Optional RFC3339 end timestamp."},
				},
			},
		},
		{
			"name":        "list_requests",
			"description": "Query recent or filtered LLM requests (app, model, alias, status, latency, tokens, errors).",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"limit": map[string]any{"type": "integer", "description": "Max rows (default 25, max 200)."},
					"hours": map[string]any{"type": "number", "description": "Optional lookback window in hours."},
					"q":     map[string]any{"type": "string", "description": "Search query matching app, model, alias, endpoint, or request ID."},
				},
			},
		},
		{
			"name":        "get_system_status",
			"description": "Get current host CPU/RAM, GPU temps/power/VRAM/load, TOU electricity tier, and power cost summary.",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"range": map[string]any{"type": "string", "description": "Preset range: 24h, 7d, 30d, 365d, or all."}},
			},
		},
		{
			"name":        "get_endpoints_health",
			"description": "Get live health status (up/down, latency, error, last checked) for health-checked endpoints.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "check_endpoints_health",
			"description": "Trigger an immediate health probe on all endpoints with health checks enabled.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "get_config",
			"description": "Read the active routeLLM config snapshot (groups, endpoints, models, aliases, virtual models, routing rules, power/TOU, notifications). Secrets are redacted.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "update_config",
			"description": "Validate and save a new config snapshot using optimistic locking (expected_version). Preserves encrypted endpoint API keys automatically.",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"snapshot", "expected_version"},
				"properties": map[string]any{
					"snapshot":         map[string]any{"type": "object", "description": "Full updated config snapshot object."},
					"expected_version": map[string]any{"type": "integer", "description": "Current snapshot version from get_config."},
					"note":             map[string]any{"type": "string", "description": "Audit log note describing the change."},
				},
			},
		},
		{
			"name":        "set_alias_params",
			"description": "Update sampling defaults (e.g. temperature, top_p, top_k, min_p, repetition_penalty, presence_penalty) on an existing alias.",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"alias_name", "params"},
				"properties": map[string]any{
					"alias_name": map[string]any{"type": "string", "description": "Exact alias name, e.g. 3090:thinking-tools-esp."},
					"params":     map[string]any{"type": "object", "description": "Key-value map of defaults to merge into alias.defaults."},
				},
			},
		},
		{
			"name":        "list_apps",
			"description": "List all apps, their enabled status, allowed models, and rate limits (API keys are never exposed).",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "upsert_app",
			"description": "Create or update an app (name, enabled, allowed_models, rpm_limit, tpm_limit, daily_token_limit).",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"name"},
				"properties": map[string]any{
					"id":                map[string]any{"type": "string"},
					"name":              map[string]any{"type": "string"},
					"enabled":           map[string]any{"type": "boolean"},
					"allowed_models":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"rpm_limit":         map[string]any{"type": "integer"},
					"tpm_limit":         map[string]any{"type": "integer"},
					"daily_token_limit": map[string]any{"type": "integer"},
				},
			},
		},
		{
			"name":        "send_test_notification",
			"description": "Send a test notification to a configured channel ID (or all channels if omitted).",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"channel_id": map[string]any{"type": "string"}},
			},
		},
		{
			"name":        "list_helpers",
			"description": "List all configured routeLLM helper nodes, their live up/down status, GPU counts, and display/power flags (API keys redacted).",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "upsert_helper",
			"description": "Add or update a routeLLM helper node (e.g. a remote server running routeLLM with HELPER=true).",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"name", "url"},
				"properties": map[string]any{
					"id":               map[string]any{"type": "string"},
					"name":             map[string]any{"type": "string"},
					"url":              map[string]any{"type": "string", "description": "Base URL of helper node, e.g. http://192.168.29.100:18030"},
					"api_key":          map[string]any{"type": "string", "description": "Bearer API key from helper node (stored encrypted)."},
					"enabled":          map[string]any{"type": "boolean"},
					"show_in_overview": map[string]any{"type": "boolean"},
					"show_in_system":   map[string]any{"type": "boolean"},
					"count_power":      map[string]any{"type": "boolean"},
				},
			},
		},
		{
			"name":        "delete_helper",
			"description": "Remove a helper node by ID.",
			"inputSchema": map[string]any{
				"type":       "object",
				"required":   []string{"id"},
				"properties": map[string]any{"id": map[string]any{"type": "string"}},
			},
		},
	}
}

func (s *Server) callMCPTool(r *http.Request, name string, args map[string]any) (any, error) {
	if args == nil {
		args = map[string]any{}
	}
	switch name {
	case "get_overview":
		snap := s.snap.Load()
		f := store.RequestFilter{From: time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339)}
		sum, _ := s.store.ComputeStats(f)
		ok, dropped, _ := s.store.Health()
		telMode, telReading, telAge, telFresh, telErr := s.tel.Status()
		return map[string]any{
			"version":        s.version,
			"policy_version": snap.Version,
			"groups":         s.adm.Status(),
			"telemetry":      map[string]any{"mode": telMode, "reading": telReading, "age_sec": telAge, "fresh": telFresh, "error": telErr},
			"storage":        map[string]any{"ok": ok, "dropped_logs": dropped},
			"stats_24h":      sum,
		}, nil

	case "get_stats":
		var f store.RequestFilter
		if hrs, ok := args["hours"].(float64); ok && hrs > 0 {
			f.From = time.Now().UTC().Add(-time.Duration(hrs * float64(time.Hour))).Format(time.RFC3339)
			f.To = time.Now().UTC().Format(time.RFC3339)
		} else if fromStr, ok := args["from"].(string); ok && fromStr != "" {
			f.From = fromStr
			if toStr, ok := args["to"].(string); ok && toStr != "" {
				f.To = toStr
			}
		} else {
			rng, _ := args["range"].(string)
			f.From, f.To = rangeToWindow(rng)
		}
		sum, err := s.store.ComputeStats(f)
		if err != nil {
			return nil, err
		}
		snap := s.snap.Load()
		hwSamples, _ := s.store.QueryHardwareSamples(f.From, f.To, 5000)
		ps := sysinfo.ComputePowerSummary(hwSamples, snap.Power)
		type pricePair struct {
			in, out float64
			label   string
		}
		prices := map[string]pricePair{}
		for _, m := range snap.Models {
			lbl := m.UpstreamModel
			if lbl == "" {
				lbl = m.ID
			}
			pp := pricePair{in: m.PriceInPerMTok, out: m.PriceOutPerMTok, label: lbl}
			if m.UpstreamModel != "" {
				prices[m.UpstreamModel] = pp
			}
			prices[m.ID] = pp
		}
		type modelSaving struct {
			Model           string  `json:"model"`
			Requests        int64   `json:"requests"`
			InputTokens     int64   `json:"input_tokens"`
			OutputTokens    int64   `json:"output_tokens"`
			PriceInPerMTok  float64 `json:"price_in_per_mtok"`
			PriceOutPerMTok float64 `json:"price_out_per_mtok"`
			SavingsUSD      float64 `json:"savings_usd"`
		}
		savMap := map[string]*modelSaving{}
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
				ms = &modelSaving{Model: lbl, PriceInPerMTok: pp.in, PriceOutPerMTok: pp.out}
				savMap[lbl] = ms
			}
			ms.Requests += g.Requests
			ms.InputTokens += g.InputTokens
			ms.OutputTokens += g.OutputTokens
			ms.SavingsUSD += sUSD
		}
		savList := make([]modelSaving, 0, len(savMap))
		for _, v := range savMap {
			savList = append(savList, *v)
		}
		return map[string]any{
			"window_from":               f.From,
			"window_to":                 f.To,
			"total_requests":            sum.TotalRequests,
			"success_count":             sum.SuccessCount,
			"error_count":               sum.ErrorCount,
			"input_tokens":              sum.InputTokens,
			"output_tokens":             sum.OutputTokens,
			"cached_tokens":             sum.CachedTokens,
			"total_tokens":              sum.InputTokens + sum.OutputTokens,
			"by_app":                    sum.ByApp,
			"by_model":                  sum.ByModel,
			"by_endpoint":               sum.ByEndpoint,
			"by_virtual_model":          sum.ByVirtualModel,
			"by_alias":                  sum.ByAlias,
			"estimated_api_savings_usd": totalSavings,
			"savings_by_model":          savList,
			"electricity_cost":          ps.TotalCost,
			"electricity_kwh":           ps.TotalKWh,
			"net_savings_usd":           totalSavings - ps.TotalCost,
			"currency":                  ps.Currency,
			"duration_p50_ms":           sum.DurationP50MS,
			"duration_p95_ms":           sum.DurationP95MS,
			"decode_tps_median":         sum.DecodeTPSMedian,
			"prefill_tps_median":        sum.PrefillTPSMedian,
		}, nil

	case "list_requests":
		lim := 25
		if v, ok := args["limit"].(float64); ok && v > 0 {
			lim = int(v)
			if lim > 200 {
				lim = 200
			}
		}
		f := store.RequestFilter{Limit: lim}
		if q, ok := args["q"].(string); ok {
			f.Search = q
		}
		if hrs, ok := args["hours"].(float64); ok && hrs > 0 {
			f.From = time.Now().UTC().Add(-time.Duration(hrs * float64(time.Hour))).Format(time.RFC3339)
		}
		items, total, err := s.store.QueryRequests(f)
		if err != nil {
			return nil, err
		}
		return map[string]any{"total": total, "items": items}, nil

	case "get_system_status":
		snap := s.snap.Load()
		rng, _ := args["range"].(string)
		from, to := rangeToWindow(rng)
		hwSamples, _ := s.store.QueryHardwareSamples(from, to, 2000)
		ps := sysinfo.ComputePowerSummary(hwSamples, snap.Power)
		return map[string]any{"current": s.lastSys.Load(), "power_summary": ps}, nil

	case "get_endpoints_health":
		return map[string]any{"items": s.epHealth.list()}, nil

	case "check_endpoints_health":
		s.checkAllEndpoints(r.Context())
		return map[string]any{"items": s.epHealth.list()}, nil

	case "get_config":
		return redactSnapshotSecrets(s.snap.Load()), nil

	case "update_config":
		expVer := int64(0)
		if v, ok := args["expected_version"].(float64); ok {
			expVer = int64(v)
		}
		note, _ := args["note"].(string)
		if note == "" {
			note = "MCP agent update"
		}
		rawSnap, err := json.Marshal(args["snapshot"])
		if err != nil {
			return nil, err
		}
		var next config.Snapshot
		if err := json.Unmarshal(rawSnap, &next); err != nil {
			return nil, err
		}
		prev := s.snap.Load()
		// Never overwrite a real MCP token with the redacted placeholder or empty string.
		if next.MCP.Token == "••••••••" || strings.TrimSpace(next.MCP.Token) == "" {
			if prev.MCP.Token != "" && prev.MCP.Token != "••••••••" {
				next.MCP.Token = prev.MCP.Token
			}
		}
		prevKeys := map[string]string{}
		for _, ep := range prev.Endpoints {
			if ep.APIKeyEnc != "" {
				prevKeys[ep.ID] = ep.APIKeyEnc
			}
		}
		for i := range next.Endpoints {
			ep := &next.Endpoints[i]
			if strings.TrimSpace(ep.APIKey) != "" {
				enc, err := auth.EncryptSecret(s.keySecret, strings.TrimSpace(ep.APIKey))
				if err != nil {
					return nil, err
				}
				ep.APIKeyEnc = enc
				ep.APIKey = ""
			} else if ep.APIKeyEnc == "" {
				ep.APIKeyEnc = prevKeys[ep.ID]
			}
		}
		// Preserve MCP token if omitted
		if next.MCP.Token == "" {
			next.MCP.Token = prev.MCP.Token
		}
		if err := next.Validate(); err != nil {
			return nil, err
		}
		saved, err := s.store.SaveSnapshot(&next, expVer, "mcp-agent", note)
		if err != nil {
			return nil, err
		}
		s.snap.Store(saved)
		s.adm.Reconfigure(saved.Groups)
		s.tel.UpdateConfig(saved.Telemetry)
		s.store.AddAudit("mcp-agent", "config.update", "config", fmt.Sprintf("v%d", saved.Version), note, nil)
		return redactSnapshotSecrets(saved), nil

	case "set_alias_params":
		aliasName, _ := args["alias_name"].(string)
		params, _ := args["params"].(map[string]any)
		cur := s.snap.Load()
		raw, _ := json.Marshal(cur)
		var next config.Snapshot
		_ = json.Unmarshal(raw, &next)
		found := false
		for i := range next.Aliases {
			if next.Aliases[i].Name == aliasName {
				if next.Aliases[i].Defaults == nil {
					next.Aliases[i].Defaults = map[string]any{}
				}
				for k, v := range params {
					if v == nil {
						delete(next.Aliases[i].Defaults, k)
					} else {
						next.Aliases[i].Defaults[k] = v
					}
				}
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("alias %q not found", aliasName)
		}
		saved, err := s.store.SaveSnapshot(&next, cur.Version, "mcp-agent", "MCP update alias "+aliasName)
		if err != nil {
			return nil, err
		}
		s.snap.Store(saved)
		s.store.AddAudit("mcp-agent", "config.update", "alias", aliasName, "updated defaults via MCP", nil)
		return map[string]any{"ok": true, "version": saved.Version, "alias": aliasName}, nil

	case "list_apps":
		apps, err := s.store.ListApps()
		if err != nil {
			return nil, err
		}
		return map[string]any{"items": apps}, nil

	case "upsert_app":
		a := store.App{Enabled: true}
		if v, ok := args["id"].(string); ok {
			a.ID = v
		}
		if v, ok := args["name"].(string); ok {
			a.Name = v
		}
		if v, ok := args["enabled"].(bool); ok {
			a.Enabled = v
		}
		if arr, ok := args["allowed_models"].([]any); ok {
			for _, x := range arr {
				if sv, ok := x.(string); ok {
					a.AllowedModels = append(a.AllowedModels, sv)
				}
			}
		}
		if v, ok := args["rpm_limit"].(float64); ok {
			a.RPMLimit = int(v)
		}
		if v, ok := args["tpm_limit"].(float64); ok {
			a.TPMLimit = int(v)
		}
		if v, ok := args["daily_token_limit"].(float64); ok {
			a.DailyTokenLimit = int(v)
		}
		saved, err := s.store.UpsertApp(a)
		if err != nil {
			return nil, err
		}
		s.store.AddAudit("mcp-agent", "app.upsert", "app", saved.ID, saved.Name, nil)
		return saved, nil

	case "send_test_notification":
		nc := s.snap.Load().Notifications
		chID, _ := args["channel_id"].(string)
		if chID != "" {
			for _, ch := range nc.Channels {
				if ch.ID == chID {
					if err := s.notifier.SendSingleChannel(ch, "routeLLM MCP Test", "Triggered via MCP agent."); err != nil {
						return nil, err
					}
					return map[string]any{"ok": true}, nil
				}
			}
			return nil, fmt.Errorf("channel %q not found", chID)
		}
		errs := s.notifier.Send(nc, "", "routeLLM MCP Test", "Triggered via MCP agent.", true)
		return map[string]any{"ok": len(errs) == 0, "errors": errs}, nil

	case "list_helpers":
		snap := s.snap.Load()
		s.helpers.mu.RLock()
		defer s.helpers.mu.RUnlock()
		items := make([]map[string]any, 0, len(snap.Helpers))
		for _, h := range snap.Helpers {
			st := s.helpers.snaps[h.ID]
			gc := 0
			if st != nil {
				gc = len(st.GPUs)
			}
			items = append(items, map[string]any{
				"id": h.ID, "name": h.Name, "url": h.URL, "enabled": h.Enabled,
				"show_in_overview": h.ShowInOverview, "show_in_system": h.ShowInSystem,
				"count_power": h.CountPower, "has_api_key": h.APIKeyEnc != "",
				"up": st != nil && s.helpers.errors[h.ID] == "", "gpu_count": gc,
				"error": s.helpers.errors[h.ID], "checked_at": s.helpers.checked[h.ID],
			})
		}
		return map[string]any{"items": items}, nil

	case "upsert_helper":
		cur := s.snap.Load()
		raw, _ := json.Marshal(cur)
		var next config.Snapshot
		_ = json.Unmarshal(raw, &next)
		id, _ := args["id"].(string)
		if id == "" {
			id = randID("hlp")
		}
		hn := config.HelperNode{ID: id, Enabled: true, ShowInOverview: true, ShowInSystem: true, CountPower: true}
		// Preserve existing values if updating
		idx := -1
		for i := range next.Helpers {
			if next.Helpers[i].ID == id {
				hn = next.Helpers[i]
				idx = i
				break
			}
		}
		if v, ok := args["name"].(string); ok && v != "" {
			hn.Name = v
		}
		if v, ok := args["url"].(string); ok && v != "" {
			hn.URL = strings.TrimRight(strings.TrimSpace(v), "/")
		}
		if v, ok := args["api_key"].(string); ok && strings.TrimSpace(v) != "" {
			enc, err := auth.EncryptSecret(s.keySecret, strings.TrimSpace(v))
			if err != nil {
				return nil, err
			}
			hn.APIKeyEnc = enc
			hn.APIKey = ""
		}
		if v, ok := args["enabled"].(bool); ok {
			hn.Enabled = v
		}
		if v, ok := args["show_in_overview"].(bool); ok {
			hn.ShowInOverview = v
		}
		if v, ok := args["show_in_system"].(bool); ok {
			hn.ShowInSystem = v
		}
		if v, ok := args["count_power"].(bool); ok {
			hn.CountPower = v
		}
		if idx >= 0 {
			next.Helpers[idx] = hn
		} else {
			next.Helpers = append(next.Helpers, hn)
		}
		saved, err := s.store.SaveSnapshot(&next, cur.Version, "mcp-agent", "MCP upsert helper "+hn.Name)
		if err != nil {
			return nil, err
		}
		s.snap.Store(saved)
		go s.pollHelperNodes()
		return map[string]any{"ok": true, "id": hn.ID, "name": hn.Name, "version": saved.Version}, nil

	case "delete_helper":
		id, _ := args["id"].(string)
		cur := s.snap.Load()
		raw, _ := json.Marshal(cur)
		var next config.Snapshot
		_ = json.Unmarshal(raw, &next)
		kept := make([]config.HelperNode, 0, len(next.Helpers))
		for _, h := range next.Helpers {
			if h.ID != id {
				kept = append(kept, h)
			}
		}
		next.Helpers = kept
		saved, err := s.store.SaveSnapshot(&next, cur.Version, "mcp-agent", "MCP delete helper "+id)
		if err != nil {
			return nil, err
		}
		s.snap.Store(saved)
		return map[string]any{"ok": true, "version": saved.Version}, nil

	default:
		return s.callExtraMCPTool(r, name, args)
	}
}

func redactSnapshotSecrets(snap *config.Snapshot) *config.Snapshot {
	b, _ := json.Marshal(snap)
	var cp config.Snapshot
	_ = json.Unmarshal(b, &cp)
	for i := range cp.Endpoints {
		cp.Endpoints[i].HasAPIKey = cp.Endpoints[i].APIKeyEnc != ""
		cp.Endpoints[i].APIKey = ""
		cp.Endpoints[i].APIKeyEnc = ""
	}
	for i := range cp.Helpers {
		cp.Helpers[i].HasAPIKey = cp.Helpers[i].APIKeyEnc != ""
		cp.Helpers[i].APIKey = ""
		cp.Helpers[i].APIKeyEnc = ""
	}
	if cp.MCP.Token != "" {
		cp.MCP.Token = "••••••••"
	}
	return &cp
}

func rangeToWindow(rng string) (string, string) {
	now := time.Now().UTC()
	nowS := now.Format(time.RFC3339)
	switch rng {
	case "7d":
		return now.Add(-7 * 24 * time.Hour).Format(time.RFC3339), nowS
	case "30d":
		return now.Add(-30 * 24 * time.Hour).Format(time.RFC3339), nowS
	case "365d":
		return now.Add(-365 * 24 * time.Hour).Format(time.RFC3339), nowS
	case "all":
		return "", ""
	default:
		return now.Add(-24 * time.Hour).Format(time.RFC3339), nowS
	}
}
