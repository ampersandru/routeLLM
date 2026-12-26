package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/routellm/routellm/internal/config"
	"github.com/routellm/routellm/internal/store"
)

type backupEntry struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"`   // manual | auto | ai | config-edit | pre-restore | legacy
	Format     string `json:"format"` // db | json
	SizeBytes  int64  `json:"size_bytes"`
	ModifiedAt string `json:"modified_at"`
}

func (s *Server) backupDir() string {
	dir := s.snap.Load().Storage.BackupDir
	if dir == "" {
		dir = filepath.Join(filepath.Dir(s.store.Path()), "backups")
	}
	return dir
}

func sanitizeBackupReason(reason string) string {
	reason = strings.ToLower(strings.TrimSpace(reason))
	reason = strings.ReplaceAll(reason, " ", "-")
	var b strings.Builder
	for _, r := range reason {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "manual"
	}
	return b.String()
}

func parseBackupKind(name string) string {
	low := strings.ToLower(name)
	low = strings.TrimSuffix(low, ".db")
	low = strings.TrimSuffix(low, ".json")
	for _, k := range []string{"config-edit", "pre-restore", "auto", "manual", "ai"} {
		if strings.Contains(low, "-"+k) || strings.HasSuffix(low, k) {
			return k
		}
	}
	return "legacy"
}

func parseBackupFormat(name string) string {
	if strings.HasSuffix(strings.ToLower(name), ".json") {
		return "json"
	}
	return "db"
}

// createConfigBackup writes a lightweight JSON config snapshot (keeps encrypted keys & mcp.token intact for restore).
func (s *Server) createConfigBackup(reason, actor string) (string, error) {
	dir := s.backupDir()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}
	tag := sanitizeBackupReason(reason)
	ts := time.Now().Format("2006-01-02_15-04-05")
	name := fmt.Sprintf("routellm-%s-%s.json", ts, tag)
	dest := filepath.Join(dir, name)
	snap := s.snap.Load()
	b, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(dest, b, 0o600); err != nil {
		return "", err
	}
	s.pruneBackups()
	if actor != "" {
		s.store.AddAudit(actor, "storage.backup", "backup", name, fmt.Sprintf("Created %s config backup (%s)", tag, name), nil)
	}
	return name, nil
}

// createBackup writes a full online SQLite backup (.db). For "auto", it also saves a companion .json config backup.
func (s *Server) createBackup(ctx context.Context, reason, actor string) (string, error) {
	dir := s.backupDir()
	tag := sanitizeBackupReason(reason)
	ts := time.Now().Format("2006-01-02_15-04-05")
	name := fmt.Sprintf("routellm-%s-%s.db", ts, tag)
	dest := filepath.Join(dir, name)
	if err := s.store.Backup(ctx, dest); err != nil {
		return "", err
	}
	if tag == "auto" || tag == "manual" {
		if snap := s.snap.Load(); snap != nil {
			if b, err := json.MarshalIndent(snap, "", "  "); err == nil {
				_ = os.WriteFile(filepath.Join(dir, fmt.Sprintf("routellm-%s-%s.json", ts, tag)), b, 0o600)
			}
		}
	}
	s.pruneBackups()
	if actor != "" {
		s.store.AddAudit(actor, "storage.backup", "backup", name, fmt.Sprintf("Created %s backup (%s)", tag, name), nil)
	}
	return name, nil
}

// pruneBackups enforces independent Keep Max limits per backup category (auto, manual, config-edit, ai).
// Paired .db + .json backups sharing the same base name count as 1 backup.
func (s *Server) pruneBackups() {
	sto := s.snap.Load().Storage
	limits := map[string]int{
		"auto":        sto.BackupKeepCount,
		"manual":      sto.BackupKeepManual,
		"config-edit": sto.BackupKeepEdit,
		"ai":          sto.BackupKeepAI,
	}
	dir := s.backupDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type pair struct {
		base  string
		mod   time.Time
		paths []string
	}
	byKind := map[string]map[string]*pair{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		low := strings.ToLower(e.Name())
		if !strings.HasSuffix(low, ".db") && !strings.HasSuffix(low, ".json") {
			continue
		}
		kind := parseBackupKind(e.Name())
		if limits[kind] <= 0 {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		base := strings.TrimSuffix(strings.TrimSuffix(e.Name(), ".db"), ".json")
		if byKind[kind] == nil {
			byKind[kind] = map[string]*pair{}
		}
		p, ok := byKind[kind][base]
		if !ok {
			p = &pair{base: base, mod: info.ModTime()}
			byKind[kind][base] = p
		}
		if info.ModTime().After(p.mod) {
			p.mod = info.ModTime()
		}
		p.paths = append(p.paths, filepath.Join(dir, e.Name()))
	}
	for kind, pmap := range byKind {
		keep := limits[kind]
		if keep <= 0 || len(pmap) <= keep {
			continue
		}
		list := make([]*pair, 0, len(pmap))
		for _, p := range pmap {
			list = append(list, p)
		}
		sort.Slice(list, func(i, j int) bool { return list[i].mod.After(list[j].mod) })
		for _, p := range list[keep:] {
			for _, fp := range p.paths {
				_ = os.Remove(fp)
			}
		}
	}
}

func (s *Server) maybeAutoBackup(ctx context.Context) {
	st := s.snap.Load().Storage
	if !st.AutoBackupEnabled {
		return
	}
	sched := strings.ToLower(strings.TrimSpace(st.AutoBackupSchedule))
	if sched == "" {
		sched = "daily"
	}
	now := time.Now()
	var minAge time.Duration
	switch sched {
	case "hourly":
		minAge = 55 * time.Minute
	case "weekly":
		minAge = 6*24*time.Hour + 23*time.Hour
	default: // daily
		minAge = 23 * time.Hour
	}

	if sched != "hourly" {
		target := strings.TrimSpace(st.AutoBackupTime)
		if target == "" {
			target = "03:00"
		}
		curHHMM := fmt.Sprintf("%02d:%02d", now.Hour(), now.Minute())
		if curHHMM < target {
			return
		}
	}

	dir := s.backupDir()
	var latest time.Time
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.Contains(strings.ToLower(e.Name()), "-auto.db") {
				continue
			}
			if info, err := e.Info(); err == nil && info.ModTime().After(latest) {
				latest = info.ModTime()
			}
		}
	}
	if !latest.IsZero() && now.Sub(latest) < minAge {
		return
	}
	if name, err := s.createBackup(ctx, "auto", "system"); err != nil {
		log.Printf("auto backup failed: %v", err)
	} else {
		log.Printf("auto backup created (db+config): %s", name)
	}
}

