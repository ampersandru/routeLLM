package router

import (
	"testing"
	"time"

	"github.com/routellm/routellm/internal/admission"
	"github.com/routellm/routellm/internal/config"
	"github.com/routellm/routellm/internal/telemetry"
)

func TestRoutingOverflowAndVRAMGuard(t *testing.T) {
	snap := config.DefaultSnapshot()
	adm := admission.NewManager(snap.Groups)
	tel := telemetry.NewProvider(config.TelemetryConfig{
		Mode: "mock", MaxStaleSec: 30, MinFreeVRAMMiB: 15360,
	})
	tel.SetMock(telemetry.GPUReading{
		UUID: "mock-5060ti", FreeVRAMMiB: 16000, ModelLoaded: true, ObservedAt: time.Now().UTC(),
	})

	// 1. Strata idle -> picks Strata primary.
	dec, err := Plan(snap, adm, tel, RequestFacts{Model: "LLM:thinking-tools", PayloadBytes: 1024, HasTools: true})
	if err != nil {
		t.Fatalf("plan error: %v", err)
	}
	if dec.EndpointID != "ep-strata" || dec.AliasName != "3090:thinking-tools" {
		t.Fatalf("expected ep-strata, got %s (%s)", dec.EndpointID, dec.AliasName)
	}

	// Occupy Strata slot 1.
	lease, err := adm.TryAcquire("strata")
	if err != nil || lease == nil {
		t.Fatal("failed to reserve strata slot")
	}
	defer lease.Release()

	// 2. Busy Strata + loaded Basalt -> overflows to Basalt!
	dec, err = Plan(snap, adm, tel, RequestFacts{Model: "LLM:thinking-tools", PayloadBytes: 1024, HasTools: true})
	if err != nil {
		t.Fatalf("plan error: %v", err)
	}
	if dec.EndpointID != "ep-basalt" || dec.AliasName != "5060ti:thinking-tools" {
		t.Fatalf("expected overflow to ep-basalt, got %s (%s)", dec.EndpointID, dec.AliasName)
	}

	// 3. Pinned 3090:* NEVER overflows to Basalt even when Strata is busy.
	dec, err = Plan(snap, adm, tel, RequestFacts{Model: "3090:thinking-tools", PayloadBytes: 1024})
	if err != nil {
		t.Fatalf("plan error: %v", err)
	}
	if dec.EndpointID != "ep-strata" || !dec.ShouldQueue {
		t.Fatalf("pinned 3090 must stay on strata and queue; got ep=%s queue=%v", dec.EndpointID, dec.ShouldQueue)
	}

	// 4. Oversize auto request skips Basalt and queues Strata.
	dec, err = Plan(snap, adm, tel, RequestFacts{Model: "LLM:instruct", PayloadBytes: 512 * 1024})
	if err != nil {
		t.Fatalf("plan error: %v", err)
	}
	if dec.EndpointID != "ep-strata" || !dec.ShouldQueue {
		t.Fatalf("large auto request must queue strata; got ep=%s queue=%v", dec.EndpointID, dec.ShouldQueue)
	}

	// 5. Unloaded Basalt with insufficient VRAM (< 15360 MiB) is NOT woken.
	tel.SetMock(telemetry.GPUReading{
		UUID: "mock-5060ti", FreeVRAMMiB: 10240, ModelLoaded: false, ObservedAt: time.Now().UTC(),
	})
	dec, err = Plan(snap, adm, tel, RequestFacts{Model: "LLM:instruct", PayloadBytes: 1024})
	if err != nil {
		t.Fatalf("plan error: %v", err)
	}
	if dec.EndpointID != "ep-strata" || !dec.ShouldQueue {
		t.Fatalf("low-VRAM unloaded Basalt must be skipped; got ep=%s queue=%v", dec.EndpointID, dec.ShouldQueue)
	}

	// 6. Unloaded Basalt with stale telemetry is NOT woken.
	tel.SetMock(telemetry.GPUReading{
		UUID: "mock-5060ti", FreeVRAMMiB: 16200, ModelLoaded: false, ObservedAt: time.Now().UTC().Add(-120 * time.Second),
	})
	dec, err = Plan(snap, adm, tel, RequestFacts{Model: "LLM:instruct", PayloadBytes: 1024})
	if err != nil {
		t.Fatalf("plan error: %v", err)
	}
	if dec.EndpointID != "ep-strata" || !dec.ShouldQueue {
		t.Fatalf("stale telemetry must skip unloaded Basalt; got ep=%s queue=%v", dec.EndpointID, dec.ShouldQueue)
	}

	// 7. Permission enforcement: virtual-only app cannot access direct pinned alias.
	_, err = Plan(snap, adm, tel, RequestFacts{
		Model: "3090:instruct",
		AllowedSet: map[string]bool{"LLM:instruct": true},
	})
	if err == nil {
		t.Fatal("expected forbidden error for disallowed pinned alias")
	}
}
