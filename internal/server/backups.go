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

	"github.com/routellm/routellm/internal/store"
)

type backupEntry struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"` // manual | auto | ai | config-edit | pre-restore | legacy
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
	low := strings.ToLower(strings.TrimSuffix(name, ".db"))
	for _, k := range []string{"config-edit", "pre-restore", "auto", "manual", "ai"} {
		if strings.Contains(low, "-"+k) || strings.HasSuffix(low, k) {
			return k
		}
	}
	return "legacy"
}

func (s *Server) createBackup(ctx context.Context, reason, actor string) (string, error) {
	dir := s.backupDir()
	tag := sanitizeBackupReason(reason)
	ts := time.Now().Format("2006-01-02_15-04-05")
	name := fmt.Sprintf("routellm-%s-%s.db", ts, tag)
	dest := filepath.Join(dir, name)
	if err := s.store.Backup(ctx, dest); err != nil {
		return "", err
	}
	s.pruneBackups()
	if actor != "" {
		s.store.AddAudit(actor, "storage.backup", "backup", name, fmt.Sprintf("Created %s backup (%s)", tag, name), nil)
	}
	return name, nil
}

func (s *Server) pruneBackups() {
	keep := s.snap.Load().Storage.BackupKeepCount
	if keep <= 0 {
		return
	}
	dir := s.backupDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type fileInfo struct {
		path string
		mod  time.Time
	}
	var files []fileInfo
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".db") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, fileInfo{path: filepath.Join(dir, e.Name()), mod: info.ModTime()})
	}
	if len(files) <= keep {
		return
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod.After(files[j].mod) })
	for _, f := range files[keep:] {
		_ = os.Remove(f.path)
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

	// For daily/weekly, wait until configured HH:MM (default 03:00).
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

	// Check latest auto backup timestamp on disk.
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
		log.Printf("auto backup created: %s", name)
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
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".db") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		items = append(items, backupEntry{
			Name:       e.Name(),
			Kind:       parseBackupKind(e.Name()),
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
	return strings.HasSuffix(strings.ToLower(name), ".db")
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
	// Safety backup before restoring.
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
