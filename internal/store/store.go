package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"

	"github.com/routellm/routellm/internal/config"
	"github.com/routellm/routellm/internal/proxy"
	"github.com/routellm/routellm/internal/sysinfo"
)

var ErrConflict = errors.New("optimistic version conflict")

// Store manages durable SQLite state with WAL, foreign keys, and a bounded async log writer.
type Store struct {
	mu      sync.Mutex
	db      *sql.DB
	path    string
	logCh   chan logItem
	stopCh  chan struct{}
	wg      sync.WaitGroup
	dropped atomic.Int64
	degrad  atomic.Bool
	lastErr atomic.Value
}

type logItem struct {
	req *proxy.RequestRecord
	att *proxy.AttemptRecord
}

type App struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Description   string   `json:"description"`
	Enabled       bool     `json:"enabled"`
	Labels        []string `json:"labels"`
	AllowedModels []string `json:"allowed_models"`
	RPMLimit        int      `json:"rpm_limit"`
	TPMLimit        int      `json:"tpm_limit"`
	DailyTokenLimit int      `json:"daily_token_limit"`
	MaxQueue        int      `json:"max_queue"`
	LogContent    bool     `json:"log_content"`
	CreatedAt     string   `json:"created_at"`
	UpdatedAt     string   `json:"updated_at"`
}

type Credential struct {
	ID         string  `json:"id"`
	AppID      string  `json:"app_id"`
	Digest     string  `json:"-"`
	KeyEnc     string  `json:"-"`
	HasReveal  bool    `json:"has_reveal"`
	Prefix     string  `json:"prefix"`
	Label      string  `json:"label"`
	CreatedAt  string  `json:"created_at"`
	ExpiresAt  *string `json:"expires_at,omitempty"`
	RevokedAt  *string `json:"revoked_at,omitempty"`
	LastUsedAt *string `json:"last_used_at,omitempty"`
	WeakAck    bool    `json:"weak_ack"`
}

type User struct {
	ID           string  `json:"id"`
	Username     string  `json:"username"`
	PasswordHash string  `json:"-"`
	Role         string  `json:"role"` // admin | viewer
	AuthSource   string  `json:"auth_source"`
	OIDCSub      string  `json:"oidc_sub,omitempty"`
	Disabled     bool    `json:"disabled"`
	CreatedAt    string  `json:"created_at"`
	LastLoginAt  *string `json:"last_login_at,omitempty"`
}

type Session struct {
	ID          string
	UserID      string
	Username    string
	Role        string
	TokenDigest string
	CSRFToken   string
	ExpiresAt   time.Time
	RevokedAt   *time.Time
}

type AuditEvent struct {
	ID         int64  `json:"id"`
	CreatedAt  string `json:"created_at"`
	Actor      string `json:"actor"`
	Action     string `json:"action"`
	TargetType string `json:"target_type"`
	TargetID   string `json:"target_id"`
	Summary    string `json:"summary"`
	Metadata   string `json:"metadata_json"`
}

type RequestFilter struct {
	From         string
	To           string
	AppID        string
	PublicModel  string
	Alias        string
	EndpointID    string
	StatusClass   string
	ExcludeGroups []string
	Search        string
	Limit        int
	Offset       int
	SortBy       string
	SortDir      string
}

type TimeBucket struct {
	Bucket       string `json:"bucket"`
	Requests     int64  `json:"requests"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
}

type StatsSummary struct {
	TotalRequests    int64           `json:"total_requests"`
	SuccessCount     int64           `json:"success_count"`
	ErrorCount       int64           `json:"error_count"`
	CanceledCount    int64           `json:"canceled_count"`
	InterruptedCount int64           `json:"interrupted_count"`
	InputTokens      int64           `json:"input_tokens"`
	CachedTokens     int64           `json:"cached_tokens"`
	OutputTokens     int64           `json:"output_tokens"`
	UnknownUsageCnt  int64           `json:"unknown_usage_count"`
	DurationP50MS    float64         `json:"duration_p50_ms"`
	DurationP95MS    float64         `json:"duration_p95_ms"`
	DurationP99MS    float64         `json:"duration_p99_ms"`
	TTFTP50MS        *float64        `json:"ttft_p50_ms"`
	TTFTP95MS        *float64        `json:"ttft_p95_ms"`
	TTFTP99MS        *float64        `json:"ttft_p99_ms"`
	DecodeTPSMedian  *float64        `json:"decode_tps_median"`
	PrefillTPSMedian *float64        `json:"prefill_tps_median"`
	ByApp            []GroupBreakdown `json:"by_app"`
	ByModel          []GroupBreakdown `json:"by_model"`
	ByVirtualModel   []GroupBreakdown `json:"by_virtual_model"`
	ByAlias          []GroupBreakdown `json:"by_alias"`
	ByEndpoint       []GroupBreakdown `json:"by_endpoint"`
	TimeSeries       []TimeBucket     `json:"time_series"`
	EstimatedCostUSD float64          `json:"estimated_cost_usd"`
}

type GroupBreakdown struct {
	Key          string `json:"key"`
	Requests     int64  `json:"requests"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
	CachedTokens int64  `json:"cached_tokens"`
	Errors       int64  `json:"errors"`
}

func Open(dbPath string, queueSize int) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o750); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)&_pragma=synchronous(NORMAL)", filepath.ToSlash(dbPath))
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // Serialize SQLite writes safely in single Go process
	db.SetMaxIdleConns(1)

	if queueSize <= 0 {
		queueSize = 2048
	}
	s := &Store{
		db:     db,
		path:   dbPath,
		logCh:  make(chan logItem, queueSize),
		stopCh: make(chan struct{}),
	}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	s.markInterruptedRequests()
	s.wg.Add(1)
	go s.writerLoop()
	return s, nil
}

func (s *Store) Close() error {
	close(s.stopCh)
	s.wg.Wait()
	return s.db.Close()
}

func (s *Store) Path() string { return s.path }

func (s *Store) Health() (ok bool, dropped int64, lastErr string) {
	err := s.db.Ping()
	if err != nil {
		return false, s.dropped.Load(), err.Error()
	}
	le, _ := s.lastErr.Load().(string)
	return !s.degrad.Load(), s.dropped.Load(), le
}

