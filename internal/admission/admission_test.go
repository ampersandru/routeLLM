package admission

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/routellm/routellm/internal/config"
)

func TestBackendWideCapacityAndAtomicReservation(t *testing.T) {
	m := NewManager([]config.GroupConfig{
		{ID: "strata", Name: "Strata", Capacity: 1, MaxQueueGlobal: 10},
		{ID: "basalt", Name: "Basalt", Capacity: 2, MaxQueueGlobal: 10},
	})

	var maxStrata atomic.Int32
	var curStrata atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lease, _, err := m.Acquire(context.Background(), "strata", "app1", 5*time.Second)
			if err != nil {
				t.Errorf("acquire failed: %v", err)
				return
			}
			c := curStrata.Add(1)
			for {
				prev := maxStrata.Load()
				if c <= prev || maxStrata.CompareAndSwap(prev, c) {
					break
				}
			}
			time.Sleep(15 * time.Millisecond)
			curStrata.Add(-1)
			lease.Release()
			lease.Release() // Double release must be a safe no-op.
		}()
	}
	wg.Wait()
	if maxStrata.Load() != 1 {
		t.Fatalf("strata oversubscribed! max concurrent=%d", maxStrata.Load())
	}

	// Basalt allows exactly 2 simultaneous slots.
	l1, err := m.TryAcquire("basalt")
	if err != nil || l1 == nil {
		t.Fatalf("expected slot 1 on basalt")
	}
	l2, err := m.TryAcquire("basalt")
	if err != nil || l2 == nil {
		t.Fatalf("expected slot 2 on basalt")
	}
	l3, err := m.TryAcquire("basalt")
	if err != nil || l3 != nil {
		t.Fatalf("expected slot 3 on basalt to be busy, got %v %v", l3, err)
	}
	l1.Release()
	l2.Release()
}

func TestCircuitBreaker(t *testing.T) {
	m := NewManager([]config.GroupConfig{
		{ID: "basalt", Name: "Basalt", Capacity: 2, CircuitFailThresh: 2, CircuitCooldownSec: 5},
	})
	m.RecordFailure("basalt")
	m.RecordFailure("basalt")
	_, err := m.TryAcquire("basalt")
	if !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("expected ErrCircuitOpen, got %v", err)
	}
	m.RecordSuccess("basalt")
	l, err := m.TryAcquire("basalt")
	if err != nil || l == nil {
		t.Fatalf("expected circuit closed after success, got %v %v", l, err)
	}
	l.Release()
}
