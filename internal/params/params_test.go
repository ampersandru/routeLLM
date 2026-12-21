package params

import (
	"errors"
	"testing"

	"github.com/routellm/routellm/internal/config"
)

func TestSwiftProfilesAndPrivateFieldStripping(t *testing.T) {
	snap := config.DefaultSnapshot()
	ep, _ := snap.FindEndpoint("ep-basalt")
	mod, _ := snap.FindModel("mod-basalt-qwen")

	cases := []struct {
		alias  string
		budget int
	}{
		{"5060ti:thinking", 8192},
		{"5060ti:thinking-quick", 2048},
		{"5060ti:thinking-tools", 4096},
		{"5060ti:thinking-coding", 8192},
	}

	for _, tc := range cases {
		t.Run(tc.alias, func(t *testing.T) {
			a, ok := snap.FindAliasByName(tc.alias)
			if !ok {
				t.Fatalf("alias %s missing", tc.alias)
			}
			client := map[string]any{
				"model":                         tc.alias,
				"local_router_profile":          "thinking",
				"experimental_speed_projection": true,
				"thinking_budget_tokens":        99999,
				"messages":                      []any{map[string]any{"role": "user", "content": "hi"}},
			}
			out, prev, err := Transform(client, nil, a, mod, ep)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if _, exists := out["local_router_profile"]; exists {
				t.Fatal("local_router_profile leaked upstream")
			}
			if _, exists := out["experimental_speed_projection"]; exists {
				t.Fatal("experimental_speed_projection leaked to Basalt")
			}
			if _, exists := out["thinking_budget_tokens"]; exists {
				t.Fatal("competing thinking_budget_tokens was not removed")
			}
			if out["reasoning_effort"] != "xhigh" {
				t.Fatalf("expected xhigh, got %v", out["reasoning_effort"])
			}
			if out["reasoning_budget_tokens"] != tc.budget {
				t.Fatalf("expected budget %d, got %v", tc.budget, out["reasoning_budget_tokens"])
			}
			if out["temperature"] != 1.0 || out["top_p"] != 0.95 {
				t.Fatalf("expected Swift sampling defaults, got temp=%v top_p=%v", out["temperature"], out["top_p"])
			}
			if prev.ThinkingMode != "xhigh" {
				t.Fatalf("expected preview thinking_mode=xhigh, got %s", prev.ThinkingMode)
			}
		})
	}
}

func TestStrataPreservesOwnDefaults(t *testing.T) {
	snap := config.DefaultSnapshot()
	ep, _ := snap.FindEndpoint("ep-strata")
	mod, _ := snap.FindModel("mod-strata-qwen")
	a, _ := snap.FindAliasByName("3090:thinking-coding")

	out, _, err := Transform(map[string]any{"model": "3090:thinking-coding"}, nil, a, mod, ep)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out["temperature"] != 0.4 {
		t.Fatalf("Strata temperature should stay 0.4, got %v", out["temperature"])
	}
	if out["reasoning_budget_tokens"] != 24576 {
		t.Fatalf("Strata coding budget should stay 24576, got %v", out["reasoning_budget_tokens"])
	}
	if _, hasCTK := out["chat_template_kwargs"]; !hasCTK {
		t.Fatal("Strata must keep chat_template_kwargs")
	}
}

func TestExplicitThinkingOffRemainsOff(t *testing.T) {
	snap := config.DefaultSnapshot()
	ep, _ := snap.FindEndpoint("ep-basalt")
	mod, _ := snap.FindModel("mod-basalt-qwen")
	a, _ := snap.FindAliasByName("5060ti:thinking")

	out, prev, err := Transform(map[string]any{
		"model":            "5060ti:thinking",
		"reasoning_effort": "none",
	}, nil, a, mod, ep)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out["reasoning_effort"] != "none" || out["reasoning_budget_tokens"] != 0 {
		t.Fatalf("thinking-off was overridden: effort=%v budget=%v", out["reasoning_effort"], out["reasoning_budget_tokens"])
	}
	if prev.ThinkingMode != "off" {
		t.Fatalf("expected thinking_mode=off, got %s", prev.ThinkingMode)
	}
}

func TestTokenCapNormalizationAndConflict(t *testing.T) {
	snap := config.DefaultSnapshot()
	ep, _ := snap.FindEndpoint("ep-basalt")
	mod, _ := snap.FindModel("mod-basalt-qwen")
	a, _ := snap.FindAliasByName("5060ti:thinking")

	// Client cap 600 wins over alias default 32768.
	out, _, err := Transform(map[string]any{
		"model":                 "5060ti:thinking",
		"max_completion_tokens": float64(600),
	}, nil, a, mod, ep)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out["max_tokens"] != 600 {
		t.Fatalf("expected max_tokens=600, got %v", out["max_tokens"])
	}
	if _, exists := out["max_completion_tokens"]; exists {
		t.Fatal("max_completion_tokens should be normalized into max_tokens")
	}

	// Conflicting client caps return ValidationError (HTTP 400).
	_, _, err = Transform(map[string]any{
		"model":                 "5060ti:thinking",
		"max_tokens":            float64(600),
		"max_completion_tokens": float64(900),
	}, nil, a, mod, ep)
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("expected ValidationError for unequal caps, got %v", err)
	}
}

