package config

import "time"

// DefaultSnapshot builds the initial migration profile preserving all 24 aliases,
// parameter profiles, and GPU routing rules from references/config.yaml & router.py.
// No real secrets are embedded; endpoint API keys use env: references.
func DefaultSnapshot() *Snapshot {
	strataDefs := func(maxTok int, temp, topP, presPen float64, effort string, budget int, enableThinking bool, freqZero bool) map[string]any {
		ctk := map[string]any{}
		if enableThinking {
			ctk["reasoning_effort"] = effort
		} else {
			ctk["enable_thinking"] = false
		}
		m := map[string]any{
			"temperature":      temp,
			"top_p":            topP,
			"presence_penalty": presPen,
			"reasoning_effort": effort,
			"top_k":            20,
			"min_p":            0.0,
			"repetition_penalty": 1.0,
			"chat_template_kwargs": ctk,
		}
		if maxTok > 0 {
			m["max_tokens"] = maxTok
		}
		if budget > 0 {
			m["reasoning_budget_tokens"] = budget
		}
		if freqZero {
			m["frequency_penalty"] = 0.0
		}
		return m
	}

	basaltDefs := func(maxTok int, temp, topP, presPen float64, effort string, budget int, freqZero bool) map[string]any {
		m := map[string]any{
			"temperature":        temp,
			"top_p":              topP,
			"presence_penalty":   presPen,
			"reasoning_effort":   effort,
			"top_k":              20,
			"min_p":              0.0,
			"repetition_penalty": 1.0,
		}
		if maxTok > 0 {
			m["max_tokens"] = maxTok
		}
		if budget > 0 {
			m["reasoning_budget_tokens"] = budget
		}
		if freqZero {
			m["frequency_penalty"] = 0.0
		}
		return m
	}

	hasMediaTrue := true
	return &Snapshot{
		Version:   1,
		UpdatedAt: time.Now().UTC(),
		Server: ServerConfig{
			ListenAddr:           "0.0.0.0:8080",
			MaxBodyBytes:         32 * 1024 * 1024,
			SpoolThresholdBytes:  2 * 1024 * 1024,
			MaxConcurrentPreproc: 4,
			MaxSSEEventBytes:     4 * 1024 * 1024,
			QueueTimeoutSec:      840,
			ConnectTimeoutSec:    15,
			HeaderTimeoutSec:     120,
			StreamIdleTimeoutSec: 120,
			TotalTimeoutSec:      900,
			HeartbeatIntervalSec: 15,
			MetricsRequireAuth:   true,
			AllowUnauthedHealth:  true,
			FailClosedAccounting: false,
			ShutdownGraceSec:     30,
		},
		Security: SecurityConfig{
			SessionTTLHours:   24,
			CookieSecure:      false, // Set true behind HTTPS reverse proxy
			TrustedHeaderSSO:  false,
			TrustedHeaderUser: "Remote-User",
			TrustedHeaderRole: "Remote-Groups",
			OIDC: OIDCConfig{
				Enabled:    false,
				Scopes:     []string{"openid", "profile", "email", "groups"},
				GroupClaim: "groups",
			},
		},
		Telemetry: TelemetryConfig{
			Mode:            "disabled",
			PollIntervalSec: 10,
			MaxStaleSec:     30,
			MinFreeVRAMMiB:  15360,
		},
		Power: PowerConfig{
			Currency:          "$",
			FlatRatePerKWh:    0.18,
			TOUEnabled:        false,
			Timezone:          "America/Los_Angeles",
			SampleIntervalSec:  30,
			RefreshIntervalSec: 5,
			SavingsInPerMTok:   0.15,
			SavingsOutPerMTok:  0.60,
			TOURates: []TOURate{
				{Name: "Off-Peak", RatePerKWh: 0.14, StartHour: 0, EndHour: 16, Days: "all"},
				{Name: "On-Peak", RatePerKWh: 0.36, StartHour: 16, EndHour: 21, Days: "weekdays"},
				{Name: "Off-Peak Night", RatePerKWh: 0.14, StartHour: 21, EndHour: 24, Days: "all"},
			},
		},
		Storage: StorageConfig{
			RetentionDays:         90,
			MaxRequests:           500000,
			LogBatchSize:          32,
			LogQueueSize:          2048,
			CheckpointIntervalSec: 60,
			BackupDir:             "/data/backups",
		},
		Groups: []GroupConfig{
			{
				ID:                 "strata",
				Name:               "RTX 3090 (Strata)",
				Capacity:           1,
				MaxQueueGlobal:     32,
				MaxQueuePerApp:     16,
				QueuePolicy:        "fifo",
				CircuitFailThresh:  3,
				CircuitCooldownSec: 20,
			},
			{
				ID:                 "basalt",
				Name:               "RTX 5060 Ti (Basalt)",
				Capacity:           2,
				MaxQueueGlobal:     32,
				MaxQueuePerApp:     16,
				QueuePolicy:        "fifo",
				CircuitFailThresh:  3,
				CircuitCooldownSec: 30,
			},
		},
		Endpoints: []Endpoint{
			{
				ID:         "ep-strata",
				Name:       "Strata (RTX 3090)",
				BaseURL:    "http://192.168.29.235:18020/v1",
				APIKeyRef:  "env:STRATA_API_KEY",
				Adapter:    "strata",
				GroupID:    "strata",
				HealthPath: "/v1/models",
				Enabled:    true,
			},
			{
				ID:                "ep-basalt",
				Name:              "Basalt (RTX 5060 Ti)",
				BaseURL:           "http://192.168.29.235:18028/v1",
				APIKeyRef:         "env:BASALT_API_KEY",
				Adapter:           "basalt",
				GroupID:           "basalt",
				SupportsUnload:    true,
				UnloadPath:        "/v1/unload",
				HealthPath:        "/v1/models",
				RequireVRAMToWake: true,
				MinFreeVRAMMiB:    15360,
				Enabled:           true,
			},
		},
		Models: []RealModel{
			{
				ID:              "mod-strata-qwen",
				EndpointID:      "ep-strata",
				UpstreamModel:   "qwen3.8-flash-next",
				DisplayName:     "qwen3.8-flash-next (Strata 3090)",
				ContextWindow:   262144,
				MaxInputTokens:  225000,
				MaxOutputTokens: 32768,
				Capabilities: Capabilities{
					Text: true, Vision: true, Tools: true, Reasoning: true, StructuredOutput: true,
				},
				PriceInPerMTok:  0.15,
				PriceOutPerMTok: 0.60,
			},
			{
				ID:              "mod-basalt-qwen",
				EndpointID:      "ep-basalt",
				UpstreamModel:   "qwen4-35b-a3b",
				DisplayName:     "qwen4-35b-a3b (Basalt 5060 Ti)",
				ContextWindow:   262144,
				MaxInputTokens:  225000,
				MaxOutputTokens: 32768,
				Capabilities: Capabilities{
					Text: true, Vision: true, Tools: true, Reasoning: true, StructuredOutput: true,
				},
				PriceInPerMTok:  0.10,
				PriceOutPerMTok: 0.40,
			},
		},
		Aliases: []Alias{
			// --- Pinned 3090 (Strata) ---
			{
				ID: "a-3090-instruct", Name: "3090:instruct", ModelID: "mod-strata-qwen", Pinned: true, Enabled: true,
				Description: "Standard instruct on Strata RTX 3090 (thinking off)",
				MaxInputTokens: 225000, MaxOutputTokens: 16384,
				Defaults: strataDefs(16384, 0.7, 0.8, 1.5, "none", 0, false, false),
			},
			{
				ID: "a-3090-instruct-reasoning", Name: "3090:instruct-reasoning", ModelID: "mod-strata-qwen", Pinned: true, Enabled: true,
				Description: "Instruct-reasoning compatibility alias on Strata RTX 3090",
				MaxInputTokens: 225000, MaxOutputTokens: 16384,
				Defaults: strataDefs(16384, 0.7, 0.8, 1.5, "none", 0, false, false),
			},
			{
				ID: "a-3090-thinking", Name: "3090:thinking", ModelID: "mod-strata-qwen", Pinned: true, Enabled: true,
				Description: "Thinking (medium, 8192 budget) on Strata RTX 3090",
				MaxInputTokens: 225000, MaxOutputTokens: 32768,
				Defaults: strataDefs(32768, 1.0, 0.95, 0.0, "medium", 8192, true, false),
			},
			{
				ID: "a-3090-thinking-quick", Name: "3090:thinking-quick", ModelID: "mod-strata-qwen", Pinned: true, Enabled: true,
				Description: "Quick thinking (low, 2048 budget) on Strata RTX 3090",
				MaxInputTokens: 225000, MaxOutputTokens: 32768,
				Defaults: strataDefs(32768, 1.0, 0.95, 0.0, "low", 2048, true, false),
			},
			{
				ID: "a-3090-thinking-coding", Name: "3090:thinking-coding", ModelID: "mod-strata-qwen", Pinned: true, Enabled: true,
				Description: "Coding thinking (xhigh, 24576 budget) on Strata RTX 3090",
				MaxInputTokens: 225000, MaxOutputTokens: 32768,
				Defaults: strataDefs(32768, 0.4, 0.95, 0.0, "xhigh", 24576, true, false),
			},
			{
				ID: "a-3090-instruct-tools", Name: "3090:instruct-tools", ModelID: "mod-strata-qwen", Pinned: true, Enabled: true,
				Description: "Instruct with tools on Strata RTX 3090 (thinking off)",
				MaxInputTokens: 225000, MaxOutputTokens: 16384,
				Defaults: strataDefs(16384, 0.6, 0.95, 0.0, "none", 0, false, false),
			},
			{
				ID: "a-3090-thinking-tools", Name: "3090:thinking-tools", ModelID: "mod-strata-qwen", Pinned: true, Enabled: true,
				Description: "Thinking with tools (low, 2048 budget) on Strata RTX 3090",
				MaxInputTokens: 225000, MaxOutputTokens: 32768,
				Defaults: strataDefs(32768, 0.6, 0.95, 0.0, "low", 2048, true, false),
			},
			{
				ID: "a-3090-vision", Name: "3090:vision", ModelID: "mod-strata-qwen", Pinned: true, Enabled: true,
				Description: "Vision on Strata RTX 3090 (thinking off)",
				MaxInputTokens: 225000, MaxOutputTokens: 32768,
				Defaults: strataDefs(0, 0.2, 0.8, 0.0, "none", 0, false, true),
			},

			// --- Pinned 5060ti (Basalt) ---
			{
				ID: "a-5060ti-instruct", Name: "5060ti:instruct", ModelID: "mod-basalt-qwen", Pinned: true, Enabled: true,
				Description: "Standard instruct on Basalt RTX 5060 Ti",
				MaxInputTokens: 225000, MaxOutputTokens: 32768,
				Defaults: basaltDefs(32768, 0.7, 0.8, 1.5, "none", 0, false),
			},
			{
				ID: "a-5060ti-instruct-reasoning", Name: "5060ti:instruct-reasoning", ModelID: "mod-basalt-qwen", Pinned: true, Enabled: true,
				Description: "Instruct-reasoning compatibility alias on Basalt RTX 5060 Ti",
				MaxInputTokens: 225000, MaxOutputTokens: 32768,
				Defaults: basaltDefs(32768, 0.7, 0.8, 1.5, "none", 0, false),
			},
			{
				ID: "a-5060ti-thinking", Name: "5060ti:thinking", ModelID: "mod-basalt-qwen", SwiftProfile: "thinking", Pinned: true, Enabled: true,
				Description: "Swift thinking (xhigh, 8192 budget) on Basalt RTX 5060 Ti",
				MaxInputTokens: 225000, MaxOutputTokens: 32768,
				Defaults: basaltDefs(32768, 1.0, 0.95, 0.0, "xhigh", 8192, true),
			},
			{
				ID: "a-5060ti-thinking-quick", Name: "5060ti:thinking-quick", ModelID: "mod-basalt-qwen", SwiftProfile: "thinking-quick", Pinned: true, Enabled: true,
				Description: "Swift quick thinking (xhigh, 2048 budget) on Basalt RTX 5060 Ti",
				MaxInputTokens: 225000, MaxOutputTokens: 32768,
				Defaults: basaltDefs(32768, 1.0, 0.95, 0.0, "xhigh", 2048, true),
			},
			{
				ID: "a-5060ti-thinking-coding", Name: "5060ti:thinking-coding", ModelID: "mod-basalt-qwen", SwiftProfile: "thinking-coding", Pinned: true, Enabled: true,
				Description: "Swift coding thinking (xhigh, 8192 budget) on Basalt RTX 5060 Ti",
				MaxInputTokens: 225000, MaxOutputTokens: 32768,
				Defaults: basaltDefs(32768, 1.0, 0.95, 0.0, "xhigh", 8192, true),
			},
			{
				ID: "a-5060ti-instruct-tools", Name: "5060ti:instruct-tools", ModelID: "mod-basalt-qwen", Pinned: true, Enabled: true,
				Description: "Instruct with tools on Basalt RTX 5060 Ti",
				MaxInputTokens: 225000, MaxOutputTokens: 8192,
				Defaults: basaltDefs(8192, 0.7, 0.8, 1.5, "none", 0, true),
			},
			{
				ID: "a-5060ti-thinking-tools", Name: "5060ti:thinking-tools", ModelID: "mod-basalt-qwen", SwiftProfile: "thinking-tools", Pinned: true, Enabled: true,
				Description: "Swift thinking with tools (xhigh, 4096 budget) on Basalt RTX 5060 Ti",
				MaxInputTokens: 225000, MaxOutputTokens: 8192,
				Defaults: basaltDefs(8192, 1.0, 0.95, 0.0, "xhigh", 4096, true),
			},
			{
				ID: "a-5060ti-vision", Name: "5060ti:vision", ModelID: "mod-basalt-qwen", Pinned: true, Enabled: true,
				Description: "Vision on Basalt RTX 5060 Ti",
				MaxInputTokens: 225000, MaxOutputTokens: 4096,
				Defaults: basaltDefs(0, 0.2, 0.8, 0.0, "none", 0, true),
			},
		},
		Virtuals: []VirtualModel{
			{
				ID: "v-llm-instruct", Name: "LLM:instruct",
				Description: "Auto-route instruct: prefers 3090, overflows to 5060 Ti",
				Candidates: []string{"3090:instruct", "5060ti:instruct"},
				QueueOnPrimary: true, AutoMaxBytes: 262144, Enabled: true,
			},
			{
				ID: "v-llm-instruct-reasoning", Name: "LLM:instruct-reasoning",
				Description: "Auto-route instruct-reasoning: prefers 3090, overflows to 5060 Ti",
				Candidates: []string{"3090:instruct-reasoning", "5060ti:instruct-reasoning"},
				QueueOnPrimary: true, AutoMaxBytes: 262144, Enabled: true,
			},
			{
				ID: "v-llm-thinking", Name: "LLM:thinking",
				Description: "Auto-route thinking: Strata medium/8192, Basalt Swift xhigh/8192",
				Candidates: []string{"3090:thinking", "5060ti:thinking"},
				QueueOnPrimary: true, AutoMaxBytes: 262144, RequireReasoning: true, Enabled: true,
			},
			{
				ID: "v-llm-thinking-quick", Name: "LLM:thinking-quick",
				Description: "Auto-route quick thinking: Strata low/2048, Basalt Swift xhigh/2048",
				Candidates: []string{"3090:thinking-quick", "5060ti:thinking-quick"},
				QueueOnPrimary: true, AutoMaxBytes: 262144, RequireReasoning: true, Enabled: true,
			},
			{
				ID: "v-llm-thinking-coding", Name: "LLM:thinking-coding",
				Description: "Auto-route coding thinking: Strata xhigh/24576, Basalt Swift xhigh/8192",
				Candidates: []string{"3090:thinking-coding", "5060ti:thinking-coding"},
				QueueOnPrimary: true, AutoMaxBytes: 262144, RequireReasoning: true, Enabled: true,
			},
			{
				ID: "v-llm-instruct-tools", Name: "LLM:instruct-tools",
				Description: "Auto-route instruct with tools: prefers 3090, overflows to 5060 Ti",
				Candidates: []string{"3090:instruct-tools", "5060ti:instruct-tools"},
				QueueOnPrimary: true, AutoMaxBytes: 262144, RequireTools: true, Enabled: true,
			},
			{
				ID: "v-llm-thinking-tools", Name: "LLM:thinking-tools",
				Description: "Auto-route thinking with tools: Strata low/2048, Basalt Swift xhigh/4096",
				Candidates: []string{"3090:thinking-tools", "5060ti:thinking-tools"},
				QueueOnPrimary: true, AutoMaxBytes: 262144, RequireTools: true, RequireReasoning: true, Enabled: true,
			},
			{
				ID: "v-llm-vision", Name: "LLM:vision",
				Description: "Auto-route vision: prefers 3090, overflows to 5060 Ti",
				Candidates: []string{"3090:vision", "5060ti:vision"},
				QueueOnPrimary: true, AutoMaxBytes: 10 * 1024 * 1024, RequireVision: true, Enabled: true,
			},
		},
		Rules: []RoutingRule{
			{
				ID: "rule-pinned-3090", Name: "Pin 3090:* to Strata", Priority: 10, Enabled: true,
				MatchModel: "3090:", Action: "pin_primary",
				Description: "3090:* aliases never overflow to Basalt.",
			},
			{
				ID: "rule-pinned-5060ti", Name: "Pin 5060ti:* to Basalt", Priority: 20, Enabled: true,
				MatchModel: "5060ti:", Action: "pin_secondary",
				Description: "5060ti:* aliases never fall back to Strata.",
			},
			{
				ID: "rule-long-context", Name: "Long requests prefer Strata", Priority: 30, Enabled: true,
				MatchModel: "LLM:", MinBytes: 262144, Action: "skip_secondary",
				Description: "Conservative byte-size cutoff (not tokens) queues large auto requests on Strata.",
			},
			{
				ID: "rule-media-default", Name: "Media requests respect vision support", Priority: 40, Enabled: true,
				MatchModel: "LLM:", HasMedia: &hasMediaTrue, Action: "prefer_primary",
				Description: "Media payloads prefer Strata and only overflow to vision-capable Basalt candidates.",
			},
		},
	}
}
