package config

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Snapshot is an immutable, validated configuration snapshot.
// Active requests retain a pointer to the snapshot active when they arrived.
// AliasProfile stores a named snapshot of alias parameters so operators can switch model configs cleanly.
type AliasProfile struct {
	ID      string                  `json:"id" yaml:"id"`
	Name    string                  `json:"name" yaml:"name"`
	Entries []AliasProfileEntry     `json:"entries" yaml:"entries"`
}

type AliasProfileEntry struct {
	AliasID              string          `json:"alias_id" yaml:"alias_id"`
	AliasName            string          `json:"alias_name,omitempty" yaml:"alias_name,omitempty"`
	Description          string          `json:"description,omitempty" yaml:"description,omitempty"`
	ModelID              string          `json:"model_id,omitempty" yaml:"model_id,omitempty"`
	MaxInputTokens       int             `json:"max_input_tokens,omitempty" yaml:"max_input_tokens,omitempty"`
	MaxOutputTokens      int             `json:"max_output_tokens,omitempty" yaml:"max_output_tokens,omitempty"`
	HiddenFromModels     *bool           `json:"hidden_from_models,omitempty" yaml:"hidden_from_models,omitempty"`
	Enabled              *bool           `json:"enabled,omitempty" yaml:"enabled,omitempty"`
	Defaults             map[string]any  `json:"defaults,omitempty" yaml:"defaults,omitempty"`
	AdditionalParams     map[string]any  `json:"additional_params,omitempty" yaml:"additional_params,omitempty"`
	AdditionalParamsMode string          `json:"additional_params_mode,omitempty" yaml:"additional_params_mode,omitempty"`
}

type Snapshot struct {
	Version    int64           `json:"version" yaml:"version"`
	UpdatedAt  time.Time       `json:"updated_at" yaml:"updated_at"`
	Server     ServerConfig    `json:"server" yaml:"server"`
	Security   SecurityConfig  `json:"security" yaml:"security"`
	Telemetry     TelemetryConfig     `json:"telemetry" yaml:"telemetry"`
	Power         PowerConfig         `json:"power" yaml:"power"`
	Notifications NotificationsConfig `json:"notifications" yaml:"notifications"`
	MCP           MCPConfig           `json:"mcp" yaml:"mcp"`
	Helpers       []HelperNode        `json:"helpers,omitempty" yaml:"helpers,omitempty"`
	Storage       StorageConfig       `json:"storage" yaml:"storage"`
	Groups     []GroupConfig   `json:"groups" yaml:"groups"`
	Endpoints  []Endpoint      `json:"endpoints" yaml:"endpoints"`
	Models     []RealModel     `json:"models" yaml:"models"`
	Aliases             []Alias        `json:"aliases" yaml:"aliases"`
	AliasProfiles       []AliasProfile `json:"alias_profiles,omitempty" yaml:"alias_profiles,omitempty"`
	ActiveAliasProfile  string         `json:"active_alias_profile,omitempty" yaml:"active_alias_profile,omitempty"`
	Virtuals            []VirtualModel `json:"virtual_models" yaml:"virtual_models"`
	Rules      []RoutingRule   `json:"routing_rules" yaml:"routing_rules"`
}

type ServerConfig struct {
	ListenAddr            string `json:"listen_addr" yaml:"listen_addr"`
	MaxBodyBytes          int64  `json:"max_body_bytes" yaml:"max_body_bytes"`
	SpoolThresholdBytes   int64  `json:"spool_threshold_bytes" yaml:"spool_threshold_bytes"`
	MaxConcurrentPreproc  int    `json:"max_concurrent_preproc" yaml:"max_concurrent_preproc"`
	MaxSSEEventBytes      int    `json:"max_sse_event_bytes" yaml:"max_sse_event_bytes"`
	QueueTimeoutSec       int    `json:"queue_timeout_sec" yaml:"queue_timeout_sec"`
	ConnectTimeoutSec     int    `json:"connect_timeout_sec" yaml:"connect_timeout_sec"`
	HeaderTimeoutSec      int    `json:"header_timeout_sec" yaml:"header_timeout_sec"`
	StreamIdleTimeoutSec  int    `json:"stream_idle_timeout_sec" yaml:"stream_idle_timeout_sec"`
	TotalTimeoutSec       int    `json:"total_timeout_sec" yaml:"total_timeout_sec"`
	HeartbeatIntervalSec  int    `json:"heartbeat_interval_sec" yaml:"heartbeat_interval_sec"`
	MetricsRequireAuth    bool   `json:"metrics_require_auth" yaml:"metrics_require_auth"`
	AllowUnauthedHealth   bool   `json:"allow_unauthed_health" yaml:"allow_unauthed_health"`
	FailClosedAccounting  bool   `json:"fail_closed_accounting" yaml:"fail_closed_accounting"`
	ShutdownGraceSec      int    `json:"shutdown_grace_sec" yaml:"shutdown_grace_sec"`
}

