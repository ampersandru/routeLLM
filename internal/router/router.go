package router

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/routellm/routellm/internal/admission"
	"github.com/routellm/routellm/internal/config"
	"github.com/routellm/routellm/internal/telemetry"
)

// CandidateEvaluation captures why a candidate was selected or rejected.
type CandidateEvaluation struct {
	AliasName   string `json:"alias_name"`
	EndpointID  string `json:"endpoint_id"`
	GroupID     string `json:"group_id"`
	Eligible    bool   `json:"eligible"`
	Reason      string `json:"reason"`
	TelemetryOK bool   `json:"telemetry_ok,omitempty"`
}

// Decision is the fully explained outcome of routing a request.
type Decision struct {
	PublicModel   string                `json:"public_model"`
	IsVirtual     bool                  `json:"is_virtual"`
	Virtual       *config.VirtualModel  `json:"-"`
	ChosenAlias   config.Alias          `json:"-"`
	ChosenModel   config.RealModel      `json:"-"`
	ChosenEP      config.Endpoint       `json:"-"`
	AliasName     string                `json:"chosen_alias"`
	EndpointID    string                `json:"chosen_endpoint"`
	GroupID       string                `json:"chosen_group"`
	UpstreamModel string                `json:"upstream_model"`
	Pinned        bool                  `json:"pinned"`
	ShouldQueue   bool                  `json:"should_queue"`
	Evaluations   []CandidateEvaluation `json:"evaluations"`
	MatchedRules    []string              `json:"matched_rules,omitempty"`
	PayloadBytes    int64                 `json:"payload_bytes"`
	EstimatedTokens int64                 `json:"estimated_tokens,omitempty"`
	HasMedia        bool                  `json:"has_media"`
	HasTools      bool                  `json:"has_tools"`
	TelemetryMode string                `json:"telemetry_mode"`
	TelemetryAge  float64               `json:"telemetry_age_sec"`
}

// RequestFacts describes observable request metadata used for routing.
type RequestFacts struct {
	Model        string
	AppName      string
	Now          time.Time // optional; defaults to time.Now()
	PayloadBytes    int64
	EstimatedTokens int64
	RequestType     string // chat | image | tools | embed | rerank | decision
	BusyGroups    map[string]bool    // optional simulator override: groups treated as busy
	ModelSpendUSD  map[string]float64 // optional current billing-cycle spend per model ID / upstream model
	OnFailure      bool               // true when evaluating failover after an upstream error / 503
	FailedGroup    string             // optional simulator override: treat this group as failed/unreachable
	FailedEndpoint string             // optional simulator override: treat this endpoint as failed/unreachable
	FailedModel    string             // optional simulator override: treat this model/alias as failed/unreachable
	HasMedia     bool
	HasTools     bool
	AllowedSet   map[string]bool // nil = allow all (e.g. simulator)
}

func isGroupBusy(adm *admission.Manager, facts RequestFacts, groupID string) bool {
	if facts.BusyGroups != nil && facts.BusyGroups[groupID] {
		return true
	}
	return adm.GroupBusy(groupID)
}

func lookupModelSpend(snap *config.Snapshot, spend map[string]float64, key string) float64 {
	if len(spend) == 0 || key == "" {
		return 0
	}
	if v, ok := spend[key]; ok {
		return v
	}
	lower := strings.ToLower(strings.TrimSpace(key))
	for k, v := range spend {
		if strings.ToLower(k) == lower {
			return v
		}
	}
	if snap != nil {
		for _, m := range snap.Models {
			if strings.EqualFold(m.ID, key) || strings.EqualFold(m.UpstreamModel, key) {
				if v, ok := spend[m.ID]; ok {
					return v
				}
				if m.UpstreamModel != "" {
					if v, ok := spend[m.UpstreamModel]; ok {
						return v
					}
				}
			}
		}
	}
	return 0
}

// HasMedia recursively inspects an OpenAI messages slice for image/video/audio blocks.
func HasMedia(v any) bool {
	switch x := v.(type) {
	case map[string]any:
		if t, ok := x["type"].(string); ok {
			switch t {
			case "image_url", "input_image", "image", "video_url", "input_audio", "audio":
				return true
			}
		}
		for _, val := range x {
			if HasMedia(val) {
				return true
			}
		}
	case []any:
		for _, item := range x {
			if HasMedia(item) {
				return true
			}
		}
	}
	return false
}