func (s *Store) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS schema_migrations (
			version INTEGER PRIMARY KEY,
			applied_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS config_snapshots (
			version INTEGER PRIMARY KEY,
			snapshot_json TEXT NOT NULL,
			created_by TEXT NOT NULL,
			note TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS apps (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL UNIQUE,
			description TEXT NOT NULL DEFAULT '',
			enabled INTEGER NOT NULL DEFAULT 1,
			labels_json TEXT NOT NULL DEFAULT '[]',
			allowed_models_json TEXT NOT NULL DEFAULT '["*"]',
			rpm_limit INTEGER NOT NULL DEFAULT 0,
			max_queue INTEGER NOT NULL DEFAULT 0,
			log_content INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS api_credentials (
			id TEXT PRIMARY KEY,
			app_id TEXT NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
			digest TEXT NOT NULL UNIQUE,
			prefix TEXT NOT NULL,
			label TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			expires_at TEXT,
			revoked_at TEXT,
			last_used_at TEXT,
			weak_ack INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_creds_app ON api_credentials(app_id)`,
		`CREATE TABLE IF NOT EXISTS users (
			id TEXT PRIMARY KEY,
			username TEXT NOT NULL UNIQUE,
			password_hash TEXT NOT NULL DEFAULT '',
			role TEXT NOT NULL DEFAULT 'viewer',
			auth_source TEXT NOT NULL DEFAULT 'local',
			oidc_sub TEXT NOT NULL DEFAULT '',
			disabled INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			last_login_at TEXT
		)`,
		`CREATE TABLE IF NOT EXISTS sessions (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			token_digest TEXT NOT NULL UNIQUE,
			csrf_token TEXT NOT NULL,
			expires_at TEXT NOT NULL,
			revoked_at TEXT,
			created_at TEXT NOT NULL,
			ip_addr TEXT NOT NULL DEFAULT '',
			user_agent TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE IF NOT EXISTS requests (
			id TEXT PRIMARY KEY,
			started_at TEXT NOT NULL,
			finished_at TEXT NOT NULL,
			app_id TEXT NOT NULL DEFAULT '',
			app_name TEXT NOT NULL DEFAULT '',
			credential_id TEXT NOT NULL DEFAULT '',
			public_model TEXT NOT NULL,
			resolved_alias TEXT NOT NULL DEFAULT '',
			virtual_model TEXT NOT NULL DEFAULT '',
			upstream_model TEXT NOT NULL DEFAULT '',
			endpoint_id TEXT NOT NULL DEFAULT '',
			backend_group TEXT NOT NULL DEFAULT '',
			policy_version INTEGER NOT NULL DEFAULT 0,
			status_code INTEGER NOT NULL DEFAULT 0,
			status_class TEXT NOT NULL DEFAULT '',
			error_class TEXT NOT NULL DEFAULT '',
			stream INTEGER NOT NULL DEFAULT 0,
			finish_reason TEXT NOT NULL DEFAULT '',
			queue_ms INTEGER NOT NULL DEFAULT 0,
			connect_ms INTEGER NOT NULL DEFAULT 0,
			prefill_ms INTEGER NOT NULL DEFAULT 0,
			decode_ms INTEGER NOT NULL DEFAULT 0,
			total_ms INTEGER NOT NULL DEFAULT 0,
			ttft_router_ms INTEGER,
			ttft_upstream_ms INTEGER,
			input_tokens INTEGER,
			cached_tokens INTEGER,
			output_tokens INTEGER,
			usage_source TEXT NOT NULL DEFAULT 'unknown',
			prefill_tps REAL,
			decode_tps REAL,
			draft_acceptance REAL,
			expert_vram_pct REAL,
			expert_pcie_pct REAL,
			route_reason_json TEXT NOT NULL DEFAULT '{}',
			retry_count INTEGER NOT NULL DEFAULT 0,
			state TEXT NOT NULL DEFAULT 'completed'
		)`,
		`CREATE INDEX IF NOT EXISTS idx_req_started ON requests(started_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_req_app ON requests(app_id, started_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_req_model ON requests(public_model, started_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_req_endpoint ON requests(endpoint_id, started_at DESC)`,
		`CREATE TABLE IF NOT EXISTS request_attempts (
			id TEXT PRIMARY KEY,
			request_id TEXT NOT NULL REFERENCES requests(id) ON DELETE CASCADE,
			attempt_num INTEGER NOT NULL,
			endpoint_id TEXT NOT NULL,
			backend_group TEXT NOT NULL,
			upstream_model TEXT NOT NULL,
			alias_name TEXT NOT NULL,
			started_at TEXT NOT NULL,
			finished_at TEXT NOT NULL,
			status_code INTEGER NOT NULL DEFAULT 0,
			error_class TEXT NOT NULL DEFAULT '',
			queue_ms INTEGER NOT NULL DEFAULT 0,
			connect_ms INTEGER NOT NULL DEFAULT 0,
			total_ms INTEGER NOT NULL DEFAULT 0,
			decision_reason TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX IF NOT EXISTS idx_att_req ON request_attempts(request_id)`,
		`CREATE TABLE IF NOT EXISTS audit_events (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			created_at TEXT NOT NULL,
			actor TEXT NOT NULL,
			action TEXT NOT NULL,
			target_type TEXT NOT NULL,
			target_id TEXT NOT NULL,
			summary TEXT NOT NULL,
			metadata_json TEXT NOT NULL DEFAULT '{}'
		)`,
		`CREATE INDEX IF NOT EXISTS idx_audit_created ON audit_events(created_at DESC)`,
		`CREATE TABLE IF NOT EXISTS settings (
			key TEXT PRIMARY KEY,
			value_json TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS hardware_samples (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			sampled_at TEXT NOT NULL,
			total_power_w REAL NOT NULL DEFAULT 0,
			cpu_pct REAL NOT NULL DEFAULT 0,
			mem_used_mib INTEGER NOT NULL DEFAULT 0,
			mem_total_mib INTEGER NOT NULL DEFAULT 0,
			gpus_json TEXT NOT NULL DEFAULT '[]'
		)`,
		`CREATE INDEX IF NOT EXISTS idx_hw_sampled ON hardware_samples(sampled_at ASC)`,
		`CREATE TABLE IF NOT EXISTS power_hourly (
			hour_utc TEXT PRIMARY KEY,
			kwh REAL NOT NULL DEFAULT 0,
			cost REAL NOT NULL DEFAULT 0,
			peak_power_w REAL NOT NULL DEFAULT 0,
			tier_name TEXT NOT NULL DEFAULT '',
			rate_per_kwh REAL NOT NULL DEFAULT 0,
			gpu_json TEXT NOT NULL DEFAULT '{}',
			samples INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS stats_hourly (
			hour_utc TEXT NOT NULL,
			app_name TEXT NOT NULL DEFAULT '',
			endpoint_id TEXT NOT NULL DEFAULT '',
			virtual_model TEXT NOT NULL DEFAULT '',
			resolved_alias TEXT NOT NULL DEFAULT '',
			upstream_model TEXT NOT NULL DEFAULT '',
			requests INTEGER NOT NULL DEFAULT 0,
			success_count INTEGER NOT NULL DEFAULT 0,
			error_count INTEGER NOT NULL DEFAULT 0,
			canceled_count INTEGER NOT NULL DEFAULT 0,
			interrupted_count INTEGER NOT NULL DEFAULT 0,
			input_tokens INTEGER NOT NULL DEFAULT 0,
			cached_tokens INTEGER NOT NULL DEFAULT 0,
			output_tokens INTEGER NOT NULL DEFAULT 0,
			api_savings_usd REAL NOT NULL DEFAULT 0,
			api_savings_in_usd REAL NOT NULL DEFAULT 0,
			api_savings_out_usd REAL NOT NULL DEFAULT 0,
			PRIMARY KEY (hour_utc, app_name, endpoint_id, virtual_model, resolved_alias, upstream_model)
		)`,
		`CREATE TABLE IF NOT EXISTS request_contents (
			request_id TEXT PRIMARY KEY REFERENCES requests(id) ON DELETE CASCADE,
			prompt_preview TEXT NOT NULL DEFAULT '',
			response_preview TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		)`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("migration failed: %w", err)
		}
	}
	// Safe additive column migration for existing v0.1.x–v0.2.1 databases.
	_, _ = s.db.Exec(`ALTER TABLE api_credentials ADD COLUMN key_enc TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE apps ADD COLUMN tpm_limit INTEGER NOT NULL DEFAULT 0`)
	_, _ = s.db.Exec(`ALTER TABLE apps ADD COLUMN daily_token_limit INTEGER NOT NULL DEFAULT 0`)
	_, _ = s.db.Exec(`ALTER TABLE stats_hourly ADD COLUMN api_savings_in_usd REAL NOT NULL DEFAULT 0`)
	_, _ = s.db.Exec(`ALTER TABLE stats_hourly ADD COLUMN api_savings_out_usd REAL NOT NULL DEFAULT 0`)
	_, _ = s.db.Exec(`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES (1, ?)`, time.Now().UTC().Format(time.RFC3339))
	return nil
}

// markInterruptedRequests marks any previously running requests as interrupted on startup.
func (s *Store) markInterruptedRequests() {
	_, _ = s.db.Exec(`UPDATE requests SET state='interrupted', error_class='router_restart' WHERE state='running'`)
}

func (s *Store) writerLoop() {
	defer s.wg.Done()
	batch := make([]logItem, 0, 32)
	flushTicker := time.NewTicker(250 * time.Millisecond)
	defer flushTicker.Stop()

	flush := func() {
		if len(batch) == 0 {
			return
		}
		if err := s.writeBatch(batch); err != nil {
			s.degrad.Store(true)
			s.lastErr.Store(err.Error())
		} else {
			s.degrad.Store(false)
			s.lastErr.Store("")
		}
		batch = batch[:0]
	}

	for {
		select {
		case item := <-s.logCh:
			batch = append(batch, item)
			if len(batch) >= 32 {
				flush()
			}
		case <-flushTicker.C:
			flush()
		case <-s.stopCh:
			for {
				select {
				case item := <-s.logCh:
					batch = append(batch, item)
				default:
					flush()
					return
				}
			}
		}
	}
}

func (s *Store) writeBatch(items []logItem) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	reqStmt, err := tx.Prepare(`INSERT OR REPLACE INTO requests (
		id, started_at, finished_at, app_id, app_name, credential_id,
		public_model, resolved_alias, virtual_model, upstream_model, endpoint_id, backend_group,
		policy_version, status_code, status_class, error_class, stream, finish_reason,
		queue_ms, connect_ms, prefill_ms, decode_ms, total_ms,
		ttft_router_ms, ttft_upstream_ms,
		input_tokens, cached_tokens, output_tokens, usage_source,
		prefill_tps, decode_tps, draft_acceptance, expert_vram_pct, expert_pcie_pct,
		route_reason_json, retry_count, state
	) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer reqStmt.Close()

	attStmt, err := tx.Prepare(`INSERT OR REPLACE INTO request_attempts (
		id, request_id, attempt_num, endpoint_id, backend_group, upstream_model, alias_name,
		started_at, finished_at, status_code, error_class, queue_ms, connect_ms, total_ms, decision_reason
	) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer attStmt.Close()

	// Pass 1: insert all parent request rows before any attempt rows so foreign keys never fail.
	for _, it := range items {
		if it.req != nil {
			r := it.req
			streamInt := 0
			if r.Stream {
				streamInt = 1
			}
			_, err = reqStmt.Exec(
				r.ID, r.StartedAt, r.FinishedAt, r.AppID, r.AppName, r.CredentialID,
				r.PublicModel, r.ResolvedAlias, r.VirtualModel, r.UpstreamModel, r.EndpointID, r.BackendGroup,
				r.PolicyVersion, r.StatusCode, r.StatusClass, r.ErrorClass, streamInt, r.FinishReason,
				r.QueueMS, r.ConnectMS, r.PrefillMS, r.DecodeMS, r.TotalMS,
				r.TTFTRouterMS, r.TTFTUpstreamMS,
				r.InputTokens, r.CachedTokens, r.OutputTokens, r.UsageSource,
				r.PrefillTPS, r.DecodeTPS, r.DraftAcceptance, r.ExpertVRAMPct, r.ExpertPCIePct,
				r.RouteReasonJSON, r.RetryCount, r.State,
			)
			if err != nil {
				return err
			}
		}
	}
	// Pass 2: insert child attempt rows.
	for _, it := range items {
		if it.att != nil {
			a := it.att
			_, err = attStmt.Exec(
				a.ID, a.RequestID, a.AttemptNum, a.EndpointID, a.BackendGroup, a.UpstreamModel, a.AliasName,
				a.StartedAt, a.FinishedAt, a.StatusCode, a.ErrorClass, a.QueueMS, a.ConnectMS, a.TotalMS, a.DecisionReason,
			)
			if err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// RecordRequest enqueues a request record for batched async persistence.
func (s *Store) RecordRequest(rec proxy.RequestRecord) {
	select {
	case s.logCh <- logItem{req: &rec}:
	default:
		s.dropped.Add(1)
		s.degrad.Store(true)
	}
}

// RecordAttempt enqueues an attempt record for batched async persistence.
func (s *Store) RecordAttempt(att proxy.AttemptRecord) {
	select {
	case s.logCh <- logItem{att: &att}:
	default:
		s.dropped.Add(1)
	}
}

// FlushSync drains the async writer queue synchronously (useful for tests/shutdown).
func (s *Store) FlushSync() {
	for len(s.logCh) > 0 {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
}

// LoadLatestSnapshot loads the newest validated config snapshot, or nil if none exists.
func (s *Store) LoadLatestSnapshot() (*config.Snapshot, error) {
	var raw string
	err := s.db.QueryRow(`SELECT snapshot_json FROM config_snapshots ORDER BY version DESC LIMIT 1`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var snap config.Snapshot
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		return nil, err
	}
	return &snap, nil
}

// SaveSnapshot saves a validated snapshot with optimistic version checking.
func (s *Store) SaveSnapshot(snap *config.Snapshot, expectedVersion int64, actor, note string) (*config.Snapshot, error) {
	if err := snap.Validate(); err != nil {
		return nil, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var current int64
	err = tx.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM config_snapshots`).Scan(&current)
	if err != nil {
		return nil, err
	}
	if expectedVersion >= 0 && current != expectedVersion {
		return nil, fmt.Errorf("%w: expected version %d, current is %d", ErrConflict, expectedVersion, current)
	}
	next := current + 1
	cp := *snap
	cp.Version = next
	cp.UpdatedAt = time.Now().UTC()
	b, err := json.Marshal(&cp)
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(`INSERT INTO config_snapshots(version, snapshot_json, created_by, note, created_at) VALUES (?,?,?,?,?)`,
		next, string(b), actor, note, cp.UpdatedAt.Format(time.RFC3339))
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &cp, nil
}

// --- Apps & Credentials ---

func (s *Store) ListApps() ([]App, error) {
	rows, err := s.db.Query(`SELECT id, name, description, enabled, labels_json, allowed_models_json, rpm_limit, tpm_limit, daily_token_limit, max_queue, log_content, created_at, updated_at FROM apps ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []App
	for rows.Next() {
		var a App
		var en, lc int
		var labelsJ, allowedJ string
		if err := rows.Scan(&a.ID, &a.Name, &a.Description, &en, &labelsJ, &allowedJ, &a.RPMLimit, &a.TPMLimit, &a.DailyTokenLimit, &a.MaxQueue, &lc, &a.CreatedAt, &a.UpdatedAt); err != nil {
			return nil, err
		}
		a.Enabled = en == 1
		a.LogContent = lc == 1
		_ = json.Unmarshal([]byte(labelsJ), &a.Labels)
		_ = json.Unmarshal([]byte(allowedJ), &a.AllowedModels)
		out = append(out, a)
	}
	if out == nil {
		out = []App{}
	}
	return out, nil
}

func (s *Store) UpsertApp(a App) (App, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	if a.ID == "" {
		a.ID = randID("app")
		a.CreatedAt = now
	}
	if a.CreatedAt == "" {
		a.CreatedAt = now
	}
	a.UpdatedAt = now
	if a.Labels == nil {
		a.Labels = []string{}
	}
	if len(a.AllowedModels) == 0 {
		a.AllowedModels = []string{"*"}
	}
	lb, _ := json.Marshal(a.Labels)
	ab, _ := json.Marshal(a.AllowedModels)
	en := 0
	if a.Enabled {
		en = 1
	}
	lc := 0
	if a.LogContent {
		lc = 1
	}
	_, err := s.db.Exec(`INSERT INTO apps(id, name, description, enabled, labels_json, allowed_models_json, rpm_limit, tpm_limit, daily_token_limit, max_queue, log_content, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, description=excluded.description, enabled=excluded.enabled,
		labels_json=excluded.labels_json, allowed_models_json=excluded.allowed_models_json,
		rpm_limit=excluded.rpm_limit, tpm_limit=excluded.tpm_limit, daily_token_limit=excluded.daily_token_limit,
		max_queue=excluded.max_queue, log_content=excluded.log_content, updated_at=excluded.updated_at`,
		a.ID, a.Name, a.Description, en, string(lb), string(ab), a.RPMLimit, a.TPMLimit, a.DailyTokenLimit, a.MaxQueue, lc, a.CreatedAt, a.UpdatedAt)
	return a, err
}

func (s *Store) DeleteApp(id string) error {
	_, err := s.db.Exec(`DELETE FROM apps WHERE id=?`, id)
	return err
}

func (s *Store) CreateCredential(c Credential) (Credential, error) {
	if c.ID == "" {
		c.ID = randID("cred")
	}
	if c.CreatedAt == "" {
		c.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	wa := 0
	if c.WeakAck {
		wa = 1
	}
	_, err := s.db.Exec(`INSERT INTO api_credentials(id, app_id, digest, key_enc, prefix, label, created_at, expires_at, revoked_at, last_used_at, weak_ack)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		c.ID, c.AppID, c.Digest, c.KeyEnc, c.Prefix, c.Label, c.CreatedAt, c.ExpiresAt, c.RevokedAt, c.LastUsedAt, wa)
	c.HasReveal = c.KeyEnc != ""
	return c, err
}

func (s *Store) ListCredentials(appID string) ([]Credential, error) {
	q := `SELECT id, app_id, prefix, label, created_at, expires_at, revoked_at, last_used_at, weak_ack, (key_enc != '') FROM api_credentials`
	var args []any
	if appID != "" {
		q += ` WHERE app_id=?`
		args = append(args, appID)
	}
	q += ` ORDER BY created_at DESC`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Credential
	for rows.Next() {
		var c Credential
		var wa, hr int
		if err := rows.Scan(&c.ID, &c.AppID, &c.Prefix, &c.Label, &c.CreatedAt, &c.ExpiresAt, &c.RevokedAt, &c.LastUsedAt, &wa, &hr); err != nil {
			return nil, err
		}
		c.WeakAck = wa == 1
		c.HasReveal = hr == 1
		out = append(out, c)
	}
	if out == nil {
		out = []Credential{}
	}
	return out, nil
}

// GetCredentialEncryptedKey returns the encrypted key ciphertext for admin reveal.
func (s *Store) GetCredentialEncryptedKey(credID string) (string, error) {
	var enc string
	err := s.db.QueryRow(`SELECT key_enc FROM api_credentials WHERE id=?`, credID).Scan(&enc)
	return enc, err
}

func (s *Store) RevokeCredential(credID string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.Exec(`UPDATE api_credentials SET revoked_at=? WHERE id=?`, now, credID)
	return err
}

// DeleteCredential permanently removes an API credential row from SQLite.
func (s *Store) DeleteCredential(credID string) error {
	_, err := s.db.Exec(`DELETE FROM api_credentials WHERE id=?`, credID)
	return err
}

// LookupAppByKeyDigest validates a credential digest and returns its owning App and Credential ID.
func (s *Store) LookupAppByKeyDigest(digest string) (App, string, bool) {
	var a App
	var credID string
	var en int
	var allowedJ, labelsJ string
	var expiresAt, revokedAt sql.NullString
	err := s.db.QueryRow(`SELECT a.id, a.name, a.enabled, a.labels_json, a.allowed_models_json, a.rpm_limit, a.tpm_limit, a.daily_token_limit, c.id, c.expires_at, c.revoked_at
		FROM api_credentials c
		JOIN apps a ON a.id = c.app_id
		WHERE c.digest = ?`, digest).Scan(&a.ID, &a.Name, &en, &labelsJ, &allowedJ, &a.RPMLimit, &a.TPMLimit, &a.DailyTokenLimit, &credID, &expiresAt, &revokedAt)
	if err != nil {
		return App{}, "", false
	}
	if en != 1 || revokedAt.Valid {
		return App{}, "", false
	}
	if expiresAt.Valid && expiresAt.String != "" {
		if t, err := time.Parse(time.RFC3339, expiresAt.String); err == nil && time.Now().UTC().After(t) {
			return App{}, "", false
		}
	}
	a.Enabled = true
	_ = json.Unmarshal([]byte(labelsJ), &a.Labels)
	_ = json.Unmarshal([]byte(allowedJ), &a.AllowedModels)
	if len(a.AllowedModels) == 0 {
		a.AllowedModels = []string{"*"}
	}
	go func() {
		_, _ = s.db.Exec(`UPDATE api_credentials SET last_used_at=? WHERE id=?`, time.Now().UTC().Format(time.RFC3339), credID)
	}()
	return a, credID, true
}

// --- Users & Sessions ---

func (s *Store) CountUsers() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

func (s *Store) CreateUser(u User) (User, error) {
	if u.ID == "" {
		u.ID = randID("usr")
	}
	if u.CreatedAt == "" {
		u.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	dis := 0
	if u.Disabled {
		dis = 1
	}
	_, err := s.db.Exec(`INSERT INTO users(id, username, password_hash, role, auth_source, oidc_sub, disabled, created_at) VALUES (?,?,?,?,?,?,?,?)`,
		u.ID, u.Username, u.PasswordHash, u.Role, u.AuthSource, u.OIDCSub, dis, u.CreatedAt)
	return u, err
}

func (s *Store) GetUserByUsername(username string) (User, error) {
	var u User
	var dis int
	var lastLogin sql.NullString
	err := s.db.QueryRow(`SELECT id, username, password_hash, role, auth_source, oidc_sub, disabled, created_at, last_login_at FROM users WHERE username=?`, username).
		Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role, &u.AuthSource, &u.OIDCSub, &dis, &u.CreatedAt, &lastLogin)
	if err != nil {
		return User{}, err
	}
	u.Disabled = dis == 1
	if lastLogin.Valid {
		v := lastLogin.String
		u.LastLoginAt = &v
	}
	return u, nil
}

// UpsertOIDCUser creates or updates a user linked to an OIDC provider subject.
func (s *Store) UpsertOIDCUser(sub, username, role string) (User, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	if u, err := s.GetUserByUsername(username); err == nil {
		_, err = s.db.Exec(`UPDATE users SET oidc_sub=?, role=?, auth_source='oidc', last_login_at=? WHERE id=?`, sub, role, now, u.ID)
		u.OIDCSub = sub
		u.Role = role
		u.AuthSource = "oidc"
		return u, err
	}
	u := User{
		ID:         randID("usr"),
		Username:   username,
		Role:       role,
		AuthSource: "oidc",
		OIDCSub:    sub,
		CreatedAt:  now,
	}
	_, err := s.db.Exec(`INSERT INTO users(id, username, password_hash, role, auth_source, oidc_sub, disabled, created_at, last_login_at) VALUES (?,?,?,?,?,?,?,?,?)`,
		u.ID, u.Username, "", u.Role, "oidc", u.OIDCSub, 0, now, now)
	return u, err
}

func (s *Store) CreateSession(sess Session, ip, ua string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := s.db.Exec(`INSERT INTO sessions(id, user_id, token_digest, csrf_token, expires_at, created_at, ip_addr, user_agent) VALUES (?,?,?,?,?,?,?,?)`,
		sess.ID, sess.UserID, sess.TokenDigest, sess.CSRFToken, sess.ExpiresAt.UTC().Format(time.RFC3339), now, ip, ua)
	return err
}

func (s *Store) GetSessionByDigest(digest string) (Session, bool) {
	var sess Session
	var exp string
	var rev sql.NullString
	var dis int
	err := s.db.QueryRow(`SELECT s.id, s.user_id, u.username, u.role, u.disabled, s.token_digest, s.csrf_token, s.expires_at, s.revoked_at
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_digest=?`, digest).
		Scan(&sess.ID, &sess.UserID, &sess.Username, &sess.Role, &dis, &sess.TokenDigest, &sess.CSRFToken, &exp, &rev)
	if err != nil || dis == 1 || rev.Valid {
		return Session{}, false
	}
	t, err := time.Parse(time.RFC3339, exp)
	if err != nil || time.Now().UTC().After(t) {
		return Session{}, false
	}
	sess.ExpiresAt = t
	return sess, true
}

func (s *Store) RevokeSession(digest string) error {
	_, err := s.db.Exec(`UPDATE sessions SET revoked_at=? WHERE token_digest=?`, time.Now().UTC().Format(time.RFC3339), digest)
	return err
}

// --- Audit ---

func (s *Store) AddAudit(actor, action, targetType, targetID, summary string, meta map[string]any) {
	mb := "{}"
	if meta != nil {
		if b, err := json.Marshal(meta); err == nil {
			mb = string(b)
		}
	}
	_, _ = s.db.Exec(`INSERT INTO audit_events(created_at, actor, action, target_type, target_id, summary, metadata_json) VALUES (?,?,?,?,?,?,?)`,
		time.Now().UTC().Format(time.RFC3339), actor, action, targetType, targetID, summary, mb)
}

func (s *Store) ListAudit(limit int) ([]AuditEvent, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.Query(`SELECT id, created_at, actor, action, target_type, target_id, summary, metadata_json FROM audit_events ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditEvent
	for rows.Next() {
		var e AuditEvent
		if err := rows.Scan(&e.ID, &e.CreatedAt, &e.Actor, &e.Action, &e.TargetType, &e.TargetID, &e.Summary, &e.Metadata); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if out == nil {
		out = []AuditEvent{}
	}
	return out, nil
}

// --- Request Queries & Honest Aggregates ---

func (s *Store) QueryRequests(f RequestFilter) ([]proxy.RequestRecord, int64, error) {
	where, args := buildWhere(f)
	var total int64
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM requests`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}
	sortCol := "started_at"
	switch f.SortBy {
	case "total_ms", "input_tokens", "output_tokens", "status_code", "decode_tps", "prefill_tps", "ttft_router_ms":
		sortCol = f.SortBy
	}
	sortDir := "DESC"
	if strings.EqualFold(f.SortDir, "asc") {
		sortDir = "ASC"
	}

	q := fmt.Sprintf(`SELECT id, started_at, finished_at, app_id, app_name, credential_id,
		public_model, resolved_alias, virtual_model, upstream_model, endpoint_id, backend_group,
		policy_version, status_code, status_class, error_class, stream, finish_reason,
		queue_ms, connect_ms, prefill_ms, decode_ms, total_ms,
		ttft_router_ms, ttft_upstream_ms,
		input_tokens, cached_tokens, output_tokens, usage_source,
		prefill_tps, decode_tps, draft_acceptance, expert_vram_pct, expert_pcie_pct,
		route_reason_json, retry_count, state
		FROM requests %s ORDER BY %s %s LIMIT ? OFFSET ?`, where, sortCol, sortDir)
	qArgs := append(append([]any{}, args...), limit, offset)
	rows, err := s.db.Query(q, qArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []proxy.RequestRecord
	for rows.Next() {
		var r proxy.RequestRecord
		var streamInt int
		var ttftR, ttftU sql.NullInt64
		var inTok, caTok, outTok sql.NullInt64
		var pTPS, dTPS, draft, evram, epcie sql.NullFloat64
		err := rows.Scan(
			&r.ID, &r.StartedAt, &r.FinishedAt, &r.AppID, &r.AppName, &r.CredentialID,
			&r.PublicModel, &r.ResolvedAlias, &r.VirtualModel, &r.UpstreamModel, &r.EndpointID, &r.BackendGroup,
			&r.PolicyVersion, &r.StatusCode, &r.StatusClass, &r.ErrorClass, &streamInt, &r.FinishReason,
			&r.QueueMS, &r.ConnectMS, &r.PrefillMS, &r.DecodeMS, &r.TotalMS,
			&ttftR, &ttftU,
			&inTok, &caTok, &outTok, &r.UsageSource,
			&pTPS, &dTPS, &draft, &evram, &epcie,
			&r.RouteReasonJSON, &r.RetryCount, &r.State,
		)
		if err != nil {
			return nil, 0, err
		}
		r.Stream = streamInt == 1
		if ttftR.Valid {
			v := ttftR.Int64
			r.TTFTRouterMS = &v
		}
		if ttftU.Valid {
			v := ttftU.Int64
			r.TTFTUpstreamMS = &v
		}
		if inTok.Valid {
			v := int(inTok.Int64)
			r.InputTokens = &v
		}
		if caTok.Valid {
			v := int(caTok.Int64)
			r.CachedTokens = &v
		}
		if outTok.Valid {
			v := int(outTok.Int64)
			r.OutputTokens = &v
		}
		if pTPS.Valid {
			v := pTPS.Float64
			r.PrefillTPS = &v
		}
		if dTPS.Valid {
			v := dTPS.Float64
			r.DecodeTPS = &v
		}
		if draft.Valid {
			v := draft.Float64
			r.DraftAcceptance = &v
		}
		if evram.Valid {
			v := evram.Float64
			r.ExpertVRAMPct = &v
		}
		if epcie.Valid {
			v := epcie.Float64
			r.ExpertPCIePct = &v
		}
		out = append(out, r)
	}
	if out == nil {
		out = []proxy.RequestRecord{}
	}
	return out, total, nil
}

func (s *Store) ComputeStats(f RequestFilter) (StatsSummary, error) {
	where, args := buildWhere(f)
	var st StatsSummary

	rows, err := s.db.Query(`SELECT status_class, state, total_ms, ttft_router_ms, input_tokens, cached_tokens, output_tokens, prefill_tps, decode_tps, app_name, COALESCE(NULLIF(upstream_model, ''), public_model), virtual_model, resolved_alias, endpoint_id
		FROM requests`+where, args...)
	if err != nil {
		return st, err
	}
	defer rows.Close()

	var durs, ttfts, pTPSs, dTPSs []float64
	byApp := map[string]*GroupBreakdown{}
	byModel := map[string]*GroupBreakdown{}
	byVirtual := map[string]*GroupBreakdown{}
	byAlias := map[string]*GroupBreakdown{}
	byEP := map[string]*GroupBreakdown{}

	addGroup := func(m map[string]*GroupBreakdown, k string, inT, outT, caT int64, isErr bool) {
		if k == "" {
			k = "(none)"
		}
		g, ok := m[k]
		if !ok {
			g = &GroupBreakdown{Key: k}
			m[k] = g
		}
		g.Requests++
		g.InputTokens += inT
		g.OutputTokens += outT
		g.CachedTokens += caT
		if isErr {
			g.Errors++
		}
	}

	for rows.Next() {
		var sc, state, appName, model, vModel, rAlias, ep string
		var totalMS int64
		var ttftR, inTok, caTok, outTok sql.NullInt64
		var pTPS, dTPS sql.NullFloat64
		if err := rows.Scan(&sc, &state, &totalMS, &ttftR, &inTok, &caTok, &outTok, &pTPS, &dTPS, &appName, &model, &vModel, &rAlias, &ep); err != nil {
			return st, err
		}
		st.TotalRequests++
		isErr := sc == "4xx" || sc == "5xx" || state == "error"
		switch {
		case state == "canceled":
			st.CanceledCount++
		case state == "interrupted":
			st.InterruptedCount++
		case isErr:
			st.ErrorCount++
		default:
			st.SuccessCount++
		}
		var inV, caV, outV int64
		if inTok.Valid {
			inV = inTok.Int64
			st.InputTokens += inV
		} else {
			st.UnknownUsageCnt++
		}
		if caTok.Valid {
			caV = caTok.Int64
			st.CachedTokens += caV
		}
		if outTok.Valid {
			outV = outTok.Int64
			st.OutputTokens += outV
		}
		durs = append(durs, float64(totalMS))
		if ttftR.Valid {
			ttfts = append(ttfts, float64(ttftR.Int64))
		}
		if pTPS.Valid {
			pTPSs = append(pTPSs, pTPS.Float64)
		}
		if dTPS.Valid {
			dTPSs = append(dTPSs, dTPS.Float64)
		}
		addGroup(byApp, appName, inV, outV, caV, isErr)
		addGroup(byModel, model, inV, outV, caV, isErr)
		if vModel != "" {
			addGroup(byVirtual, vModel, inV, outV, caV, isErr)
		}
		if rAlias != "" {
			addGroup(byAlias, rAlias, inV, outV, caV, isErr)
		}
		addGroup(byEP, ep, inV, outV, caV, isErr)
	}

	st.DurationP50MS = percentile(durs, 0.50)
	st.DurationP95MS = percentile(durs, 0.95)
	st.DurationP99MS = percentile(durs, 0.99)
	if len(ttfts) > 0 {
		p50 := percentile(ttfts, 0.50)
		p95 := percentile(ttfts, 0.95)
		p99 := percentile(ttfts, 0.99)
		st.TTFTP50MS, st.TTFTP95MS, st.TTFTP99MS = &p50, &p95, &p99
	}
	if len(dTPSs) > 0 {
		med := percentile(dTPSs, 0.50)
		st.DecodeTPSMedian = &med
	}
	if len(pTPSs) > 0 {
		med := percentile(pTPSs, 0.50)
		st.PrefillTPSMedian = &med
	}
	st.ByApp = sortedBreakdowns(byApp)
	st.ByModel = sortedBreakdowns(byModel)
	st.ByVirtualModel = sortedBreakdowns(byVirtual)
	st.ByAlias = sortedBreakdowns(byAlias)
	st.ByEndpoint = sortedBreakdowns(byEP)
	// Build hourly time-series buckets for Statistics graphs (Requests & Total Tokens over time).
	tsRows, tsErr := s.db.Query(`SELECT substr(started_at, 1, 13) AS bkt, COUNT(*), COALESCE(SUM(input_tokens), 0), COALESCE(SUM(output_tokens), 0)
		FROM requests`+where+` GROUP BY bkt ORDER BY bkt ASC LIMIT 500`, args...)
	if tsErr == nil {
		defer tsRows.Close()
		for tsRows.Next() {
			var tb TimeBucket
			if tsRows.Scan(&tb.Bucket, &tb.Requests, &tb.InputTokens, &tb.OutputTokens) == nil {
				st.TimeSeries = append(st.TimeSeries, tb)
			}
		}
	}
	if st.TimeSeries == nil {
		st.TimeSeries = []TimeBucket{}
	}
	// Rough illustrative API savings estimate ($0.15/M input, $0.60/M output)
	st.EstimatedCostUSD = (float64(st.InputTokens)/1_000_000)*0.15 + (float64(st.OutputTokens)/1_000_000)*0.60
	return st, nil
}

// ComputeModelTokensSince returns input/output token totals grouped by resolved upstream/public model since an RFC3339 timestamp.
func (s *Store) ComputeModelTokensSince(since string) (map[string][2]int64, error) {
	rows, err := s.db.Query(`SELECT COALESCE(NULLIF(upstream_model, ''), public_model), COALESCE(SUM(input_tokens), 0), COALESCE(SUM(output_tokens), 0)
		FROM requests WHERE started_at >= ? GROUP BY 1`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][2]int64{}
	for rows.Next() {
		var key string
		var inTok, outTok int64
		if err := rows.Scan(&key, &inTok, &outTok); err != nil {
			return nil, err
		}
		if key != "" {
			out[key] = [2]int64{inTok, outTok}
		}
	}
	return out, nil
}

// Backup performs an online consistent SQLite backup using VACUUM INTO (includes WAL state).
func (s *Store) Backup(ctx context.Context, destPath string) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0o750); err != nil {
		return err
	}
	_ = os.Remove(destPath)
	_, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, destPath)
	return err
}

// RestoreFromFile replaces the live SQLite database with the given backup file and reopens it.
func (s *Store) RestoreFromFile(srcPath string) error {
	info, err := os.Stat(srcPath)
	if err != nil {
		return fmt.Errorf("backup file not found: %w", err)
	}
	if info.Size() < 1024 {
		return fmt.Errorf("backup file appears too small or corrupted")
	}
	// Quick SQLite header check.
	f, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	hdr := make([]byte, 16)
	_, rErr := f.Read(hdr)
	_ = f.Close()
	if rErr != nil || string(hdr) != "SQLite format 3\x00" {
		return fmt.Errorf("invalid SQLite backup file")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	tmpPath := s.path + ".restore-tmp"
	srcData, err := os.ReadFile(srcPath)
	if err != nil {
		return err
	}
	if err := os.WriteFile(tmpPath, srcData, 0o640); err != nil {
		return err
	}
	_ = s.db.Close()
	_ = os.Remove(s.path + "-wal")
	_ = os.Remove(s.path + "-shm")
	if err := os.Rename(tmpPath, s.path); err != nil {
		return err
	}
	db, err := sql.Open("sqlite", s.path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)")
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(4)
	s.db = db
	return nil
}

// Checkpoint runs a passive WAL checkpoint.
func (s *Store) Checkpoint() error {
	_, err := s.db.Exec(`PRAGMA wal_checkpoint(PASSIVE)`)
	return err
}

// Prune removes request and hardware sample rows older than retentionDays.
func (s *Store) Prune(retentionDays int) (int64, error) {
	if retentionDays <= 0 {
		return 0, nil
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -retentionDays).Format(time.RFC3339)
	res, err := s.db.Exec(`DELETE FROM requests WHERE started_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	_, _ = s.db.Exec(`DELETE FROM hardware_samples WHERE sampled_at < ?`, time.Now().UTC().Add(-24*time.Hour).Format(time.RFC3339))
	return res.RowsAffected()
}

// SaveRequestContent stores an optional redacted prompt/response preview (only when app log_content=true).
func (s *Store) SaveRequestContent(requestID, promptPreview, responsePreview string) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO request_contents(request_id, prompt_preview, response_preview, created_at) VALUES (?,?,?,?)`,
		requestID, promptPreview, responsePreview, time.Now().UTC().Format(time.RFC3339))
	return err
}

// GetRequestContent returns optional stored prompt/response previews for one request.
func (s *Store) GetRequestContent(requestID string) (promptPreview, responsePreview string, ok bool) {
	err := s.db.QueryRow(`SELECT prompt_preview, response_preview FROM request_contents WHERE request_id=?`, requestID).
		Scan(&promptPreview, &responsePreview)
	if err != nil {
		return "", "", false
	}
	return promptPreview, responsePreview, true
}

// RecordHardwareSample inserts a GPU/system/power sample into SQLite.
func (s *Store) RecordHardwareSample(sample sysinfo.HardwareSample) error {
	_, err := s.db.Exec(`INSERT INTO hardware_samples(sampled_at, total_power_w, cpu_pct, mem_used_mib, mem_total_mib, gpus_json) VALUES (?,?,?,?,?,?)`,
		sample.SampledAt.UTC().Format(time.RFC3339),
		sample.TotalPowerW,
		sample.CPUPct,
		sample.MemUsedMiB,
		sample.MemTotalMiB,
		sample.GPUsJSON,
	)
	return err
}

// QueryHardwareSamples retrieves ordered hardware samples in [from, to].
func (s *Store) QueryHardwareSamples(fromISO, toISO string, maxRows int) ([]sysinfo.HardwareSample, error) {
	var clauses []string
	var args []any
	if fromISO != "" {
		clauses = append(clauses, "sampled_at >= ?")
		args = append(args, fromISO)
	}
	if toISO != "" {
		clauses = append(clauses, "sampled_at <= ?")
		args = append(args, toISO)
	}
	where := ""
	if len(clauses) > 0 {
		where = " WHERE " + strings.Join(clauses, " AND ")
	}
	q := `SELECT sampled_at, total_power_w, cpu_pct, mem_used_mib, mem_total_mib, gpus_json FROM hardware_samples` + where + ` ORDER BY sampled_at DESC`
	if maxRows > 0 {
		q += fmt.Sprintf(" LIMIT %d", maxRows)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []sysinfo.HardwareSample
	for rows.Next() {
		var ts string
		var hs sysinfo.HardwareSample
		if err := rows.Scan(&ts, &hs.TotalPowerW, &hs.CPUPct, &hs.MemUsedMiB, &hs.MemTotalMiB, &hs.GPUsJSON); err != nil {
			return nil, err
		}
		if t, err := time.Parse(time.RFC3339, ts); err == nil {
			hs.SampledAt = t
		}
		out = append(out, hs)
	}
	// Reverse back to ascending chronological order for charts and power integration.
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	if out == nil {
		out = []sysinfo.HardwareSample{}
	}
	return out, nil
}

func buildWhere(f RequestFilter) (string, []any) {
	var clauses []string
	var args []any
	if f.From != "" {
		clauses = append(clauses, "started_at >= ?")
		args = append(args, f.From)
	}
	if f.To != "" {
		clauses = append(clauses, "started_at <= ?")
		args = append(args, f.To)
	}
	if f.AppID != "" {
		clauses = append(clauses, "app_id = ?")
		args = append(args, f.AppID)
	}
	if f.PublicModel != "" {
		clauses = append(clauses, "public_model = ?")
		args = append(args, f.PublicModel)
	}
	if f.Alias != "" {
		clauses = append(clauses, "resolved_alias = ?")
		args = append(args, f.Alias)
	}
	if f.EndpointID != "" {
		clauses = append(clauses, "endpoint_id = ?")
		args = append(args, f.EndpointID)
	}
	if f.StatusClass != "" {
		clauses = append(clauses, "status_class = ?")
		args = append(args, f.StatusClass)
	}
	if len(f.ExcludeGroups) > 0 {
		ph := make([]string, len(f.ExcludeGroups))
		for i, g := range f.ExcludeGroups {
			ph[i] = "?"
			args = append(args, g)
		}
		clauses = append(clauses, "backend_group NOT IN ("+strings.Join(ph, ",")+")")
	}
	if f.Search != "" {
		like := "%" + f.Search + "%"
		clauses = append(clauses, "(id LIKE ? OR public_model LIKE ? OR resolved_alias LIKE ? OR virtual_model LIKE ? OR upstream_model LIKE ? OR endpoint_id LIKE ? OR backend_group LIKE ? OR app_name LIKE ?)")
		args = append(args, like, like, like, like, like, like, like, like)
	}
	if len(clauses) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(clauses, " AND "), args
}

func percentile(vals []float64, p float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	cp := append([]float64(nil), vals...)
	sort.Float64s(cp)
	idx := int(math.Ceil(p*float64(len(cp)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(cp) {
		idx = len(cp) - 1
	}
	return cp[idx]
}

func sortedBreakdowns(m map[string]*GroupBreakdown) []GroupBreakdown {
	out := make([]GroupBreakdown, 0, len(m))
	for _, v := range m {
		out = append(out, *v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].OutputTokens+out[i].InputTokens != out[j].OutputTokens+out[j].InputTokens {
			return out[i].OutputTokens+out[i].InputTokens > out[j].OutputTokens+out[j].InputTokens
		}
		return out[i].Key < out[j].Key
	})
	return out
}

func randID(prefix string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return prefix + "_" + hex.EncodeToString(b)
}
