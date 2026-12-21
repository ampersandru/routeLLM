package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/routellm/routellm/internal/proxy"
)

func TestStorePersistenceHonestNullsAndBackup(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "routellm.db")
	st, err := Open(dbPath, 64)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()

	app, err := st.UpsertApp(App{Name: "Hermes", Enabled: true, AllowedModels: []string{"LLM:thinking-tools"}})
	if err != nil {
		t.Fatalf("upsert app: %v", err)
	}
	_, err = st.CreateCredential(Credential{AppID: app.ID, Digest: "digest-1", Prefix: "rlm-abc..."})
	if err != nil {
		t.Fatalf("create cred: %v", err)
	}
	found, _, ok := st.LookupAppByKeyDigest("digest-1")
	if !ok || found.ID != app.ID {
		t.Fatalf("lookup failed: ok=%v app=%v", ok, found)
	}

	// Record a request with NULL/unknown usage (must stay NULL, not 0).
	st.RecordRequest(proxy.RequestRecord{
		ID:            "req_null",
		StartedAt:     time.Now().UTC().Format(time.RFC3339Nano),
		FinishedAt:    time.Now().UTC().Format(time.RFC3339Nano),
		AppID:         app.ID,
		AppName:       app.Name,
		PublicModel:   "LLM:thinking-tools",
		ResolvedAlias: "3090:thinking-tools",
		EndpointID:    "ep-strata",
		StatusCode:    200,
		StatusClass:   "2xx",
		TotalMS:       450,
		UsageSource:   "unknown",
		State:         "completed",
	})
	st.FlushSync()

	rows, total, err := st.QueryRequests(RequestFilter{Limit: 10})
	if err != nil || total != 1 {
		t.Fatalf("query failed: total=%d err=%v", total, err)
	}
	if rows[0].InputTokens != nil || rows[0].DraftAcceptance != nil || rows[0].ExpertVRAMPct != nil {
		t.Fatalf("unknown metrics must remain nil, got %+v", rows[0])
	}

	stats, err := st.ComputeStats(RequestFilter{})
	if err != nil {
		t.Fatalf("stats failed: %v", err)
	}
	if stats.UnknownUsageCnt != 1 {
		t.Fatalf("expected unknown_usage_count=1, got %d", stats.UnknownUsageCnt)
	}

	// Online backup test
	backupPath := filepath.Join(dir, "backup.db")
	if err := st.Backup(context.Background(), backupPath); err != nil {
		t.Fatalf("backup failed: %v", err)
	}
	st2, err := Open(backupPath, 16)
	if err != nil {
		t.Fatalf("open backup failed: %v", err)
	}
	defer st2.Close()
	_, tot2, err := st2.QueryRequests(RequestFilter{Limit: 10})
	if err != nil || tot2 != 1 {
		t.Fatalf("backup missing rows: total=%d err=%v", tot2, err)
	}
}
