package server

import (
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/routellm/routellm/internal/store"
)

type processStats struct {
	MemMiB float64 `json:"mem_mib"`
	CPUPct float64 `json:"cpu_pct"`
}

var (
	selfProcMu   sync.Mutex
	selfPrevTime time.Time
	selfPrevTick uint64
)

func readSelfProcessStats() processStats {
	var ps processStats
	// Memory: prefer Linux RSS from /proc/self/statm (matches `docker stats` closely).
	if raw, err := os.ReadFile("/proc/self/statm"); err == nil {
		fields := strings.Fields(string(raw))
		if len(fields) >= 2 {
			if rssPages, err := strconv.ParseUint(fields[1], 10, 64); err == nil {
				ps.MemMiB = float64(rssPages*uint64(os.Getpagesize())) / (1024 * 1024)
			}
		}
	}
	if ps.MemMiB <= 0 {
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		ps.MemMiB = float64(m.Sys) / (1024 * 1024)
	}

	// CPU %: delta of utime+stime from /proc/self/stat (100 ticks/sec on Linux).
	if raw, err := os.ReadFile("/proc/self/stat"); err == nil {
		s := string(raw)
		if idx := strings.LastIndexByte(s, ')'); idx >= 0 && idx+2 < len(s) {
			fields := strings.Fields(s[idx+2:])
			if len(fields) >= 13 {
				utime, _ := strconv.ParseUint(fields[11], 10, 64)
				stime, _ := strconv.ParseUint(fields[12], 10, 64)
				total := utime + stime
				now := time.Now()
				selfProcMu.Lock()
				if !selfPrevTime.IsZero() && total >= selfPrevTick {
					dt := now.Sub(selfPrevTime).Seconds()
					if dt > 0.05 {
						dSec := float64(total-selfPrevTick) / 100.0
						ps.CPUPct = (dSec / dt) * 100.0
					}
				}
				selfPrevTime = now
				selfPrevTick = total
				selfProcMu.Unlock()
			}
		}
	}
	return ps
}

func (s *Server) handleSelfStats(w http.ResponseWriter, r *http.Request, _ store.Session) {
	writeJSON(w, http.StatusOK, readSelfProcessStats())
}
