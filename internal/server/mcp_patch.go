package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/routellm/routellm/internal/auth"
	"github.com/routellm/routellm/internal/config"
)

func allMCPToolDefs() []map[string]any {
	return append(mcpToolDefs(), extraMCPToolDefs()...)
}

func extraMCPToolDefs() []map[string]any {
	return []map[string]any{
		{
			"name":        "get_config_summary",
			"description": "Fast, compact summary of active routeLLM config (version, groups, endpoints, models, aliases, virtual models, and routing rules with exact fields). ALWAYS prefer this over get_config before targeted edits.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "upsert_rule",
			"description": "Create or update a single routing rule without resending the whole config. Supports exact time windows (time_from / time_to in 24h HH:MM, e.g. '16:30' and '21:00'), days ('all'|'weekdays'|'weekends'|'mon,wed,fri'), app, model prefix, request_type, busy group, failure failover, and billing-cycle cost threshold.",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"id", "name", "action"},
				"properties": map[string]any{
					"id":                 map[string]any{"type": "string", "description": "Unique rule ID, e.g. rule-frigate-evening."},
					"name":               map[string]any{"type": "string", "description": "Display name."},
					"priority":           map[string]any{"type": "integer", "description": "Lower runs first (default 10)."},
					"enabled":            map[string]any{"type": "boolean", "description": "Default true."},
					"match_app":          map[string]any{"type": "string", "description": "Exact app name (case-insensitive), e.g. Frigate."},
					"match_model":        map[string]any{"type": "string", "description": "Optional model name or prefix, e.g. LLM:."},
					"time_from":          map[string]any{"type": "string", "description": "Start time 24h HH:MM, e.g. 16:30."},
					"time_to":            map[string]any{"type": "string", "description": "End time 24h HH:MM, e.g. 21:00."},
					"days":               map[string]any{"type": "string", "description": "all | weekdays | weekends | csv like mon,tue,fri."},
					"match_request_type": map[string]any{"type": "string", "description": "chat | image | tools | embed | rerank | decision."},
					"match_group_busy":   map[string]any{"type": "string", "description": "Group ID that must be busy."},
					"match_on_failure":   map[string]any{"type": "boolean", "description": "Match during failover / 503."},
					"match_cost_model":   map[string]any{"type": "string", "description": "Model ID or upstream model name for billing-cycle cost rule."},
					"match_cost_usd":     map[string]any{"type": "number", "description": "USD threshold (>=)."},
					"min_bytes":          map[string]any{"type": "integer", "description": "Minimum payload size in bytes."},
					"action":             map[string]any{"type": "string", "description": "prefer_primary | prefer_secondary | pin_primary | pin_secondary | skip_secondary | route_alias | route_group."},
					"target_alias":       map[string]any{"type": "string", "description": "Alias name when action=route_alias."},
					"target_group":       map[string]any{"type": "string", "description": "Group ID when action=route_group (e.g. rtx5060Ti)."},
					"description":        map[string]any{"type": "string"},
				},
			},
		},
		{
			"name":        "delete_rule",
			"description": "Delete a routing rule by ID.",
			"inputSchema": map[string]any{
				"type":       "object",
				"required":   []string{"id"},
				"properties": map[string]any{"id": map[string]any{"type": "string"}},
			},
		},
		{
			"name":        "upsert_alias",
			"description": "Create or update a single alias without sending the full config.",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"name"},
				"properties": map[string]any{
					"id":                map[string]any{"type": "string"},
					"name":              map[string]any{"type": "string"},
					"model_id":          map[string]any{"type": "string"},
					"description":       map[string]any{"type": "string"},
					"enabled":           map[string]any{"type": "boolean"},
					"max_input_tokens":  map[string]any{"type": "integer"},
					"max_output_tokens": map[string]any{"type": "integer"},
					"defaults":          map[string]any{"type": "object"},
				},
			},
		},
		{
			"name":        "upsert_virtual_model",
			"description": "Create or update a single virtual model (e.g. LLM:thinking-tools) without sending the full config.",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"name"},
				"properties": map[string]any{
					"id":             map[string]any{"type": "string"},
					"name":           map[string]any{"type": "string"},
					"description":    map[string]any{"type": "string"},
					"candidates":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"enabled":         map[string]any{"type": "boolean"},
					"auto_max_bytes":  map[string]any{"type": "integer"},
					"auto_max_tokens": map[string]any{"type": "integer"},
				},
			},
		},
		{
			"name":        "upsert_endpoint",
			"description": "Create or update a single endpoint (preserves existing encrypted API key if omitted).",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"id", "base_url", "group_id"},
				"properties": map[string]any{
					"id":       map[string]any{"type": "string"},
					"name":     map[string]any{"type": "string"},
					"base_url": map[string]any{"type": "string"},
					"api_key":  map[string]any{"type": "string"},
					"adapter":  map[string]any{"type": "string", "description": "openai | embedding | rerank | passthrough"},
					"group_id": map[string]any{"type": "string"},
					"enabled":  map[string]any{"type": "boolean"},
				},
			},
		},
		{
			"name":        "upsert_model",
			"description": "Create or update a single real model without sending the full config.",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"id", "endpoint_id", "upstream_model"},
				"properties": map[string]any{
					"id":                    map[string]any{"type": "string"},
					"endpoint_id":           map[string]any{"type": "string"},
					"upstream_model":        map[string]any{"type": "string"},
					"display_name":          map[string]any{"type": "string"},
					"context_window":        map[string]any{"type": "integer"},
					"max_output_tokens":     map[string]any{"type": "integer"},
					"price_in_per_mtok":     map[string]any{"type": "number"},
					"price_out_per_mtok":    map[string]any{"type": "number"},
					"billing_cycle_enabled": map[string]any{"type": "boolean"},
					"billing_cycle_day":     map[string]any{"type": "integer"},
					"billing_reset_date":    map[string]any{"type": "string"},
				},
			},
		},
		{
			"name":        "upsert_group",
			"description": "Create or update a single concurrency group without sending the full config.",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"id"},
				"properties": map[string]any{
					"id":                     map[string]any{"type": "string"},
					"name":                   map[string]any{"type": "string"},
					"capacity":               map[string]any{"type": "integer"},
					"max_queue_global":       map[string]any{"type": "integer"},
					"max_queue_per_app":      map[string]any{"type": "integer"},
					"circuit_fail_threshold": map[string]any{"type": "integer"},
					"circuit_cooldown_sec":   map[string]any{"type": "integer"},
				},
			},
		},
	}
}