type SecurityConfig struct {
	SessionTTLHours       int        `json:"session_ttl_hours" yaml:"session_ttl_hours"`
	CookieSecure          bool       `json:"cookie_secure" yaml:"cookie_secure"`
	TrustedProxyCIDRs     []string   `json:"trusted_proxy_cidrs" yaml:"trusted_proxy_cidrs"`
	TrustedHeaderSSO      bool       `json:"trusted_header_sso" yaml:"trusted_header_sso"`
	TrustedHeaderUser     string     `json:"trusted_header_user" yaml:"trusted_header_user"`
	TrustedHeaderRole     string     `json:"trusted_header_role" yaml:"trusted_header_role"`
	OIDC                  OIDCConfig `json:"oidc" yaml:"oidc"`
}

type OIDCConfig struct {
	Enabled       bool     `json:"enabled" yaml:"enabled"`
	IssuerURL     string   `json:"issuer_url" yaml:"issuer_url"`
	ClientID      string   `json:"client_id" yaml:"client_id"`
	ClientSecret  string   `json:"client_secret_ref" yaml:"client_secret_ref"` // env: or file:
	RedirectURL   string   `json:"redirect_url" yaml:"redirect_url"`
	Scopes        []string `json:"scopes" yaml:"scopes"`
	AdminGroups   []string `json:"admin_groups" yaml:"admin_groups"`
	ViewerGroups  []string `json:"viewer_groups" yaml:"viewer_groups"`
	GroupClaim    string   `json:"group_claim" yaml:"group_claim"`
}

type TelemetryConfig struct {
	Mode              string `json:"mode" yaml:"mode"` // disabled | mock | http | local
	AgentURL          string `json:"agent_url" yaml:"agent_url"`
	TokenRef          string `json:"token_ref" yaml:"token_ref"`
	PollIntervalSec   int    `json:"poll_interval_sec" yaml:"poll_interval_sec"`
	MaxStaleSec       int    `json:"max_stale_sec" yaml:"max_stale_sec"`
	MinFreeVRAMMiB    int    `json:"min_free_vram_mib" yaml:"min_free_vram_mib"`
	SecondaryGPUUUID  string `json:"secondary_gpu_uuid" yaml:"secondary_gpu_uuid"`
	MockFreeVRAMMiB   int    `json:"mock_free_vram_mib" yaml:"mock_free_vram_mib"`
	MockLoaded        bool   `json:"mock_loaded" yaml:"mock_loaded"`
	MockStale         bool   `json:"mock_stale" yaml:"mock_stale"`
}

type TOURate struct {
	Name        string  `json:"name" yaml:"name"`
	RatePerKWh  float64 `json:"rate_per_kwh" yaml:"rate_per_kwh"`
	StartHour   int     `json:"start_hour" yaml:"start_hour"` // 0-23 inclusive
	EndHour     int     `json:"end_hour" yaml:"end_hour"`     // 1-24 exclusive (supports overnight if start > end)
	Days        string  `json:"days" yaml:"days"`             // all | weekdays | weekends
	Months      []int   `json:"months,omitempty" yaml:"months,omitempty"` // optional 1-12 filter (e.g. [6,7,8,9] for summer)
}

type PowerConfig struct {
	Currency           string    `json:"currency" yaml:"currency"`
	FlatRatePerKWh     float64   `json:"flat_rate_per_kwh" yaml:"flat_rate_per_kwh"`
	TOUEnabled         bool      `json:"tou_enabled" yaml:"tou_enabled"`
	Timezone           string    `json:"timezone" yaml:"timezone"`
	SampleIntervalSec  int       `json:"sample_interval_sec" yaml:"sample_interval_sec"`
	RefreshIntervalSec int       `json:"refresh_interval_sec" yaml:"refresh_interval_sec"`
	SavingsInPerMTok   float64   `json:"savings_in_per_mtok" yaml:"savings_in_per_mtok"`
	SavingsOutPerMTok  float64   `json:"savings_out_per_mtok" yaml:"savings_out_per_mtok"`
	IncludedGPUs       []string  `json:"included_gpus,omitempty" yaml:"included_gpus,omitempty"` // empty = all GPUs
	TOURates           []TOURate `json:"tou_rates" yaml:"tou_rates"`
}

