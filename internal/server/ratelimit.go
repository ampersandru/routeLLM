package server

import (
	"sync"
	"time"
)

type tokenEntry struct {
	ts     time.Time
	tokens int64
}

type appWindow struct {
	reqs []time.Time
	toks []tokenEntry
}

// rateLimiter tracks per-app sliding-window RPM (1m), TPM (1m), and daily token limits (24h).
// Any limit <= 0 means unlimited (default).
type rateLimiter struct {
	mu   sync.Mutex
	apps map[string]*appWindow
}

func newRateLimiter() *rateLimiter {
	return &rateLimiter{apps: map[string]*appWindow{}}
}

func (rl *rateLimiter) Allow(appID string, rpmLimit, tpmLimit, dailyTokenLimit int) (allowed bool, retryAfterSec int, reason string) {
	if rpmLimit <= 0 && tpmLimit <= 0 && dailyTokenLimit <= 0 {
		return true, 0, ""
	}
	now := time.Now()
	cut1m := now.Add(-time.Minute)
	cut24h := now.Add(-24 * time.Hour)

	rl.mu.Lock()
	defer rl.mu.Unlock()
	w := rl.apps[appID]
	if w == nil {
		w = &appWindow{}
		rl.apps[appID] = w
	}

	// Prune 1m request window
	keptReqs := w.reqs[:0]
	for _, t := range w.reqs {
		if t.After(cut1m) {
			keptReqs = append(keptReqs, t)
		}
	}
	w.reqs = keptReqs

	// Prune 24h token window
	keptToks := w.toks[:0]
	var sum1m, sum24h int64
	for _, e := range w.toks {
		if e.ts.After(cut24h) {
			keptToks = append(keptToks, e)
			sum24h += e.tokens
			if e.ts.After(cut1m) {
				sum1m += e.tokens
			}
		}
	}
	w.toks = keptToks

	if rpmLimit > 0 && len(w.reqs) >= rpmLimit {
		retry := int(w.reqs[0].Add(time.Minute).Sub(now).Seconds()) + 1
		if retry < 1 {
			retry = 1
		}
		return false, retry, "RPM rate limit exceeded"
	}
	if tpmLimit > 0 && sum1m >= int64(tpmLimit) {
		return false, 30, "TPM rate limit exceeded"
	}
	if dailyTokenLimit > 0 && sum24h >= int64(dailyTokenLimit) {
		return false, 3600, "Daily token limit exceeded"
	}

	w.reqs = append(w.reqs, now)
	return true, 0, ""
}

func (rl *rateLimiter) RecordTokens(appID string, tokens int64) {
	if tokens <= 0 || appID == "" {
		return
	}
	now := time.Now()
	rl.mu.Lock()
	defer rl.mu.Unlock()
	w := rl.apps[appID]
	if w == nil {
		w = &appWindow{}
		rl.apps[appID] = w
	}
	w.toks = append(w.toks, tokenEntry{ts: now, tokens: tokens})
}