func (s *Server) handleListBackups(w http.ResponseWriter, r *http.Request, sess store.Session) {
	dir := s.backupDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, http.StatusOK, map[string]any{"dir": dir, "items": []backupEntry{}})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	items := []backupEntry{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		low := strings.ToLower(e.Name())
		if !strings.HasSuffix(low, ".db") && !strings.HasSuffix(low, ".json") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		items = append(items, backupEntry{
			Name:       e.Name(),
			Kind:       parseBackupKind(e.Name()),
			Format:     parseBackupFormat(e.Name()),
			SizeBytes:  info.Size(),
			ModifiedAt: info.ModTime().UTC().Format(time.RFC3339),
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ModifiedAt > items[j].ModifiedAt })
	writeJSON(w, http.StatusOK, map[string]any{"dir": dir, "items": items})
}

func isSafeBackupName(name string) bool {
	if name == "" || strings.Contains(name, "/") || strings.Contains(name, "\\") || strings.Contains(name, "..") {
		return false
	}
	low := strings.ToLower(name)
	return strings.HasSuffix(low, ".db") || strings.HasSuffix(low, ".json")
}

func (s *Server) handleDownloadBackup(w http.ResponseWriter, r *http.Request, sess store.Session) {
	name := r.PathValue("name")
	if !isSafeBackupName(name) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid backup filename"})
		return
	}
	target := filepath.Join(s.backupDir(), name)
	if _, err := os.Stat(target); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "backup file not found"})
		return
	}
	ct := "application/octet-stream"
	if strings.HasSuffix(strings.ToLower(name), ".json") {
		ct = "application/json"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	http.ServeFile(w, r, target)
}

func (s *Server) handleRestoreBackup(w http.ResponseWriter, r *http.Request, sess store.Session) {
	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !isSafeBackupName(body.Name) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid backup filename"})
		return
	}
	src := filepath.Join(s.backupDir(), body.Name)
	if _, err := os.Stat(src); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "backup file not found"})
		return
	}

	// Lightweight JSON config restore.
	if strings.HasSuffix(strings.ToLower(body.Name), ".json") {
		raw, err := os.ReadFile(src)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "failed to read config backup: " + err.Error()})
			return
		}
		var next config.Snapshot
		if err := json.Unmarshal(raw, &next); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid config JSON: " + err.Error()})
			return
		}
		safety, _ := s.createConfigBackup("pre-restore", sess.Username)
		prev := s.snap.Load()
		if next.MCP.Token == "••••••••" || strings.TrimSpace(next.MCP.Token) == "" {
			if prev.MCP.Token != "" && prev.MCP.Token != "••••••••" {
				next.MCP.Token = prev.MCP.Token
			}
		}
		prevKeys := map[string]string{}
		for _, pe := range prev.Endpoints {
			if pe.APIKeyEnc != "" {
				prevKeys[pe.ID] = pe.APIKeyEnc
			}
		}
		for i := range next.Endpoints {
			if next.Endpoints[i].APIKeyEnc == "" {
				if enc, ok := prevKeys[next.Endpoints[i].ID]; ok {
					next.Endpoints[i].APIKeyEnc = enc
				}
			}
		}
		saved, err := s.savePatchedSnapshot(&next, prev.Version, sess.Username, "Restore config backup "+body.Name)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "restore failed: " + err.Error()})
			return
		}
		s.store.AddAudit(sess.Username, "storage.restore", "backup", body.Name, "Restored config backup (v"+fmt.Sprintf("%d", saved.Version)+", pre-restore: "+safety+")", nil)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "restored": body.Name, "pre_restore_backup": safety, "version": saved.Version})
		return
	}

	// Full SQLite DB restore.
	safety, _ := s.createBackup(r.Context(), "pre-restore", sess.Username)
	if err := s.store.RestoreFromFile(src); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "restore failed: " + err.Error()})
		return
	}
	if restored, err := s.store.LoadLatestSnapshot(); err == nil && restored != nil {
		s.snap.Store(restored)
		s.adm.Reconfigure(restored.Groups)
		s.tel.UpdateConfig(restored.Telemetry)
	}
	s.store.AddAudit(sess.Username, "storage.restore", "backup", body.Name, "Restored SQLite backup (pre-restore: "+safety+")", nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "restored": body.Name, "pre_restore_backup": safety})
}

func (s *Server) handleDeleteBackup(w http.ResponseWriter, r *http.Request, sess store.Session) {
	name := r.PathValue("name")
	if !isSafeBackupName(name) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid backup filename"})
		return
	}
	target := filepath.Join(s.backupDir(), name)
	if err := os.Remove(target); err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "backup file not found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	s.store.AddAudit(sess.Username, "storage.backup_delete", "backup", name, "Deleted backup file", nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": name})
}
