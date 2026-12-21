package sysinfo

import (
	"testing"
	"time"

	"github.com/routellm/routellm/internal/config"
)

func TestParseNvidiaSMICSV(t *testing.T) {
	sample := `0, GPU-3090-UUID, NVIDIA GeForce RTX 3090, 88, 19456, 5120, 24576, 67, 295.4, 350.0, 1890, 9751, 4, 16, 00000000:01:00.0
1, GPU-5060TI-UUID, NVIDIA GeForce RTX 5060 Ti, 42, 15052, 1255, 16307, 46, 88.2, 150.0, 2872, 13801, 3, 4, 00000000:02:00.0`

	gpus, err := ParseNvidiaSMICSV(sample)
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if len(gpus) != 2 {
		t.Fatalf("expected 2 GPUs, got %d", len(gpus))
	}
	if gpus[0].Name != "NVIDIA GeForce RTX 3090" || gpus[0].PowerW != 295.4 || !gpus[0].ModelLoaded {
		t.Fatalf("unexpected gpu[0]: %+v", gpus[0])
	}
	if gpus[1].MemFreeMiB != 1255 || gpus[1].TempC != 46 || gpus[1].PCIeGen != "3" {
		t.Fatalf("unexpected gpu[1]: %+v", gpus[1])
	}
}

func TestTOURateLookupAndPowerCost(t *testing.T) {
	cfg := config.PowerConfig{
		Currency:          "$",
		FlatRatePerKWh:    0.15,
		TOUEnabled:        true,
		Timezone:          "UTC",
		SampleIntervalSec: 3600, // 1h for exact math
		TOURates: []config.TOURate{
			{Name: "On-Peak", RatePerKWh: 0.40, StartHour: 16, EndHour: 21, Days: "weekdays"},
			{Name: "Overnight", RatePerKWh: 0.10, StartHour: 21, EndHour: 6, Days: "all"},
			{Name: "Day", RatePerKWh: 0.20, StartHour: 6, EndHour: 16, Days: "all"},
		},
	}

	// Wednesday 17:00 UTC -> On-Peak ($0.40)
	tPeak := time.Date(2026, 12, 16, 17, 0, 0, 0, time.UTC)
	if name, rate := LookupRate(cfg, tPeak); name != "On-Peak" || rate != 0.40 {
		t.Fatalf("expected On-Peak 0.40, got %s %v", name, rate)
	}
	// Wednesday 23:00 UTC -> Overnight ($0.10)
	tNight := time.Date(2026, 12, 16, 23, 0, 0, 0, time.UTC)
	if name, rate := LookupRate(cfg, tNight); name != "Overnight" || rate != 0.10 {
		t.Fatalf("expected Overnight 0.10, got %s %v", name, rate)
	}
	// Energy integration: 1000W for 1h @ $0.40 + 1000W for 1h @ $0.10 = 2 kWh, $0.50
	sum := ComputePowerSummary([]HardwareSample{
		{SampledAt: tPeak, TotalPowerW: 1000},
		{SampledAt: tNight, TotalPowerW: 1000},
	}, cfg)
	if sum.TotalKWh < 1.99 || sum.TotalKWh > 2.01 {
		t.Fatalf("expected ~2.0 kWh, got %f", sum.TotalKWh)
	}
	if sum.TotalCost < 0.49 || sum.TotalCost > 0.51 {
		t.Fatalf("expected ~$0.50, got %f", sum.TotalCost)
	}
}
