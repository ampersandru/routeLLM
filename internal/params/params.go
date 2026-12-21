package params

import (
	"fmt"
	"maps"
	"math"
	"strings"

	"github.com/routellm/routellm/internal/config"
)

// SwiftBudgets matches the verified budgets from references/router.py.
var SwiftBudgets = map[string]int{
	"thinking":        8192,
	"thinking-quick":  2048,
	"thinking-tools":  4096,
	"thinking-coding": 8192,
}

// PrivateFields are internal router markers never forwarded to any upstream backend.
var PrivateFields = []string{
	"local_router_profile",
}

// StrataOnlyFields are Strata-specific extensions stripped on Basalt (including auto overflow).
var StrataOnlyFields = []string{
	"experimental_speed_projection",
}

// Preview describes the effective parameters and provenance for a candidate backend.
type Preview struct {
	AliasName    string            `json:"alias_name"`
	Adapter      string            `json:"adapter"`
	Model        string            `json:"upstream_model"`
	Effective    map[string]any    `json:"effective"`
	Sources      map[string]string `json:"sources"`
	Removed      []string          `json:"removed,omitempty"`
	Locked       []string          `json:"locked,omitempty"`
	ThinkingMode string            `json:"thinking_mode"`
}

// ValidationError represents a 400 Bad Request caused by conflicting/invalid client params.
type ValidationError struct {
	Message string
}

func (e *ValidationError) Error() string { return e.Message }

// Transform applies deterministic precedence:
//  1. deployment (RealModel) defaults
//  2. candidate alias defaults
//  3. virtual model defaults (backend-neutral)
//  4. permitted client overrides
//  5. alias forced values & backend-specific reasoning adapter
func Transform(
	clientBody map[string]any,
	virtual *config.VirtualModel,
	alias config.Alias,
	model config.RealModel,
	ep config.Endpoint,
) (map[string]any, Preview, error) {
	out := map[string]any{}
	sources := map[string]string{}
	removed := []string{}

	// Check conflicting client token caps BEFORE merging.
	clientMaxTok, hasMaxTok := toInt(clientBody["max_tokens"])
	clientMaxComp, hasMaxComp := toInt(clientBody["max_completion_tokens"])
	if hasMaxTok && hasMaxComp && clientMaxTok != clientMaxComp {
		return nil, Preview{}, &ValidationError{
			Message: fmt.Sprintf("conflicting max_tokens (%d) and max_completion_tokens (%d); supply only one or equal values", clientMaxTok, clientMaxComp),
		}
	}

	// Capture private profile marker from client if present, then strip.
	profile := alias.SwiftProfile
	if rawProf, ok := clientBody["local_router_profile"].(string); ok && profile == "" && rawProf != "" {
		profile = rawProf
	}

	// 1. RealModel defaults
	deepMerge(out, model.Defaults, sources, "model_default")
	// 2. Alias defaults
	deepMerge(out, alias.Defaults, sources, "alias_default")
	// 2b. Alias additional_params when mode is "defaults" (or unset)
	if alias.AdditionalParamsMode != "override" && len(alias.AdditionalParams) > 0 {
		deepMerge(out, alias.AdditionalParams, sources, "alias_additional_default")
	}
	// 3. Virtual model defaults
	if virtual != nil {
		deepMerge(out, virtual.Defaults, sources, "virtual_default")
	}

	// Build locked & allowed sets
	locked := map[string]bool{}
	for _, f := range alias.LockedFields {
		locked[f] = true
	}
	allowed := map[string]bool{}
	if len(alias.AllowedOverrides) > 0 {
		for _, f := range alias.AllowedOverrides {
			allowed[f] = true
		}
	}

	// 4. Client overrides
	for k, v := range clientBody {
		if isPrivateField(k) {
			removed = append(removed, k)
			continue
		}
		if locked[k] {
			continue
		}
		if len(allowed) > 0 && !isAlwaysAllowedClientField(k) && !allowed[k] {
			continue
		}
		if k == "chat_template_kwargs" {
			if existing, ok := out[k].(map[string]any); ok {
				if incoming, ok2 := v.(map[string]any); ok2 {
					merged := cloneMap(existing)
					deepMerge(merged, incoming, nil, "")
					out[k] = merged
					sources[k] = "client_merged"
					continue
				}
			}
		}
		if incomingMap, ok := v.(map[string]any); ok {
			if existingMap, ok2 := out[k].(map[string]any); ok2 {
				merged := cloneMap(existingMap)
				deepMerge(merged, incomingMap, nil, "")
				out[k] = merged
				sources[k] = "client_merged"
				continue
			}
		}
		out[k] = cloneValue(v)
		sources[k] = "client"
	}

	// 4b. Alias additional_params when mode is "override" (alias values win, deep-merged)
	if alias.AdditionalParamsMode == "override" && len(alias.AdditionalParams) > 0 {
		deepMerge(out, alias.AdditionalParams, sources, "alias_additional_override")
	}

	// 5. Forced values
	deepMerge(out, alias.Forced, sources, "alias_forced")

	// Normalize max_tokens vs max_completion_tokens cleanly.
	if hasMaxComp || hasMaxTok {
		capVal := clientMaxComp
		capSrc := "client:max_completion_tokens"
		if !hasMaxComp {
			capVal = clientMaxTok
			capSrc = "client:max_tokens"
		}
		if capVal < 0 {
			return nil, Preview{}, &ValidationError{Message: "max token limit must be non-negative"}
		}
		if !locked["max_tokens"] && !locked["max_completion_tokens"] {
			delete(out, "max_completion_tokens")
			out["max_tokens"] = capVal
			sources["max_tokens"] = capSrc
		}
	} else {
		// No explicit client cap: normalize if virtual/alias set max_completion_tokens.
		if _, ok := out["max_completion_tokens"]; ok {
			delete(out, "max_tokens")
		}
	}

	// Always remove private fields from output.
	for _, pf := range PrivateFields {
		if _, exists := out[pf]; exists {
			delete(out, pf)
			removed = append(removed, pf)
		}
	}

	// Set exact upstream model ID.
	out["model"] = model.UpstreamModel
	sources["model"] = "upstream_model"

	thinkingMode := "default"
	switch ep.Adapter {
	case "basalt":
		var err error
		thinkingMode, removed, err = applySwiftAdapter(out, clientBody, profile, sources, removed)
		if err != nil {
			return nil, Preview{}, err
		}
	default:
		// Strata & generic OpenAI: keep profile intact; inspect thinking state for preview.
		if isExplicitThinkingOff(out) {
			thinkingMode = "off"
		} else if eff, ok := out["reasoning_effort"].(string); ok && eff != "" {
			thinkingMode = eff
		}
	}

	// Enforce alias output ceiling if configured and explicit cap exceeds it.
	maxOut := alias.MaxOutputTokens
	if maxOut <= 0 {
		maxOut = model.MaxOutputTokens
	}
	if maxOut > 0 {
		if v, ok := toInt(out["max_tokens"]); ok && v > maxOut {
			out["max_tokens"] = maxOut
			sources["max_tokens"] = "alias_output_cap"
		}
	}

	prev := Preview{
		AliasName:    alias.Name,
		Adapter:      ep.Adapter,
		Model:        model.UpstreamModel,
		Effective:    out,
		Sources:      sources,
		Removed:      dedupStrings(removed),
		Locked:       alias.LockedFields,
		ThinkingMode: thinkingMode,
	}
	return out, prev, nil
}