type NotificationChannel struct {
	ID             string  `json:"id" yaml:"id"`
	Name           string  `json:"name" yaml:"name"`
	Provider       string  `json:"provider" yaml:"provider"` // discord | ntfy | gotify | apprise | matrix
	Enabled        bool    `json:"enabled" yaml:"enabled"`
	URL            string  `json:"url" yaml:"url"`
	Token          string  `json:"token,omitempty" yaml:"token,omitempty"`
	Targets        string  `json:"targets,omitempty" yaml:"targets,omitempty"`
	RoomID         string  `json:"room_id,omitempty" yaml:"room_id,omitempty"`
	OnCircuitOpen  bool    `json:"on_circuit_open" yaml:"on_circuit_open"`
	OnVRAMBlock    bool    `json:"on_vram_block" yaml:"on_vram_block"`
	OnEndpointDown bool    `json:"on_endpoint_down" yaml:"on_endpoint_down"`
	OnEndpointUp   bool    `json:"on_endpoint_up" yaml:"on_endpoint_up"`
	OnPriceChange  bool    `json:"on_price_change" yaml:"on_price_change"`
	OnGPUTempC     float64 `json:"on_gpu_temp_c" yaml:"on_gpu_temp_c"`
}

type NotificationsConfig struct {
	Enabled            bool                  `json:"enabled" yaml:"enabled"`
	CooldownSec        int                   `json:"cooldown_sec" yaml:"cooldown_sec"`
	HealthCheckEnabled bool                  `json:"health_check_enabled" yaml:"health_check_enabled"`
	HealthCheckMin     int                   `json:"health_check_min" yaml:"health_check_min"` // default 5
	OnCircuitOpen      bool                  `json:"on_circuit_open" yaml:"on_circuit_open"`
	OnVRAMBlock        bool                  `json:"on_vram_block" yaml:"on_vram_block"`
	OnGPUTempC         float64               `json:"on_gpu_temp_c" yaml:"on_gpu_temp_c"`
	OnDailyCostUSD     float64               `json:"on_daily_cost_usd" yaml:"on_daily_cost_usd"`
	Channels           []NotificationChannel `json:"channels,omitempty" yaml:"channels,omitempty"`
	DiscordWebhookURL  string                `json:"discord_webhook_url,omitempty" yaml:"discord_webhook_url,omitempty"`
	NtfyURL            string                `json:"ntfy_url,omitempty" yaml:"ntfy_url,omitempty"`
	NtfyToken          string                `json:"ntfy_token,omitempty" yaml:"ntfy_token,omitempty"`
	GotifyURL          string                `json:"gotify_url,omitempty" yaml:"gotify_url,omitempty"`
	GotifyToken        string                `json:"gotify_token,omitempty" yaml:"gotify_token,omitempty"`
	AppriseURL         string                `json:"apprise_url,omitempty" yaml:"apprise_url,omitempty"`
	AppriseTargets     string                `json:"apprise_targets,omitempty" yaml:"apprise_targets,omitempty"`
	MatrixHomeserver   string                `json:"matrix_homeserver,omitempty" yaml:"matrix_homeserver,omitempty"`
	MatrixRoomID       string                `json:"matrix_room_id,omitempty" yaml:"matrix_room_id,omitempty"`
	MatrixAccessToken  string                `json:"matrix_access_token,omitempty" yaml:"matrix_access_token,omitempty"`
}

type MCPConfig struct {
	Enabled     bool   `json:"enabled" yaml:"enabled"`
	AllowLAN    bool   `json:"allow_lan" yaml:"allow_lan"`
	RequireAuth bool   `json:"require_auth" yaml:"require_auth"`
	Token       string `json:"token,omitempty" yaml:"token,omitempty"`
}

type HelperNode struct {
	ID             string `json:"id" yaml:"id"`
	Name           string `json:"name" yaml:"name"`
	URL            string `json:"url" yaml:"url"` // e.g. http://192.168.29.100:18030
	APIKey         string `json:"api_key,omitempty" yaml:"-"`
	APIKeyEnc      string `json:"api_key_enc,omitempty" yaml:"api_key_enc,omitempty"`
	HasAPIKey      bool   `json:"has_api_key,omitempty" yaml:"-"`
	Enabled        bool   `json:"enabled" yaml:"enabled"`
	ShowInOverview bool   `json:"show_in_overview" yaml:"show_in_overview"`
	ShowInSystem   bool   `json:"show_in_system" yaml:"show_in_system"`
	CountPower     bool   `json:"count_power" yaml:"count_power"`
}

