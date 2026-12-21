package sysinfo

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/routellm/routellm/internal/config"
)

// HardwareSample is a persisted point-in-time power & system sample.
type HardwareSample struct {
	SampledAt   time.Time `json:"sampled_at"`
	TotalPowerW float64   `json:"total_power_w"`
	CPUPct      float64   `json:"cpu_pct"`
	MemUsedMiB  int64     `json:"mem_used_mib"`
	MemTotalMiB int64     `json:"mem_total_mib"`
	GPUsJSON    string    `json:"gpus_json"`
}

// TierCost holds kWh and cost attributed to a single electricity rate tier.
type TierCost struct {
	Name       string  `json:"name"`
	RatePerKWh float64 `json:"rate_per_kwh"`
	KWh        float64 `json:"kwh"`
	Cost       float64 `json:"cost"`
}

// GPUPowerCost holds electricity kWh & cost attributed to a single physical GPU.
type GPUPowerCost struct {
	UUID      string  `json:"uuid"`
	Name      string  `json:"name"`
	AvgPowerW float64 `json:"avg_power_w"`
	KWh       float64 `json:"kwh"`
	Cost      float64 `json:"cost"`
}

// PowerSummary summarizes electricity consumption and cost across a date range.
type PowerSummary struct {
	Currency    string         `json:"currency"`
	TOUEnabled  bool           `json:"tou_enabled"`
	Timezone    string         `json:"timezone"`
	TotalKWh    float64        `json:"total_kwh"`
	TotalCost   float64        `json:"total_cost"`
	AvgPowerW   float64        `json:"avg_power_w"`
	PeakPowerW  float64        `json:"peak_power_w"`
	SampleCount int            `json:"sample_count"`
	CurrentRate float64        `json:"current_rate_per_kwh"`
	CurrentTier string         `json:"current_tier"`
	ByTier      []TierCost     `json:"by_tier"`
	ByGPU       []GPUPowerCost `json:"by_gpu"`
}

// LookupRate returns the active rate name and $/kWh at timestamp t in the configured timezone.
func LookupRate(cfg config.PowerConfig, t time.Time) (name string, rate float64) {
	if !cfg.TOUEnabled || len(cfg.TOURates) == 0 {
		r := cfg.FlatRatePerKWh
		if r <= 0 {
			r = 0.15
		}
		return "Flat Rate", r
	}
	loc := time.UTC
	if cfg.Timezone != "" {
		if l, err := time.LoadLocation(cfg.Timezone); err == nil {
			loc = l
		}
	}
	lt := t.In(loc)
	hour := lt.Hour()
	month := int(lt.Month())
	wd := lt.Weekday()
	isWeekend := wd == time.Saturday || wd == time.Sunday

	for _, tier := range cfg.TOURates {
		if len(tier.Months) > 0 && !containsInt(tier.Months, month) {
			continue
		}
		days := strings.ToLower(strings.TrimSpace(tier.Days))
		if days == "weekdays" && isWeekend {
			continue
		}
		if days == "weekends" && !isWeekend {
			continue
		}
		if hourInWindow(hour, tier.StartHour, tier.EndHour) {
			return tier.Name, tier.RatePerKWh
		}
	}
	return "Default", cfg.FlatRatePerKWh
}

func containsInt(vals []int, target int) bool {
	for _, v := range vals {
		if v == target {
			return true
		}
	}
	return false
}

func hourInWindow(hour, start, end int) bool {
	if start == end {
		return true
	}
	if start < end {
		return hour >= start && hour < end
	}
	// Overnight window (e.g. 22 -> 6)
	return hour >= start || hour < end
}