// EstimateTextTokens estimates prompt tokens (~4 chars/token) from JSON text while ignoring base64 image payloads.
func EstimateTextTokens(v any) int64 {
	var chars int64
	var walk func(any)
	walk = func(x any) {
		switch t := x.(type) {
		case string:
			if strings.HasPrefix(t, "data:image/") || strings.HasPrefix(t, "data:audio/") || strings.HasPrefix(t, "data:video/") {
				return
			}
			chars += int64(len(t))
		case map[string]any:
			for k, val := range t {
				if k == "image_url" || k == "input_image" || k == "input_audio" {
					continue
				}
				walk(val)
			}
		case []any:
			for _, item := range t {
				walk(item)
			}
		}
	}
	walk(v)
	if chars <= 0 {
		return 0
	}
	return (chars + 3) / 4
}

// HasTools reports whether the request includes a non-empty tools list.
func HasTools(body map[string]any) bool {
	if t, ok := body["tools"].([]any); ok && len(t) > 0 {
		return true
	}
	return false
}

// Plan evaluates candidate aliases for a request without mutating any slot reservation.
// The returned Decision gives the ordered eligible plan and full audit explanation.
func Plan(
	snap *config.Snapshot,
	adm *admission.Manager,
	tel *telemetry.Provider,
	facts RequestFacts,
) (*Decision, error) {
	// Permission check on the requested public model name.
	if facts.AllowedSet != nil && !facts.AllowedSet["*"] && !facts.AllowedSet[facts.Model] {
		return nil, fmt.Errorf("forbidden: model %q is not allowed for this app", facts.Model)
	}

	telMode, _, telAge, _, _ := tel.Status()
	dec := &Decision{
		PublicModel:     facts.Model,
		PayloadBytes:    facts.PayloadBytes,
		EstimatedTokens: facts.EstimatedTokens,
		HasMedia:        facts.HasMedia,
		HasTools:      facts.HasTools,
		TelemetryMode: telMode,
		TelemetryAge:  telAge,
	}

	now := facts.Now
	if now.IsZero() {
		now = time.Now()
	}
	hhmm := fmt.Sprintf("%02d:%02d", now.Hour(), now.Minute())
	wd := now.Weekday()
	isWeekend := wd == time.Saturday || wd == time.Sunday

	// Evaluate routing rules sorted by priority (lower number = higher tier / checked first).
	rules := append([]config.RoutingRule(nil), snap.Rules...)
	sort.Slice(rules, func(i, j int) bool { return rules[i].Priority < rules[j].Priority })
	skipSecondary := false
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		if r.MatchApp != "" && !strings.EqualFold(facts.AppName, r.MatchApp) {
			continue
		}
		if r.MatchModel != "" && !strings.HasPrefix(facts.Model, r.MatchModel) && facts.Model != r.MatchModel {
			continue
		}
		if r.Days != "" && r.Days != "all" {
			if r.Days == "weekdays" && isWeekend {
				continue
			} else if r.Days == "weekends" && !isWeekend {
				continue
			} else if r.Days != "weekdays" && r.Days != "weekends" {
				// Specific comma-separated days e.g. "mon,wed,fri"
				dayMap := map[time.Weekday]string{
					time.Sunday: "sun", time.Monday: "mon", time.Tuesday: "tue",
					time.Wednesday: "wed", time.Thursday: "thu", time.Friday: "fri", time.Saturday: "sat",
				}
				cur := dayMap[wd]
				matched := false
				for _, tok := range strings.Split(strings.ToLower(r.Days), ",") {
					if strings.TrimSpace(tok) == cur {
						matched = true
						break
					}
				}
				if !matched {
					continue
				}
			}
		}
		if r.TimeFrom != "" && r.TimeTo != "" {
			if r.TimeFrom <= r.TimeTo {
				if hhmm < r.TimeFrom || hhmm >= r.TimeTo {
					continue
				}
			} else { // overnight window e.g. 22:00 -> 06:00
				if hhmm < r.TimeFrom && hhmm >= r.TimeTo {
					continue
				}
			}
		}
		if r.MatchRequestType != "" {
			effType := strings.ToLower(strings.TrimSpace(facts.RequestType))
			if effType == "" {
				if facts.HasMedia {
					effType = "image"
				} else if facts.HasTools {
					effType = "tools"
				} else {
					effType = "chat"
				}
			}
			wantType := strings.ToLower(strings.TrimSpace(r.MatchRequestType))
			if wantType == "media" || wantType == "vision" {
				wantType = "image"
			}
			if effType != wantType {
				continue
			}
		}
		if r.MatchGroupBusy != "" && !isGroupBusy(adm, facts, r.MatchGroupBusy) {
			continue
		}
		if r.MatchOnFailure && !facts.OnFailure {
			continue
		}
		if r.MatchCostModel != "" && r.MatchCostUSD > 0 {
			spend := lookupModelSpend(snap, facts.ModelSpendUSD, r.MatchCostModel)
			if spend < r.MatchCostUSD {
				continue
			}
		}
		if r.HasMedia != nil && *r.HasMedia != facts.HasMedia {
			continue
		}
		if r.HasTools != nil && *r.HasTools != facts.HasTools {
			continue
		}
		if r.MinBytes > 0 && facts.PayloadBytes < r.MinBytes {
			continue
		}
		dec.MatchedRules = append(dec.MatchedRules, fmt.Sprintf("%s:%s", r.ID, r.Action))
		if r.Action == "route_alias" && r.TargetAlias != "" {
			if alias, ok := snap.FindAliasByName(r.TargetAlias); ok && alias.Enabled {
				if model, okM := snap.FindModel(alias.ModelID); okM {
					if ep, okE := snap.FindEndpoint(model.EndpointID); okE && ep.Enabled {
						dec.ChosenAlias = alias
						dec.ChosenModel = model
						dec.ChosenEP = ep
						dec.AliasName = alias.Name
						dec.EndpointID = ep.ID
						dec.GroupID = ep.GroupID
						dec.UpstreamModel = model.UpstreamModel
						dec.Pinned = true
						dec.ShouldQueue = adm.GroupBusy(ep.GroupID)
						dec.Evaluations = append(dec.Evaluations, CandidateEvaluation{
							AliasName: alias.Name, EndpointID: ep.ID, GroupID: ep.GroupID, Eligible: true, Reason: "rule:" + r.Name,
						})
						return dec, nil
					}
				}
			}
		}
		if r.Action == "route_group" && r.TargetGroup != "" {
			for _, a := range snap.Aliases {
				if !a.Enabled {
					continue
				}
				m, okM := snap.FindModel(a.ModelID)
				if !okM {
					continue
				}
				ep, okE := snap.FindEndpoint(m.EndpointID)
				if !okE || !ep.Enabled || ep.GroupID != r.TargetGroup {
					continue
				}
				dec.ChosenAlias = a
				dec.ChosenModel = m
				dec.ChosenEP = ep
				dec.AliasName = a.Name
				dec.EndpointID = ep.ID
				dec.GroupID = ep.GroupID
				dec.UpstreamModel = m.UpstreamModel
				dec.Pinned = true
				dec.ShouldQueue = adm.GroupBusy(ep.GroupID)
				dec.Evaluations = append(dec.Evaluations, CandidateEvaluation{
					AliasName: a.Name, EndpointID: ep.ID, GroupID: ep.GroupID, Eligible: true, Reason: "rule_group:" + r.Name,
				})
				return dec, nil
			}
		}
		if r.Action == "skip_secondary" || r.Action == "pin_primary" {
			skipSecondary = true
		}
	}

	// Case 1: Pinned or direct alias
	if alias, ok := snap.FindAliasByName(facts.Model); ok {
		if !alias.Enabled {
			return nil, fmt.Errorf("alias %q is disabled", alias.Name)
		}
		model, ok := snap.FindModel(alias.ModelID)
		if !ok {
			return nil, fmt.Errorf("alias %q references missing model %q", alias.Name, alias.ModelID)
		}
		ep, ok := snap.FindEndpoint(model.EndpointID)
		if !ok || !ep.Enabled {
			return nil, fmt.Errorf("endpoint for alias %q is unavailable", alias.Name)
		}
		dec.ChosenAlias = alias
		dec.ChosenModel = model
		dec.ChosenEP = ep
		dec.AliasName = alias.Name
		dec.EndpointID = ep.ID
		dec.GroupID = ep.GroupID
		dec.UpstreamModel = model.UpstreamModel
		dec.Pinned = true
		dec.ShouldQueue = isGroupBusy(adm, facts, ep.GroupID)
		reason := "pinned_alias"
		if dec.ShouldQueue {
			reason = "pinned_alias_queued"
		}
		dec.Evaluations = []CandidateEvaluation{{
			AliasName: alias.Name, EndpointID: ep.ID, GroupID: ep.GroupID, Eligible: true, Reason: reason,
		}}
		return dec, nil
	}

	// Case 2: Virtual model (e.g. LLM:thinking-tools)
	virt, ok := snap.FindVirtualByName(facts.Model)
	if !ok {
		return nil, fmt.Errorf("unknown model %q", facts.Model)
	}
	if !virt.Enabled {
		return nil, fmt.Errorf("virtual model %q is disabled", virt.Name)
	}
	dec.IsVirtual = true
	dec.Virtual = &virt

	type resolvedCand struct {
		alias config.Alias
		model config.RealModel
		ep    config.Endpoint
	}
	var eligible []resolvedCand

	for idx, candName := range virt.Candidates {
		alias, ok := snap.FindAliasByName(candName)
		var model config.RealModel
		if !ok {
			// Allow virtual models to point directly at an Endpoint Model ID or upstream model name.
			var foundModel bool
			if m, okM := snap.FindModel(candName); okM {
				model = m
				foundModel = true
			} else {
				for _, m := range snap.Models {
					if strings.EqualFold(m.UpstreamModel, candName) {
						model = m
						foundModel = true
						break
					}
				}
			}
			if !foundModel {
				dec.Evaluations = append(dec.Evaluations, CandidateEvaluation{
					AliasName: candName, Eligible: false, Reason: "alias_missing_or_disabled",
				})
				continue
			}
			alias = config.Alias{
				ID:              "direct:" + model.ID,
				Name:            model.ID,
				ModelID:         model.ID,
				MaxOutputTokens: model.MaxOutputTokens,
				Enabled:         true,
			}
		} else {
			if !alias.Enabled {
				dec.Evaluations = append(dec.Evaluations, CandidateEvaluation{
					AliasName: candName, Eligible: false, Reason: "alias_missing_or_disabled",
				})
				continue
			}
			var okM bool
			model, okM = snap.FindModel(alias.ModelID)
			if !okM {
				dec.Evaluations = append(dec.Evaluations, CandidateEvaluation{
					AliasName: candName, Eligible: false, Reason: "model_missing",
				})
				continue
			}
		}
		ep, ok := snap.FindEndpoint(model.EndpointID)
		if !ok || !ep.Enabled {
			dec.Evaluations = append(dec.Evaluations, CandidateEvaluation{
				AliasName: candName, EndpointID: model.EndpointID, Eligible: false, Reason: "endpoint_disabled",
			})
			continue
		}

		if facts.FailedEndpoint != "" && strings.EqualFold(ep.ID, facts.FailedEndpoint) {
			dec.Evaluations = append(dec.Evaluations, CandidateEvaluation{
				AliasName: candName, EndpointID: ep.ID, GroupID: ep.GroupID, Eligible: false, Reason: "endpoint_failed_simulated",
			})
			continue
		}
		if facts.FailedGroup != "" && strings.EqualFold(ep.GroupID, facts.FailedGroup) {
			dec.Evaluations = append(dec.Evaluations, CandidateEvaluation{
				AliasName: candName, EndpointID: ep.ID, GroupID: ep.GroupID, Eligible: false, Reason: "group_failed_simulated",
			})
			continue
		}
		if facts.FailedModel != "" && (strings.EqualFold(candName, facts.FailedModel) || strings.EqualFold(model.ID, facts.FailedModel) || strings.EqualFold(model.UpstreamModel, facts.FailedModel)) {
			dec.Evaluations = append(dec.Evaluations, CandidateEvaluation{
				AliasName: candName, EndpointID: ep.ID, GroupID: ep.GroupID, Eligible: false, Reason: "model_failed_simulated",
			})
			continue
		}

		// Capability checks
		if facts.HasMedia && !model.Capabilities.Vision {
			dec.Evaluations = append(dec.Evaluations, CandidateEvaluation{
				AliasName: candName, EndpointID: ep.ID, GroupID: ep.GroupID, Eligible: false, Reason: "no_vision_capability",
			})
			continue
		}
		if facts.HasTools && !model.Capabilities.Tools {
			dec.Evaluations = append(dec.Evaluations, CandidateEvaluation{
				AliasName: candName, EndpointID: ep.ID, GroupID: ep.GroupID, Eligible: false, Reason: "no_tools_capability",
			})
			continue
		}

		// Secondary-specific constraints (bytes cutoff + VRAM wake guard)
		if idx > 0 {
			if skipSecondary {
				dec.Evaluations = append(dec.Evaluations, CandidateEvaluation{
					AliasName: candName, EndpointID: ep.ID, GroupID: ep.GroupID, Eligible: false, Reason: "rule_skip_secondary",
				})
				continue
			}
			if virt.AutoMaxBytes > 0 && facts.PayloadBytes > virt.AutoMaxBytes {
				dec.Evaluations = append(dec.Evaluations, CandidateEvaluation{
					AliasName: candName, EndpointID: ep.ID, GroupID: ep.GroupID, Eligible: false,
					Reason: fmt.Sprintf("bytes_exceeded_%d_gt_%d", facts.PayloadBytes, virt.AutoMaxBytes),
				})
				continue
			}
			if virt.AutoMaxTokens > 0 && facts.EstimatedTokens > virt.AutoMaxTokens {
				dec.Evaluations = append(dec.Evaluations, CandidateEvaluation{
					AliasName: candName, EndpointID: ep.ID, GroupID: ep.GroupID, Eligible: false,
					Reason: fmt.Sprintf("est_tokens_exceeded_%d_gt_%d", facts.EstimatedTokens, virt.AutoMaxTokens),
				})
				continue
			}
			if ep.RequireVRAMToWake {
				okVRAM, vramReason := tel.CanWakeSecondary(ep.MinFreeVRAMMiB)
				// When telemetry is disabled, allow secondary ONLY if operator has disabled telemetry guard
				// OR when simulating/testing with explicit mock/http readings.
				// Per brief: unavailable/stale/insufficient VRAM skips secondary and queues primary.
				if !okVRAM {
					dec.Evaluations = append(dec.Evaluations, CandidateEvaluation{
						AliasName: candName, EndpointID: ep.ID, GroupID: ep.GroupID, Eligible: false,
						Reason: vramReason, TelemetryOK: false,
					})
					continue
				}
			}
		}

		busy := isGroupBusy(adm, facts, ep.GroupID)
		reason := "available"
		if busy {
			reason = "busy_or_circuit_open"
		}
		dec.Evaluations = append(dec.Evaluations, CandidateEvaluation{
			AliasName: candName, EndpointID: ep.ID, GroupID: ep.GroupID, Eligible: !busy, Reason: reason, TelemetryOK: true,
		})
		eligible = append(eligible, resolvedCand{alias: alias, model: model, ep: ep})
	}

	if len(eligible) == 0 {
		return nil, fmt.Errorf("no eligible backend candidates for virtual model %q", virt.Name)
	}

	// Pick first immediately available eligible candidate.
	chosen := eligible[0]
	foundIdle := false
	for _, c := range eligible {
		if !isGroupBusy(adm, facts, c.ep.GroupID) {
			chosen = c
			foundIdle = true
			break
		}
	}

	dec.ChosenAlias = chosen.alias
	dec.ChosenModel = chosen.model
	dec.ChosenEP = chosen.ep
	dec.AliasName = chosen.alias.Name
	dec.EndpointID = chosen.ep.ID
	dec.GroupID = chosen.ep.GroupID
	dec.UpstreamModel = chosen.model.UpstreamModel
	dec.ShouldQueue = !foundIdle
	return dec, nil
}