func (s *Server) cloneCurrentSnapshot() (*config.Snapshot, config.Snapshot) {
	cur := s.snap.Load()
	raw, _ := json.Marshal(cur)
	var next config.Snapshot
	_ = json.Unmarshal(raw, &next)
	return cur, next
}

func (s *Server) savePatchedSnapshot(next *config.Snapshot, expectedVer int64, actor, note string) (*config.Snapshot, error) {
	saved, err := s.store.SaveSnapshot(next, expectedVer, actor, note)
	if err != nil {
		return nil, err
	}
	s.snap.Store(saved)
	s.adm.Reconfigure(saved.Groups)
	s.tel.UpdateConfig(saved.Telemetry)
	return saved, nil
}

func (s *Server) callExtraMCPTool(r *http.Request, name string, args map[string]any) (any, error) {
	switch name {
	case "get_config_summary":
		cur := s.snap.Load()
		groups := make([]map[string]any, 0, len(cur.Groups))
		for _, g := range cur.Groups {
			groups = append(groups, map[string]any{"id": g.ID, "name": g.Name, "capacity": g.Capacity})
		}
		eps := make([]map[string]any, 0, len(cur.Endpoints))
		for _, e := range cur.Endpoints {
			eps = append(eps, map[string]any{"id": e.ID, "name": e.Name, "group_id": e.GroupID, "adapter": e.Adapter, "enabled": e.Enabled})
		}
		mods := make([]map[string]any, 0, len(cur.Models))
		for _, m := range cur.Models {
			mods = append(mods, map[string]any{
				"id": m.ID, "endpoint_id": m.EndpointID, "upstream_model": m.UpstreamModel,
				"price_in_per_mtok": m.PriceInPerMTok, "price_out_per_mtok": m.PriceOutPerMTok,
				"billing_cycle_enabled": m.BillingCycleEnabled,
			})
		}
		aliases := make([]map[string]any, 0, len(cur.Aliases))
		for _, a := range cur.Aliases {
			aliases = append(aliases, map[string]any{"id": a.ID, "name": a.Name, "model_id": a.ModelID, "enabled": a.Enabled})
		}
		virts := make([]map[string]any, 0, len(cur.Virtuals))
		for _, v := range cur.Virtuals {
			virts = append(virts, map[string]any{"id": v.ID, "name": v.Name, "candidates": v.Candidates, "enabled": v.Enabled})
		}
		return map[string]any{
			"version":       cur.Version,
			"groups":        groups,
			"endpoints":     eps,
			"models":        mods,
			"aliases":       aliases,
			"virtual_models": virts,
			"routing_rules": cur.Rules,
		}, nil

	case "upsert_rule":
		cur, next := s.cloneCurrentSnapshot()
		id, _ := args["id"].(string)
		id = strings.TrimSpace(id)
		if id == "" {
			return nil, fmt.Errorf("id is required")
		}
		idx := -1
		var rule config.RoutingRule
		for i, rr := range next.Rules {
			if rr.ID == id {
				idx = i
				rule = rr
				break
			}
		}
		if idx < 0 {
			rule = config.RoutingRule{ID: id, Priority: 10, Enabled: true}
		}
		if v, ok := args["name"].(string); ok && v != "" {
			rule.Name = v
		}
		if v, ok := args["priority"].(float64); ok {
			rule.Priority = int(v)
		}
		if v, ok := args["enabled"].(bool); ok {
			rule.Enabled = v
		}
		if v, ok := args["match_app"].(string); ok {
			rule.MatchApp = v
		}
		if v, ok := args["match_model"].(string); ok {
			rule.MatchModel = v
		}
		if v, ok := args["time_from"].(string); ok {
			rule.TimeFrom = v
		}
		if v, ok := args["time_to"].(string); ok {
			rule.TimeTo = v
		}
		if v, ok := args["days"].(string); ok {
			rule.Days = v
		}
		if v, ok := args["match_request_type"].(string); ok {
			rule.MatchRequestType = v
		}
		if v, ok := args["match_group_busy"].(string); ok {
			rule.MatchGroupBusy = v
		}
		if v, ok := args["match_on_failure"].(bool); ok {
			rule.MatchOnFailure = v
		}
		if v, ok := args["match_cost_model"].(string); ok {
			rule.MatchCostModel = v
		}
		if v, ok := args["match_cost_usd"].(float64); ok {
			rule.MatchCostUSD = v
		}
		if v, ok := args["min_bytes"].(float64); ok {
			rule.MinBytes = int64(v)
		}
		if v, ok := args["action"].(string); ok && v != "" {
			rule.Action = v
		}
		if v, ok := args["target_alias"].(string); ok {
			rule.TargetAlias = v
		}
		if v, ok := args["target_group"].(string); ok {
			rule.TargetGroup = v
		}
		if v, ok := args["description"].(string); ok {
			rule.Description = v
		}
		if idx >= 0 {
			next.Rules[idx] = rule
		} else {
			next.Rules = append(next.Rules, rule)
		}
		saved, err := s.savePatchedSnapshot(&next, cur.Version, "mcp-agent", "upsert rule "+rule.ID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "rule": rule, "version": saved.Version}, nil

	case "delete_rule":
		cur, next := s.cloneCurrentSnapshot()
		id, _ := args["id"].(string)
		kept := make([]config.RoutingRule, 0, len(next.Rules))
		for _, rr := range next.Rules {
			if rr.ID != id {
				kept = append(kept, rr)
			}
		}
		next.Rules = kept
		saved, err := s.savePatchedSnapshot(&next, cur.Version, "mcp-agent", "delete rule "+id)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "deleted": id, "version": saved.Version}, nil

	case "upsert_alias":
		cur, next := s.cloneCurrentSnapshot()
		aliasName, _ := args["name"].(string)
		aliasName = strings.TrimSpace(aliasName)
		if aliasName == "" {
			return nil, fmt.Errorf("name is required")
		}
		idx := -1
		var al config.Alias
		for i, a := range next.Aliases {
			if a.Name == aliasName {
				idx = i
				al = a
				break
			}
		}
		if idx < 0 {
			al = config.Alias{ID: "al-" + strings.ToLower(strings.ReplaceAll(aliasName, ":", "-")), Name: aliasName, Enabled: true}
		}
		if v, ok := args["id"].(string); ok && v != "" {
			al.ID = v
		}
		if v, ok := args["model_id"].(string); ok && v != "" {
			al.ModelID = v
		}
		if v, ok := args["description"].(string); ok {
			al.Description = v
		}
		if v, ok := args["enabled"].(bool); ok {
			al.Enabled = v
		}
		if v, ok := args["max_input_tokens"].(float64); ok {
			al.MaxInputTokens = int(v)
		}
		if v, ok := args["max_output_tokens"].(float64); ok {
			al.MaxOutputTokens = int(v)
		}
		if d, ok := args["defaults"].(map[string]any); ok {
			if al.Defaults == nil {
				al.Defaults = map[string]any{}
			}
			for k, v := range d {
				al.Defaults[k] = v
			}
		}
		if idx >= 0 {
			next.Aliases[idx] = al
		} else {
			next.Aliases = append(next.Aliases, al)
		}
		saved, err := s.savePatchedSnapshot(&next, cur.Version, "mcp-agent", "upsert alias "+al.Name)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "alias": al, "version": saved.Version}, nil

	case "upsert_virtual_model":
		cur, next := s.cloneCurrentSnapshot()
		vName, _ := args["name"].(string)
		vName = strings.TrimSpace(vName)
		if vName == "" {
			return nil, fmt.Errorf("name is required")
		}
		idx := -1
		var vm config.VirtualModel
		for i, v := range next.Virtuals {
			if v.Name == vName {
				idx = i
				vm = v
				break
			}
		}
		if idx < 0 {
			vm = config.VirtualModel{ID: "vm-" + strings.ToLower(strings.ReplaceAll(vName, ":", "-")), Name: vName, Enabled: true}
		}
		if v, ok := args["id"].(string); ok && v != "" {
			vm.ID = v
		}
		if v, ok := args["description"].(string); ok {
			vm.Description = v
		}
		if v, ok := args["enabled"].(bool); ok {
			vm.Enabled = v
		}
		if v, ok := args["auto_max_bytes"].(float64); ok {
			vm.AutoMaxBytes = int64(v)
		}
		if v, ok := args["auto_max_tokens"].(float64); ok {
			vm.AutoMaxTokens = int64(v)
		}
		if cs, ok := args["candidates"].([]any); ok {
			list := make([]string, 0, len(cs))
			for _, c := range cs {
				if s, ok := c.(string); ok && s != "" {
					list = append(list, s)
				}
			}
			vm.Candidates = list
		}
		if idx >= 0 {
			next.Virtuals[idx] = vm
		} else {
			next.Virtuals = append(next.Virtuals, vm)
		}
		saved, err := s.savePatchedSnapshot(&next, cur.Version, "mcp-agent", "upsert virtual "+vm.Name)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "virtual_model": vm, "version": saved.Version}, nil

	case "upsert_endpoint":
		cur, next := s.cloneCurrentSnapshot()
		id, _ := args["id"].(string)
		id = strings.TrimSpace(id)
		if id == "" {
			return nil, fmt.Errorf("id is required")
		}
		idx := -1
		var ep config.Endpoint
		for i, e := range next.Endpoints {
			if e.ID == id {
				idx = i
				ep = e
				break
			}
		}
		if idx < 0 {
			ep = config.Endpoint{ID: id, Name: id, Adapter: "openai", Enabled: true}
		}
		if v, ok := args["name"].(string); ok && v != "" {
			ep.Name = v
		}
		if v, ok := args["base_url"].(string); ok && v != "" {
			ep.BaseURL = v
		}
		if v, ok := args["adapter"].(string); ok && v != "" {
			ep.Adapter = v
		}
		if v, ok := args["group_id"].(string); ok && v != "" {
			ep.GroupID = v
		}
		if v, ok := args["enabled"].(bool); ok {
			ep.Enabled = v
		}
		if k, ok := args["api_key"].(string); ok && k != "" {
			enc, err := auth.EncryptSecret(s.keySecret, k)
			if err != nil {
				return nil, err
			}
			ep.APIKeyEnc = enc
		}
		if idx >= 0 {
			next.Endpoints[idx] = ep
		} else {
			next.Endpoints = append(next.Endpoints, ep)
		}
		saved, err := s.savePatchedSnapshot(&next, cur.Version, "mcp-agent", "upsert endpoint "+ep.ID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "id": ep.ID, "version": saved.Version}, nil

	case "upsert_model":
		cur, next := s.cloneCurrentSnapshot()
		id, _ := args["id"].(string)
		id = strings.TrimSpace(id)
		if id == "" {
			return nil, fmt.Errorf("id is required")
		}
		idx := -1
		var m config.RealModel
		for i, x := range next.Models {
			if x.ID == id {
				idx = i
				m = x
				break
			}
		}
		if idx < 0 {
			m = config.RealModel{ID: id, ContextWindow: 262144, MaxOutputTokens: 32768}
		}
		if v, ok := args["endpoint_id"].(string); ok && v != "" {
			m.EndpointID = v
		}
		if v, ok := args["upstream_model"].(string); ok && v != "" {
			m.UpstreamModel = v
		}
		if v, ok := args["display_name"].(string); ok {
			m.DisplayName = v
		}
		if v, ok := args["context_window"].(float64); ok {
			m.ContextWindow = int(v)
		}
		if v, ok := args["max_output_tokens"].(float64); ok {
			m.MaxOutputTokens = int(v)
		}
		if v, ok := args["price_in_per_mtok"].(float64); ok {
			m.PriceInPerMTok = v
		}
		if v, ok := args["price_out_per_mtok"].(float64); ok {
			m.PriceOutPerMTok = v
		}
		if v, ok := args["billing_cycle_enabled"].(bool); ok {
			m.BillingCycleEnabled = v
		}
		if v, ok := args["billing_cycle_day"].(float64); ok {
			m.BillingCycleDay = int(v)
		}
		if v, ok := args["billing_reset_date"].(string); ok {
			m.BillingResetDate = v
		}
		if idx >= 0 {
			next.Models[idx] = m
		} else {
			next.Models = append(next.Models, m)
		}
		saved, err := s.savePatchedSnapshot(&next, cur.Version, "mcp-agent", "upsert model "+m.ID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "id": m.ID, "version": saved.Version}, nil

	case "upsert_group":
		cur, next := s.cloneCurrentSnapshot()
		id, _ := args["id"].(string)
		id = strings.TrimSpace(id)
		if id == "" {
			return nil, fmt.Errorf("id is required")
		}
		idx := -1
		var g config.GroupConfig
		for i, x := range next.Groups {
			if x.ID == id {
				idx = i
				g = x
				break
			}
		}
		if idx < 0 {
			g = config.GroupConfig{ID: id, Name: id, Capacity: 1, MaxQueueGlobal: 32, MaxQueuePerApp: 16, CircuitFailThresh: 3, CircuitCooldownSec: 20}
		}
		if v, ok := args["name"].(string); ok && v != "" {
			g.Name = v
		}
		if v, ok := args["capacity"].(float64); ok {
			g.Capacity = int(v)
		}
		if v, ok := args["max_queue_global"].(float64); ok {
			g.MaxQueueGlobal = int(v)
		}
		if v, ok := args["max_queue_per_app"].(float64); ok {
			g.MaxQueuePerApp = int(v)
		}
		if v, ok := args["circuit_fail_threshold"].(float64); ok {
			g.CircuitFailThresh = int(v)
		}
		if v, ok := args["circuit_cooldown_sec"].(float64); ok {
			g.CircuitCooldownSec = int(v)
		}
		if idx >= 0 {
			next.Groups[idx] = g
		} else {
			next.Groups = append(next.Groups, g)
		}
		saved, err := s.savePatchedSnapshot(&next, cur.Version, "mcp-agent", "upsert group "+g.ID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "id": g.ID, "version": saved.Version}, nil

	default:
		return nil, fmt.Errorf("unknown tool %q", name)
	}
}