type StorageConfig struct {
	RetentionDays         int    `json:"retention_days" yaml:"retention_days"`
	MaxRequests           int    `json:"max_requests" yaml:"max_requests"`
	LogBatchSize          int    `json:"log_batch_size" yaml:"log_batch_size"`
	LogQueueSize          int    `json:"log_queue_size" yaml:"log_queue_size"`
	CheckpointIntervalSec int    `json:"checkpoint_interval_sec" yaml:"checkpoint_interval_sec"`
	BackupDir             string `json:"backup_dir" yaml:"backup_dir"`
	AutoBackupEnabled     bool   `json:"auto_backup_enabled,omitempty" yaml:"auto_backup_enabled,omitempty"`
	AutoBackupSchedule    string `json:"auto_backup_schedule,omitempty" yaml:"auto_backup_schedule,omitempty"` // hourly | daily | weekly
	AutoBackupTime        string `json:"auto_backup_time,omitempty" yaml:"auto_backup_time,omitempty"`         // HH:MM (default 03:00)
	BackupKeepCount       int    `json:"backup_keep_count,omitempty" yaml:"backup_keep_count,omitempty"`             // max scheduled auto-backup pairs to keep (0 = unlimited)
	BackupKeepManual      int    `json:"backup_keep_manual,omitempty" yaml:"backup_keep_manual,omitempty"`           // max manual backup pairs to keep (0 = unlimited)
	BackupKeepEdit        int    `json:"backup_keep_edit,omitempty" yaml:"backup_keep_edit,omitempty"`               // max user config-edit backups to keep (0 = unlimited)
	BackupKeepAI          int    `json:"backup_keep_ai,omitempty" yaml:"backup_keep_ai,omitempty"`                   // max AI edit backups to keep (0 = unlimited)
	RequestRetentionHours int    `json:"request_retention_hours,omitempty" yaml:"request_retention_hours,omitempty"` // raw request row retention in hours (0 = all; stats_hourly preserved)
}

type GroupConfig struct {
	ID                 string `json:"id" yaml:"id"`
	Name               string `json:"name" yaml:"name"`
	Capacity           int    `json:"capacity" yaml:"capacity"`
	MaxQueueGlobal     int    `json:"max_queue_global" yaml:"max_queue_global"`
	MaxQueuePerApp     int    `json:"max_queue_per_app" yaml:"max_queue_per_app"`
	QueuePolicy        string `json:"queue_policy" yaml:"queue_policy"` // fifo | weighted
	CircuitFailThresh  int    `json:"circuit_fail_threshold" yaml:"circuit_fail_threshold"`
	CircuitCooldownSec int    `json:"circuit_cooldown_sec" yaml:"circuit_cooldown_sec"`
}

type Endpoint struct {
	ID                 string `json:"id" yaml:"id"`
	Name               string `json:"name" yaml:"name"`
	BaseURL            string `json:"base_url" yaml:"base_url"`
	APIKeyRef          string `json:"api_key_ref,omitempty" yaml:"api_key_ref,omitempty"` // env: or file:
	APIKeyEnc          string `json:"api_key_enc,omitempty" yaml:"api_key_enc,omitempty"` // AES-256-GCM encrypted inline key
	APIKey             string `json:"api_key,omitempty" yaml:"-"`                         // Write-only input; encrypted on save and cleared
	HasAPIKey          bool   `json:"has_api_key,omitempty" yaml:"-"`                     // Safe display flag
	Adapter            string `json:"adapter" yaml:"adapter"` // strata | basalt | openai
	GroupID            string `json:"group_id" yaml:"group_id"`
	TLSInsecureSkip    bool   `json:"tls_insecure_skip" yaml:"tls_insecure_skip"`
	SupportsUnload     bool   `json:"supports_unload" yaml:"supports_unload"`
	UnloadPath         string `json:"unload_path,omitempty" yaml:"unload_path,omitempty"`
	UnloadIdleSec      int    `json:"unload_idle_sec,omitempty" yaml:"unload_idle_sec,omitempty"`
	StatusPath         string `json:"status_path,omitempty" yaml:"status_path,omitempty"`
	HealthPath         string `json:"health_path,omitempty" yaml:"health_path,omitempty"`
	HealthCheckEnabled bool   `json:"health_check_enabled" yaml:"health_check_enabled"`
	HealthCheckMin     int    `json:"health_check_min,omitempty" yaml:"health_check_min,omitempty"`
	GPUUUID            string `json:"gpu_uuid,omitempty" yaml:"gpu_uuid,omitempty"`
	RequireVRAMToWake  bool   `json:"require_vram_to_wake" yaml:"require_vram_to_wake"`
	AllowKeylessLAN    bool   `json:"allow_keyless_lan" yaml:"allow_keyless_lan"`
	MinFreeVRAMMiB     int    `json:"min_free_vram_mib,omitempty" yaml:"min_free_vram_mib,omitempty"`
	Enabled            bool   `json:"enabled" yaml:"enabled"`
}

type Capabilities struct {
	Text             bool `json:"text" yaml:"text"`
	Vision           bool `json:"vision" yaml:"vision"`
	Video            bool `json:"video" yaml:"video"`
	Audio            bool `json:"audio" yaml:"audio"`
	Tools            bool `json:"tools" yaml:"tools"`
	Reasoning        bool `json:"reasoning" yaml:"reasoning"`
	StructuredOutput bool `json:"structured_output" yaml:"structured_output"`
}

type ModelPriceEvent struct {
	Date            string  `json:"date" yaml:"date"`
	PriceInPerMTok  float64 `json:"price_in_per_mtok" yaml:"price_in_per_mtok"`
	PriceOutPerMTok float64 `json:"price_out_per_mtok" yaml:"price_out_per_mtok"`
	Source          string  `json:"source,omitempty" yaml:"source,omitempty"`
}

