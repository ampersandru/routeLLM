package admission

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/routellm/routellm/internal/config"
)

var (
	ErrQueueFull     = errors.New("admission queue is full")
	ErrQueueTimeout  = errors.New("timed out waiting for an eligible backend slot")
	ErrCircuitOpen   = errors.New("backend circuit breaker is open")
	ErrGroupNotFound = errors.New("backend concurrency group not found")
)

// Lease represents an exclusive reservation on one slot of a physical backend group.
// Calling Release more than once is safe and guaranteed to release exactly once.
type Lease struct {
	GroupID string
	SlotNum int
	once    sync.Once
	release func()
}

func (l *Lease) Release() {
	if l == nil {
		return
	}
	l.once.Do(l.release)
}

// GroupStatus provides a live snapshot of a concurrency group for dashboards and metrics.
type GroupStatus struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Active        int    `json:"active"`
	Capacity      int    `json:"capacity"`
	Queued        int    `json:"queued"`
	MaxQueue      int    `json:"max_queue"`
	CircuitOpen   bool   `json:"circuit_open"`
	CircuitUntil  string `json:"circuit_until,omitempty"`
	ConsecFails   int    `json:"consecutive_failures"`
}

type waiter struct {
	appID string
	ch    chan struct{}
}

type groupState struct {
	cfg          config.GroupConfig
	active       int
	queue        []*waiter
	appServed    map[string]int64
	consecFails  int
	circuitUntil time.Time
}

// Manager coordinates atomic, process-local backend-wide concurrency slots,
// bounded queues, and per-backend failure circuit breakers.
type Manager struct {
	mu     sync.Mutex
	groups map[string]*groupState
}

func NewManager(groups []config.GroupConfig) *Manager {
	m := &Manager{groups: make(map[string]*groupState, len(groups))}
	for _, g := range groups {
		m.groups[g.ID] = &groupState{cfg: g}
	}
	return m
}

// Reconfigure updates group limits atomically without resetting active reservations.
func (m *Manager) Reconfigure(groups []config.GroupConfig) {
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := map[string]bool{}
	for _, g := range groups {
		seen[g.ID] = true
		if st, ok := m.groups[g.ID]; ok {
			st.cfg = g
			m.wakeLocked(st)
		} else {
			m.groups[g.ID] = &groupState{cfg: g}
		}
	}
	for id, st := range m.groups {
		if !seen[id] && st.active == 0 && len(st.queue) == 0 {
			delete(m.groups, id)
		}
	}
}

// TryAcquire atomically reserves a slot if one is immediately free and circuit is closed.
func (m *Manager) TryAcquire(groupID string) (*Lease, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.groups[groupID]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrGroupNotFound, groupID)
	}
	if time.Now().Before(st.circuitUntil) {
		return nil, ErrCircuitOpen
	}
	if st.active >= st.cfg.Capacity {
		return nil, nil // busy
	}
	st.active++
	slot := st.active
	return m.makeLease(groupID, slot), nil
}

// Acquire waits in a bounded queue for a slot in groupID until ctx expires or timeout elapses.
func (m *Manager) Acquire(ctx context.Context, groupID, appID string, timeout time.Duration) (*Lease, time.Duration, error) {
	start := time.Now()
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	m.mu.Lock()
	st, ok := m.groups[groupID]
	if !ok {
		m.mu.Unlock()
		return nil, 0, fmt.Errorf("%w: %s", ErrGroupNotFound, groupID)
	}
	if time.Now().Before(st.circuitUntil) {
		m.mu.Unlock()
		return nil, 0, ErrCircuitOpen
	}
	if st.active < st.cfg.Capacity && len(st.queue) == 0 {
		st.active++
		slot := st.active
		m.mu.Unlock()
		return m.makeLease(groupID, slot), time.Since(start), nil
	}

	// Check queue bounds (global and per-app)
	maxGlobal := st.cfg.MaxQueueGlobal
	if maxGlobal <= 0 {
		maxGlobal = 32
	}
	if len(st.queue) >= maxGlobal {
		m.mu.Unlock()
		return nil, 0, ErrQueueFull
	}
	maxPerApp := st.cfg.MaxQueuePerApp
	if maxPerApp > 0 && appID != "" {
		appQueued := 0
		for _, w := range st.queue {
			if w.appID == appID {
				appQueued++
			}
		}
		if appQueued >= maxPerApp {
			m.mu.Unlock()
			return nil, 0, fmt.Errorf("%w: per-app queue limit reached", ErrQueueFull)
		}
	}

	w := &waiter{appID: appID, ch: make(chan struct{}, 1)}
	st.queue = append(st.queue, w)
	m.mu.Unlock()

	select {
	case <-w.ch:
		return m.makeLease(groupID, 1), time.Since(start), nil
	case <-ctx.Done():
		m.removeWaiter(groupID, w)
		// Handle race where wakeLocked already granted the slot right before cancellation.
		select {
		case <-w.ch:
			lease := m.makeLease(groupID, 1)
			lease.Release()
		default:
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, time.Since(start), ErrQueueTimeout
		}
		return nil, time.Since(start), ctx.Err()
	}
}