// applySwiftAdapter translates reasoning parameters for Basalt/Swift ONLY,
// matching references/router.py while adding contradictory-field validation.
func applySwiftAdapter(out, clientBody map[string]any, profile string, sources map[string]string, removed []string) (string, []string, error) {
	// Remove Strata-only parameters (e.g. ESP) when routed to Basalt.
	for _, sf := range StrataOnlyFields {
		if _, exists := out[sf]; exists {
			delete(out, sf)
			removed = append(removed, sf)
		}
	}

	// Extract template kwargs then strip chat_template_kwargs (Basalt does not use it).
	var template map[string]any
	if raw, ok := out["chat_template_kwargs"].(map[string]any); ok {
		template = raw
		delete(out, "chat_template_kwargs")
		removed = append(removed, "chat_template_kwargs")
	}

	// Check explicit client contradiction: enable_thinking=false with explicit non-none reasoning_effort.
	if clientBody != nil {
		if ce, hasCE := clientBody["reasoning_effort"].(string); hasCE && ce != "" && ce != "none" {
			if et, hasET := clientBody["enable_thinking"].(bool); hasET && !et {
				return "", removed, &ValidationError{
					Message: fmt.Sprintf("contradictory client parameters: reasoning_effort=%q and enable_thinking=false", ce),
				}
			}
		}
	}

	effort := ""
	if template != nil {
		if te, ok := template["reasoning_effort"].(string); ok && te != "" {
			effort = te
		}
	}
	if effort == "" {
		if oe, ok := out["reasoning_effort"].(string); ok {
			effort = oe
		}
	}

	disabled := effort == "none" ||
		boolFalse(out["enable_thinking"]) ||
		(template != nil && boolFalse(template["enable_thinking"])) ||
		intZero(out["reasoning_budget"])

	// Map legacy thinking_budget -> reasoning_budget_tokens if unset.
	if lb, ok := out["thinking_budget"]; ok {
		delete(out, "thinking_budget")
		removed = append(removed, "thinking_budget")
		if _, exists := out["reasoning_budget_tokens"]; !exists {
			out["reasoning_budget_tokens"] = lb
			sources["reasoning_budget_tokens"] = "legacy:thinking_budget"
		}
	}

	if disabled {
		out["reasoning_effort"] = "none"
		out["reasoning_budget_tokens"] = 0
		sources["reasoning_effort"] = "swift_adapter:off"
		sources["reasoning_budget_tokens"] = "swift_adapter:off"
		return "off", removed, nil
	}

	budget, isSwiftProfile := SwiftBudgets[profile]
	if isSwiftProfile || isPositiveEffort(effort) {
		out["reasoning_effort"] = "xhigh"
		sources["reasoning_effort"] = "swift_adapter"
		if isSwiftProfile {
			out["reasoning_budget_tokens"] = budget
			sources["reasoning_budget_tokens"] = "swift_profile:" + profile
			// Remove competing budget fields inherited from primary/client
			for _, f := range []string{"thinking_budget_tokens", "reasoning_budget"} {
				if _, ok := out[f]; ok {
					delete(out, f)
					removed = append(removed, f)
				}
			}
			if th, ok := out["thinking"].(map[string]any); ok {
				if _, ok2 := th["budget_tokens"]; ok2 {
					delete(th, "budget_tokens")
					removed = append(removed, "thinking.budget_tokens")
				}
			}
			// Swift sampling defaults
			out["temperature"] = 1.0
			out["top_p"] = 0.95
			out["top_k"] = 20
			out["min_p"] = 0.0
			out["repetition_penalty"] = 1.0
			out["presence_penalty"] = 0.0
			out["frequency_penalty"] = 0.0
			for _, k := range []string{"temperature", "top_p", "top_k", "min_p", "repetition_penalty", "presence_penalty", "frequency_penalty"} {
				sources[k] = "swift_profile:" + profile
			}
		}
		return "xhigh", removed, nil
	}

	if effort != "" {
		out["reasoning_effort"] = effort
	}
	return "default", removed, nil
}