type RealModel struct {
	ID                string         `json:"id" yaml:"id"`
	EndpointID        string         `json:"endpoint_id" yaml:"endpoint_id"`
	UpstreamModel     string         `json:"upstream_model" yaml:"upstream_model"`
	DisplayName       string         `json:"display_name" yaml:"display_name"`
	ContextWindow     int            `json:"context_window" yaml:"context_window"`
	MaxInputTokens    int            `json:"max_input_tokens" yaml:"max_input_tokens"`
	MaxOutputTokens   int            `json:"max_output_tokens" yaml:"max_output_tokens"`
	Capabilities      Capabilities   `json:"capabilities" yaml:"capabilities"`
	Defaults          map[string]any `json:"defaults,omitempty" yaml:"defaults,omitempty"`
	TrackCosts             bool           `json:"track_costs,omitempty" yaml:"track_costs,omitempty"`
	PriceInPerMTok         float64        `json:"price_in_per_mtok,omitempty" yaml:"price_in_per_mtok,omitempty"`
	PriceOutPerMTok        float64        `json:"price_out_per_mtok,omitempty" yaml:"price_out_per_mtok,omitempty"`
	OpenRouterModel        string         `json:"openrouter_model,omitempty" yaml:"openrouter_model,omitempty"`
	OpenRouterRefreshHours int            `json:"openrouter_refresh_hours,omitempty" yaml:"openrouter_refresh_hours,omitempty"`
	OpenRouterLastSyncedAt string         `json:"openrouter_last_synced_at,omitempty" yaml:"openrouter_last_synced_at,omitempty"`
	OpenRouterLastError    string            `json:"openrouter_last_error,omitempty" yaml:"openrouter_last_error,omitempty"`
	PriceHistory           []ModelPriceEvent `json:"price_history,omitempty" yaml:"price_history,omitempty"`
	BillingCycleEnabled    bool           `json:"billing_cycle_enabled,omitempty" yaml:"billing_cycle_enabled,omitempty"` // optional; for cloud models with billing resets
	BillingCycleDay     int            `json:"billing_cycle_day,omitempty" yaml:"billing_cycle_day,omitempty"`         // 1-31 day of month (0 = 1st)
	BillingResetDate    string         `json:"billing_reset_date,omitempty" yaml:"billing_reset_date,omitempty"`       // optional YYYY-MM-DD explicit reset date
	LastVerifiedAt    string         `json:"last_verified_at,omitempty" yaml:"last_verified_at,omitempty"`
	OperatorOverride  bool           `json:"operator_override,omitempty" yaml:"operator_override,omitempty"`
}

// BillingCycleStart returns the start timestamp (UTC) of the model's current billing cycle.
func (m RealModel) BillingCycleStart(now time.Time) time.Time {
	now = now.UTC()
	if m.BillingResetDate != "" {
		if t, err := time.Parse("2006-01-02", strings.TrimSpace(m.BillingResetDate)); err == nil {
			return t.UTC()
		}
	}
	day := m.BillingCycleDay
	if day < 1 || day > 31 {
		day = 1
	}
	clampDay := func(y int, mo time.Month, d int) int {
		last := time.Date(y, mo+1, 0, 0, 0, 0, 0, time.UTC).Day()
		if d > last {
			return last
		}
		return d
	}
	cur := time.Date(now.Year(), now.Month(), clampDay(now.Year(), now.Month(), day), 0, 0, 0, 0, time.UTC)
	if cur.After(now) {
		prev := now.AddDate(0, -1, 0)
		cur = time.Date(prev.Year(), prev.Month(), clampDay(prev.Year(), prev.Month(), day), 0, 0, 0, 0, time.UTC)
	}
	return cur
}

type Alias struct {
	ID                   string         `json:"id" yaml:"id"`
	Name                 string         `json:"name" yaml:"name"`
	ModelID              string         `json:"model_id" yaml:"model_id"`
	SwiftProfile         string         `json:"swift_profile,omitempty" yaml:"swift_profile,omitempty"`
	Description          string         `json:"description,omitempty" yaml:"description,omitempty"`
	MaxInputTokens       int            `json:"max_input_tokens,omitempty" yaml:"max_input_tokens,omitempty"`
	MaxOutputTokens      int            `json:"max_output_tokens,omitempty" yaml:"max_output_tokens,omitempty"`
	Defaults             map[string]any `json:"defaults,omitempty" yaml:"defaults,omitempty"`
	Forced               map[string]any `json:"forced,omitempty" yaml:"forced,omitempty"`
	AdditionalParams     map[string]any `json:"additional_params,omitempty" yaml:"additional_params,omitempty"`
	AdditionalParamsMode string         `json:"additional_params_mode,omitempty" yaml:"additional_params_mode,omitempty"` // defaults | override
	AllowedOverrides     []string       `json:"allowed_overrides,omitempty" yaml:"allowed_overrides,omitempty"`
	LockedFields         []string       `json:"locked_fields,omitempty" yaml:"locked_fields,omitempty"`
	HiddenFromModels     bool           `json:"hidden_from_models,omitempty" yaml:"hidden_from_models,omitempty"`
	Enabled              bool           `json:"enabled" yaml:"enabled"`
}