// ComputePowerSummary integrates sampled power draw (W) over time into kWh and cost.
// Samples must be ordered ascending by SampledAt.
func ComputePowerSummary(samples []HardwareSample, cfg config.PowerConfig) PowerSummary {
	cur := cfg.Currency
	if cur == "" {
		cur = "$"
	}
	tierName, curRate := LookupRate(cfg, time.Now().UTC())
	out := PowerSummary{
		Currency:    cur,
		TOUEnabled:  cfg.TOUEnabled,
		Timezone:    cfg.Timezone,
		SampleCount: len(samples),
		CurrentRate: curRate,
		CurrentTier: tierName,
		ByTier:      []TierCost{},
	}
	if len(samples) == 0 {
		return out
	}

	tiers := map[string]*TierCost{}
	gpuAcc := map[string]*struct {
		cost GPUPowerCost
		sumW float64
		n    int
	}{}
	filterGPUs := len(cfg.IncludedGPUs) > 0
	includedSet := map[string]bool{}
	for _, id := range cfg.IncludedGPUs {
		if id = strings.TrimSpace(id); id != "" {
			includedSet[id] = true
		}
	}
	var sumW float64
	defaultInterval := float64(cfg.SampleIntervalSec)
	if defaultInterval <= 0 {
		defaultInterval = 30
	}

	for i, s := range samples {
		var dtSec float64
		if i+1 < len(samples) {
			dtSec = samples[i+1].SampledAt.Sub(s.SampledAt).Seconds()
			// Cap gaps (e.g. container stopped) at 5 minutes so we don't invent phantom energy.
			if dtSec <= 0 || dtSec > 300 {
				dtSec = defaultInterval
			}
		} else {
			dtSec = defaultInterval
		}
		name, rate := LookupRate(cfg, s.SampledAt)

		// Per-GPU kWh & cost breakdown from gpus_json (also computes filtered total when IncludedGPUs is set).
		var samplePowerW float64
		hasGPUs := false
		if s.GPUsJSON != "" && s.GPUsJSON != "[]" {
			var gpus []GPUInfo
			if json.Unmarshal([]byte(s.GPUsJSON), &gpus) == nil {
				hasGPUs = true
				for _, g := range gpus {
					key := g.UUID
					if key == "" {
						key = g.Name
					}
					if key == "" {
						continue
					}
					if filterGPUs && !includedSet[key] && !includedSet[g.Name] {
						continue
					}
					samplePowerW += g.PowerW
					ga, exists := gpuAcc[key]
					if !exists {
						ga = &struct {
							cost GPUPowerCost
							sumW float64
							n    int
						}{cost: GPUPowerCost{UUID: g.UUID, Name: g.Name}}
						gpuAcc[key] = ga
					} else if g.Name != "" {
						// Samples are chronological ascending; keep the latest GPU/helper label.
						ga.cost.Name = g.Name
					}
					gKWh := (g.PowerW * dtSec) / 3_600_000.0
					ga.cost.KWh += gKWh
					ga.cost.Cost += gKWh * rate
					ga.sumW += g.PowerW
					ga.n++
				}
			}
		}
		if !filterGPUs && !hasGPUs {
			samplePowerW = s.TotalPowerW
		} else if !filterGPUs && s.TotalPowerW > samplePowerW {
			samplePowerW = s.TotalPowerW
		}

		sumW += samplePowerW
		if samplePowerW > out.PeakPowerW {
			out.PeakPowerW = samplePowerW
		}
		kwh := (samplePowerW * dtSec) / 3_600_000.0
		cost := kwh * rate
		out.TotalKWh += kwh
		out.TotalCost += cost

		tc, ok := tiers[name]
		if !ok {
			tc = &TierCost{Name: name, RatePerKWh: rate}
			tiers[name] = tc
		}
		tc.KWh += kwh
		tc.Cost += cost
	}
	out.AvgPowerW = sumW / float64(len(samples))
	for _, tc := range tiers {
		out.ByTier = append(out.ByTier, *tc)
	}
	out.ByGPU = make([]GPUPowerCost, 0, len(gpuAcc))
	for _, ga := range gpuAcc {
		if ga.n > 0 {
			ga.cost.AvgPowerW = ga.sumW / float64(ga.n)
		}
		out.ByGPU = append(out.ByGPU, ga.cost)
	}
	return out
}