func isPrivateField(k string) bool {
	for _, pf := range PrivateFields {
		if k == pf {
			return true
		}
	}
	return false
}

func isAlwaysAllowedClientField(k string) bool {
	switch k {
	case "messages", "stream", "stream_options", "tools", "tool_choice", "parallel_tool_calls",
		"response_format", "stop", "n", "user", "seed", "logit_bias", "logprobs", "top_logprobs":
		return true
	}
	return false
}

func isExplicitThinkingOff(m map[string]any) bool {
	if s, ok := m["reasoning_effort"].(string); ok && s == "none" {
		return true
	}
	if boolFalse(m["enable_thinking"]) || intZero(m["reasoning_budget"]) {
		return true
	}
	if ctk, ok := m["chat_template_kwargs"].(map[string]any); ok {
		if boolFalse(ctk["enable_thinking"]) {
			return true
		}
		if s, ok := ctk["reasoning_effort"].(string); ok && s == "none" {
			return true
		}
	}
	return false
}

func isPositiveEffort(e string) bool {
	switch strings.ToLower(e) {
	case "low", "medium", "high", "xhigh", "max":
		return true
	}
	return false
}

func boolFalse(v any) bool {
	b, ok := v.(bool)
	return ok && !b
}

func intZero(v any) bool {
	n, ok := toInt(v)
	return ok && n == 0
}

func toInt(v any) (int, bool) {
	switch x := v.(type) {
	case int:
		return x, true
	case int64:
		return int(x), true
	case float64:
		if math.Trunc(x) == x {
			return int(x), true
		}
		return 0, false
	default:
		return 0, false
	}
}

func deepMerge(dst, src map[string]any, sources map[string]string, srcLabel string) {
	for k, v := range src {
		if vMap, ok := v.(map[string]any); ok {
			if dMap, ok2 := dst[k].(map[string]any); ok2 {
				cp := cloneMap(dMap)
				deepMerge(cp, vMap, nil, "")
				dst[k] = cp
				if sources != nil && srcLabel != "" {
					sources[k] = srcLabel
				}
				continue
			}
		}
		dst[k] = cloneValue(v)
		if sources != nil && srcLabel != "" {
			sources[k] = srcLabel
		}
	}
}

func cloneMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	maps.Copy(out, m)
	for k, v := range out {
		out[k] = cloneValue(v)
	}
	return out
}

func cloneValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return cloneMap(x)
	case []any:
		cp := make([]any, len(x))
		for i, item := range x {
			cp[i] = cloneValue(item)
		}
		return cp
	default:
		return v
	}
}

func dedupStrings(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