type VirtualModel struct {
	ID               string         `json:"id" yaml:"id"`
	Name             string         `json:"name" yaml:"name"`
	Description      string         `json:"description,omitempty" yaml:"description,omitempty"`
	Candidates       []string       `json:"candidates" yaml:"candidates"` // ordered alias names
	Defaults         map[string]any `json:"defaults,omitempty" yaml:"defaults,omitempty"`
	QueueOnPrimary   bool           `json:"queue_on_primary" yaml:"queue_on_primary"`
	AutoMaxBytes     int64          `json:"auto_max_bytes" yaml:"auto_max_bytes"`                         // raw HTTP JSON payload bytes cutoff (0 = unlimited)
	AutoMaxTokens    int64          `json:"auto_max_tokens,omitempty" yaml:"auto_max_tokens,omitempty"`   // rough text-only token estimate (~4 chars/tok, ignores base64 images)
	RequireVision    bool           `json:"require_vision" yaml:"require_vision"`
	RequireTools     bool           `json:"require_tools" yaml:"require_tools"`
	RequireReasoning bool           `json:"require_reasoning" yaml:"require_reasoning"`
	HiddenFromModels bool           `json:"hidden_from_models,omitempty" yaml:"hidden_from_models,omitempty"`
	Enabled          bool           `json:"enabled" yaml:"enabled"`
}

type RoutingRule struct {
	ID          string `json:"id" yaml:"id"`
	Name        string `json:"name" yaml:"name"`
	Priority    int    `json:"priority" yaml:"priority"`
	Enabled     bool   `json:"enabled" yaml:"enabled"`
	MatchApp    string `json:"match_app,omitempty" yaml:"match_app,omitempty"`       // optional app name/id filter
	MatchModel  string `json:"match_model,omitempty" yaml:"match_model,omitempty"`   // prefix or exact
	TimeFrom    string `json:"time_from,omitempty" yaml:"time_from,omitempty"`       // HH:MM (24h local/server time)
	TimeTo      string `json:"time_to,omitempty" yaml:"time_to,omitempty"`           // HH:MM (24h; supports overnight e.g. 22:00-06:00)
	Days             string `json:"days,omitempty" yaml:"days,omitempty"`                             // all | weekdays | weekends | csv
	MatchRequestType string `json:"match_request_type,omitempty" yaml:"match_request_type,omitempty"` // chat | image | tools | embed | rerank | decision
	MatchGroupBusy   string  `json:"match_group_busy,omitempty" yaml:"match_group_busy,omitempty"`     // optional group_id that must be busy
	MatchOnFailure   bool    `json:"match_on_failure,omitempty" yaml:"match_on_failure,omitempty"`     // true = match during failover / 503
	MatchCostModel   string  `json:"match_cost_model,omitempty" yaml:"match_cost_model,omitempty"`     // model ID or upstream model for billing-cycle cost rule
	MatchCostUSD     float64 `json:"match_cost_usd,omitempty" yaml:"match_cost_usd,omitempty"`         // USD threshold (>=)
	HasMedia         *bool   `json:"has_media,omitempty" yaml:"has_media,omitempty"`
	HasTools    *bool  `json:"has_tools,omitempty" yaml:"has_tools,omitempty"`
	MinBytes    int64  `json:"min_bytes,omitempty" yaml:"min_bytes,omitempty"`
	Action      string `json:"action" yaml:"action"` // prefer_primary | prefer_secondary | pin_primary | pin_secondary | skip_secondary | route_alias | route_group
	TargetAlias string `json:"target_alias,omitempty" yaml:"target_alias,omitempty"` // used when action=route_alias
	TargetGroup string `json:"target_group,omitempty" yaml:"target_group,omitempty"` // used when action=route_group
	Description string `json:"description,omitempty" yaml:"description,omitempty"`
}

// ResolveSecret resolves an env:VAR or file:/path reference. Empty returns "".
// Plain literal strings are refused unless prefixed with "literal:" (for tests only).
func ResolveSecret(ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", nil
	}
	if strings.HasPrefix(ref, "env:") {
		name := strings.TrimPrefix(ref, "env:")
		return strings.TrimSpace(os.Getenv(name)), nil
	}
	if strings.HasPrefix(ref, "file:") {
		path := filepath.Clean(strings.TrimPrefix(ref, "file:"))
		b, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("read secret file %s: %w", path, err)
		}
		return strings.TrimSpace(string(b)), nil
	}
	if strings.HasPrefix(ref, "literal:") {
		return strings.TrimPrefix(ref, "literal:"), nil
	}
	return "", fmt.Errorf("unsupported secret reference scheme (use env: or file:): %q", ref)
}