func TestESPPerAliasStrataAndStripOnBasalt(t *testing.T) {
	snap := config.DefaultSnapshot()
	strataEP, _ := snap.FindEndpoint("ep-strata")
	strataMod, _ := snap.FindModel("mod-strata-qwen")
	strataAlias, _ := snap.FindAliasByName("3090:thinking-quick")

	basaltEP, _ := snap.FindEndpoint("ep-basalt")
	basaltMod, _ := snap.FindModel("mod-basalt-qwen")
	basaltAlias, _ := snap.FindAliasByName("5060ti:thinking-quick")

	// 1. Strata alias with ESP=true (override) keeps true even if client sends false.
	aTrue := strataAlias
	aTrue.AdditionalParams = map[string]any{"experimental_speed_projection": true}
	aTrue.AdditionalParamsMode = "override"
	out, _, err := Transform(map[string]any{
		"model":                         "3090:thinking-quick",
		"stream":                        true,
		"experimental_speed_projection": false,
	}, nil, aTrue, strataMod, strataEP)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if val, ok := out["experimental_speed_projection"].(bool); !ok || !val {
		t.Fatalf("expected ESP=true on Strata override, got %#v", out["experimental_speed_projection"])
	}
	if out["stream"] != true || out["reasoning_budget_tokens"] != 2048 || out["reasoning_effort"] != "low" {
		t.Fatalf("streaming/reasoning altered: stream=%v budget=%v effort=%v", out["stream"], out["reasoning_budget_tokens"], out["reasoning_effort"])
	}

	// 2. Strata alias with ESP=false (override) MUST explicitly send false.
	aFalse := strataAlias
	aFalse.AdditionalParams = map[string]any{"experimental_speed_projection": false}
	aFalse.AdditionalParamsMode = "override"
	out, _, err = Transform(map[string]any{
		"model":                         "3090:thinking-quick",
		"experimental_speed_projection": true,
	}, nil, aFalse, strataMod, strataEP)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if val, ok := out["experimental_speed_projection"].(bool); !ok || val {
		t.Fatalf("expected explicit ESP=false on Strata override, got %#v", out["experimental_speed_projection"])
	}

	// 3. Basalt (including auto overflow) strips ESP but keeps other additional params.
	bAlias := basaltAlias
	bAlias.AdditionalParams = map[string]any{
		"experimental_speed_projection": true,
		"custom_backend_flag":           true,
	}
	bAlias.AdditionalParamsMode = "override"
	virt, _ := snap.FindVirtualByName("LLM:thinking-quick")
	out, prev, err := Transform(map[string]any{
		"model":                         "LLM:thinking-quick",
		"experimental_speed_projection": true,
		"stream":                        true,
	}, &virt, bAlias, basaltMod, basaltEP)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, leaked := out["experimental_speed_projection"]; leaked {
		t.Fatal("experimental_speed_projection MUST be stripped on Basalt overflow")
	}
	if out["custom_backend_flag"] != true {
		t.Fatalf("non-ESP additional param was discarded on Basalt: %#v", out["custom_backend_flag"])
	}
	if out["stream"] != true || out["reasoning_effort"] != "xhigh" || out["reasoning_budget_tokens"] != 2048 {
		t.Fatalf("Basalt Swift profile or stream altered: stream=%v eff=%v bud=%v", out["stream"], out["reasoning_effort"], out["reasoning_budget_tokens"])
	}
	foundRemoved := false
	for _, r := range prev.Removed {
		if r == "experimental_speed_projection" {
			foundRemoved = true
		}
	}
	if !foundRemoved {
		t.Fatalf("expected preview.Removed to include experimental_speed_projection, got %v", prev.Removed)
	}
}

func TestAdditionalParamsDeepMergeAndPrecedence(t *testing.T) {
	snap := config.DefaultSnapshot()
	ep, _ := snap.FindEndpoint("ep-strata")
	mod, _ := snap.FindModel("mod-strata-qwen")
	alias, _ := snap.FindAliasByName("3090:instruct")

	// Defaults mode: client values win, nested objects deep-merged, false/0/null preserved.
	aDef := alias
	aDef.AdditionalParamsMode = "defaults"
	aDef.AdditionalParams = map[string]any{
		"custom_opts": map[string]any{
			"a": "from_alias",
			"b": float64(0),
			"c": false,
			"d": nil,
		},
		"experimental_speed_projection": true,
	}
	out, _, err := Transform(map[string]any{
		"model":                         "3090:instruct",
		"experimental_speed_projection": false,
		"custom_opts": map[string]any{
			"a": "from_client",
			"e": "client_extra",
		},
	}, nil, aDef, mod, ep)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if val, ok := out["experimental_speed_projection"].(bool); !ok || val {
		t.Fatalf("defaults mode: client ESP=false should win, got %#v", out["experimental_speed_projection"])
	}
	co, ok := out["custom_opts"].(map[string]any)
	if !ok {
		t.Fatalf("custom_opts missing or not map: %#v", out["custom_opts"])
	}
	if co["a"] != "from_client" || co["e"] != "client_extra" {
		t.Fatalf("client nested keys lost: %#v", co)
	}
	if co["b"] != float64(0) || co["c"] != false {
		t.Fatalf("zero/false not preserved in nested merge: %#v", co)
	}
	if v, exists := co["d"]; !exists || v != nil {
		t.Fatalf("explicit null not preserved in nested merge: exists=%v val=%#v", exists, v)
	}

	// Override mode: alias nested keys win while preserving unrelated client nested keys.
	aOvr := aDef
	aOvr.AdditionalParamsMode = "override"
	out, _, err = Transform(map[string]any{
		"model": "3090:instruct",
		"custom_opts": map[string]any{
			"a": "from_client",
			"e": "client_extra",
		},
	}, nil, aOvr, mod, ep)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	co = out["custom_opts"].(map[string]any)
	if co["a"] != "from_alias" || co["e"] != "client_extra" {
		t.Fatalf("override nested merge wrong: %#v", co)
	}
}