func (m *Manager) makeLease(groupID string, slot int) *Lease {
	return &Lease{
		GroupID: groupID,
		SlotNum: slot,
		release: func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			st, ok := m.groups[groupID]
			if !ok {
				return
			}
			if st.active > 0 {
				st.active--
			}
			m.wakeLocked(st)
		},
	}
}

func (m *Manager) wakeLocked(st *groupState) {
	if st.appServed == nil {
		st.appServed = map[string]int64{}
	}
	for st.active < st.cfg.Capacity && len(st.queue) > 0 {
		idx := 0
		if st.cfg.QueuePolicy == "weighted" && len(st.queue) > 1 {
			// Starvation-free fairness: pick the waiting app with the fewest served requests in this group.
			bestScore := st.appServed[st.queue[0].appID]
			for i := 1; i < len(st.queue); i++ {
				sc := st.appServed[st.queue[i].appID]
				if sc < bestScore {
					bestScore = sc
					idx = i
				}
			}
		}
		w := st.queue[idx]
		st.queue = append(st.queue[:idx], st.queue[idx+1:]...)
		st.active++
		st.appServed[w.appID]++
		select {
		case w.ch <- struct{}{}:
		default:
		}
	}
}

func (m *Manager) removeWaiter(groupID string, target *waiter) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.groups[groupID]
	if !ok {
		return
	}
	for i, w := range st.queue {
		if w == target {
			st.queue = append(st.queue[:i], st.queue[i+1:]...)
			return
		}
	}
}

// RecordSuccess resets consecutive backend failure count.
func (m *Manager) RecordSuccess(groupID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if st, ok := m.groups[groupID]; ok {
		st.consecFails = 0
		st.circuitUntil = time.Time{}
	}
}

// RecordFailure increments failure counter for backend-fault errors (never 4xx client errors).
func (m *Manager) RecordFailure(groupID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.groups[groupID]
	if !ok {
		return
	}
	st.consecFails++
	thresh := st.cfg.CircuitFailThresh
	if thresh <= 0 {
		thresh = 3
	}
	if st.consecFails >= thresh {
		cooldown := st.cfg.CircuitCooldownSec
		if cooldown <= 0 {
			cooldown = 20
		}
		st.circuitUntil = time.Now().Add(time.Duration(cooldown) * time.Second)
	}
}

// Status returns live concurrency & circuit breaker state for all groups.
func (m *Manager) Status() []GroupStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]GroupStatus, 0, len(m.groups))
	now := time.Now()
	for _, st := range m.groups {
		gs := GroupStatus{
			ID:          st.cfg.ID,
			Name:        st.cfg.Name,
			Active:      st.active,
			Capacity:    st.cfg.Capacity,
			Queued:      len(st.queue),
			MaxQueue:    st.cfg.MaxQueueGlobal,
			ConsecFails: st.consecFails,
		}
		if now.Before(st.circuitUntil) {
			gs.CircuitOpen = true
			gs.CircuitUntil = st.circuitUntil.UTC().Format(time.RFC3339)
		}
		out = append(out, gs)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// GroupBusy returns true if the group has no immediately available slot or its circuit is open.
func (m *Manager) GroupBusy(groupID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.groups[groupID]
	if !ok {
		return true
	}
	return time.Now().Before(st.circuitUntil) || st.active >= st.cfg.Capacity
}