// Validate performs strict integrity validation on a Snapshot.
func (s *Snapshot) Validate() error {
	if s == nil {
		return fmt.Errorf("nil config snapshot")
	}
	if s.Server.MaxBodyBytes <= 0 {
		return fmt.Errorf("server.max_body_bytes must be positive")
	}
	if s.Server.QueueTimeoutSec <= 0 || s.Server.ConnectTimeoutSec <= 0 || s.Server.HeaderTimeoutSec <= 0 {
		return fmt.Errorf("server timeouts must be positive")
	}

	groupIDs := map[string]GroupConfig{}
	for _, g := range s.Groups {
		if g.ID == "" {
			return fmt.Errorf("group id is required")
		}
		if _, dup := groupIDs[g.ID]; dup {
			return fmt.Errorf("duplicate group id %q", g.ID)
		}
		if g.Capacity < 1 {
			return fmt.Errorf("group %q capacity must be >= 1", g.ID)
		}
		if g.QueuePolicy != "" && g.QueuePolicy != "fifo" && g.QueuePolicy != "weighted" {
			return fmt.Errorf("group %q invalid queue_policy %q", g.ID, g.QueuePolicy)
		}
		groupIDs[g.ID] = g
	}

	endpointIDs := map[string]Endpoint{}
	for _, ep := range s.Endpoints {
		if ep.ID == "" {
			return fmt.Errorf("endpoint id is required")
		}
		if _, dup := endpointIDs[ep.ID]; dup {
			return fmt.Errorf("duplicate endpoint id %q", ep.ID)
		}
		u, err := url.Parse(ep.BaseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("endpoint %q has invalid base_url %q", ep.ID, ep.BaseURL)
		}
		if _, ok := groupIDs[ep.GroupID]; !ok {
			return fmt.Errorf("endpoint %q references unknown group %q", ep.ID, ep.GroupID)
		}
		if ep.Adapter != "strata" && ep.Adapter != "basalt" && ep.Adapter != "openai" && ep.Adapter != "embedding" && ep.Adapter != "rerank" && ep.Adapter != "passthrough" {
			return fmt.Errorf("endpoint %q invalid adapter %q", ep.ID, ep.Adapter)
		}
		endpointIDs[ep.ID] = ep
	}

	modelIDs := map[string]RealModel{}
	for _, m := range s.Models {
		if m.ID == "" {
			return fmt.Errorf("model id is required")
		}
		if _, dup := modelIDs[m.ID]; dup {
			return fmt.Errorf("duplicate model id %q", m.ID)
		}
		if _, ok := endpointIDs[m.EndpointID]; !ok {
			return fmt.Errorf("model %q references unknown endpoint %q", m.ID, m.EndpointID)
		}
		if m.UpstreamModel == "" {
			return fmt.Errorf("model %q upstream_model is required", m.ID)
		}
		if m.ContextWindow <= 0 {
			return fmt.Errorf("model %q context_window must be positive", m.ID)
		}
		if m.MaxOutputTokens > m.ContextWindow {
			return fmt.Errorf("model %q max_output_tokens (%d) exceeds context_window (%d)", m.ID, m.MaxOutputTokens, m.ContextWindow)
		}
		modelIDs[m.ID] = m
	}

	publicNames := map[string]string{}
	aliasByName := map[string]Alias{}
	for _, a := range s.Aliases {
		if a.ID == "" || a.Name == "" {
			return fmt.Errorf("alias id and name are required")
		}
		if prev, dup := publicNames[a.Name]; dup {
			return fmt.Errorf("duplicate public model name %q (already used by %s)", a.Name, prev)
		}
		m, ok := modelIDs[a.ModelID]
		if !ok {
			return fmt.Errorf("alias %q references unknown model %q", a.Name, a.ModelID)
		}
		if a.MaxOutputTokens > 0 && a.MaxOutputTokens > m.ContextWindow {
			return fmt.Errorf("alias %q max_output_tokens (%d) exceeds model context_window (%d)", a.Name, a.MaxOutputTokens, m.ContextWindow)
		}
		if a.SwiftProfile != "" {
			switch a.SwiftProfile {
			case "thinking", "thinking-quick", "thinking-tools", "thinking-coding":
			default:
				return fmt.Errorf("alias %q has invalid swift_profile %q", a.Name, a.SwiftProfile)
			}
		}
		if a.AdditionalParamsMode != "" && a.AdditionalParamsMode != "defaults" && a.AdditionalParamsMode != "override" {
			return fmt.Errorf("alias %q has invalid additional_params_mode %q (must be 'defaults' or 'override')", a.Name, a.AdditionalParamsMode)
		}
		// Check conflicting locked vs allowed overrides
		lockSet := map[string]bool{}
		for _, lf := range a.LockedFields {
			lockSet[lf] = true
		}
		for _, ao := range a.AllowedOverrides {
			if lockSet[ao] {
				return fmt.Errorf("alias %q field %q cannot be both locked and allowed override", a.Name, ao)
			}
		}
		publicNames[a.Name] = "alias:" + a.ID
		aliasByName[a.Name] = a
	}

	for _, v := range s.Virtuals {
		if v.ID == "" || v.Name == "" {
			return fmt.Errorf("virtual model id and name are required")
		}
		if prev, dup := publicNames[v.Name]; dup {
			return fmt.Errorf("duplicate public model name %q (already used by %s)", v.Name, prev)
		}
		if len(v.Candidates) == 0 {
			return fmt.Errorf("virtual model %q must have at least one candidate alias", v.Name)
		}
		seen := map[string]bool{}
		for _, cand := range v.Candidates {
			if cand == v.Name {
				return fmt.Errorf("virtual model %q contains self-cycle", v.Name)
			}
			if seen[cand] {
				return fmt.Errorf("virtual model %q has duplicate candidate %q", v.Name, cand)
			}
			seen[cand] = true
			if _, ok := aliasByName[cand]; !ok {
				return fmt.Errorf("virtual model %q candidate %q is not a known alias", v.Name, cand)
			}
		}
		publicNames[v.Name] = "virtual:" + v.ID
	}

	switch s.Telemetry.Mode {
	case "", "disabled", "mock", "http", "local":
	default:
		return fmt.Errorf("invalid telemetry.mode %q", s.Telemetry.Mode)
	}
	if s.Telemetry.Mode == "http" {
		u, err := url.Parse(s.Telemetry.AgentURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("telemetry.agent_url must be a valid http(s) URL when mode=http")
		}
	}

	return nil
}

// FindGroup returns a GroupConfig by ID.
func (s *Snapshot) FindGroup(id string) (GroupConfig, bool) {
	for _, g := range s.Groups {
		if g.ID == id {
			return g, true
		}
	}
	return GroupConfig{}, false
}

// FindEndpoint returns an Endpoint by ID.
func (s *Snapshot) FindEndpoint(id string) (Endpoint, bool) {
	for _, ep := range s.Endpoints {
		if ep.ID == id {
			return ep, true
		}
	}
	return Endpoint{}, false
}

// FindModel returns a RealModel by ID.
func (s *Snapshot) FindModel(id string) (RealModel, bool) {
	for _, m := range s.Models {
		if m.ID == id {
			return m, true
		}
	}
	return RealModel{}, false
}

// FindAliasByName returns an Alias by public name.
func (s *Snapshot) FindAliasByName(name string) (Alias, bool) {
	for _, a := range s.Aliases {
		if a.Name == name {
			return a, true
		}
	}
	return Alias{}, false
}

// FindVirtualByName returns a VirtualModel by public name.
func (s *Snapshot) FindVirtualByName(name string) (VirtualModel, bool) {
	for _, v := range s.Virtuals {
		if v.Name == name {
			return v, true
		}
	}
	return VirtualModel{}, false
}

// PublicModelNames returns all enabled public model names (aliases + virtuals).
func (s *Snapshot) PublicModelNames() []string {
	var out []string
	for _, v := range s.Virtuals {
		if v.Enabled && !v.HiddenFromModels {
			out = append(out, v.Name)
		}
	}
	for _, a := range s.Aliases {
		if a.Enabled && !a.HiddenFromModels {
			out = append(out, a.Name)
		}
	}
	return out
}

// NormalizeOpenRouterModel extracts the OpenRouter model slug (e.g. "qwen/qwen4-35b-a3b")
// from either a bare slug or a full https://openrouter.ai/... URL.
func NormalizeOpenRouterModel(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	lower := strings.ToLower(s)
	for _, prefix := range []string{"https://openrouter.ai/", "http://openrouter.ai/", "openrouter.ai/"} {
		if strings.HasPrefix(lower, prefix) {
			s = s[len(prefix):]
			lower = strings.ToLower(s)
			break
		}
	}
	s = strings.Trim(s, "/")
	if strings.HasPrefix(strings.ToLower(s), "models/") {
		s = s[len("models/"):]
	}
	return strings.Trim(s, "/")
}

// JoinEndpointURL joins an endpoint base URL with a relative path safely,
// ensuring "/v1" appears exactly once when path starts with "/v1/".
func JoinEndpointURL(base, relPath string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	relPath = "/" + strings.TrimLeft(strings.TrimSpace(relPath), "/")
	if strings.HasSuffix(base, "/v1") && strings.HasPrefix(relPath, "/v1/") {
		relPath = strings.TrimPrefix(relPath, "/v1")
	}
	return base + relPath
}
