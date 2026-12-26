package store

import (
	"encoding/json"
	"log"
	"sort"
	"time"

	"github.com/routellm/routellm/internal/config"
	"github.com/routellm/routellm/internal/sysinfo"
)

// GPUHourlyEntry stores cumulative energy and frozen cost for one GPU within one UTC hour.
type GPUHourlyEntry struct {
	Name    string  `json:"name"`
	KWh     float64 `json:"kwh"`
	Cost    float64 `json:"cost"`
	PowerW  float64 `json:"power_w_sum"`
	Samples int     `json:"samples"`
}

// AddPowerHourlyDelta adds an incremental sample's energy and FROZEN cost to the hour_utc bucket.
// Changing electricity rates later will only affect future deltas, never past rows.
func (s *Store) AddPowerHourlyDelta(at time.Time, deltaKWh, deltaCost, totalPowerW float64, tierName string, rate float64, gpuDeltas map[string]GPUHourlyEntry) error {
	hourKey := at.UTC().Format("2006-01-02T15")
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var curKWh, curCost, curPeak float64
	var curSamples int
	var curGPUJSON string
	err = tx.QueryRow(`SELECT kwh, cost, peak_power_w, samples, gpu_json FROM power_hourly WHERE hour_utc = ?`, hourKey).
		Scan(&curKWh, &curCost, &curPeak, &curSamples, &curGPUJSON)

	gpuMap := map[string]GPUHourlyEntry{}
	if err == nil && curGPUJSON != "" {
		_ = json.Unmarshal([]byte(curGPUJSON), &gpuMap)
	}
	for uuid, d := range gpuDeltas {
		ex := gpuMap[uuid]
		if d.Name != "" {
			ex.Name = d.Name
		}
		ex.KWh += d.KWh
		ex.Cost += d.Cost
		ex.PowerW += d.PowerW
		ex.Samples += d.Samples
		gpuMap[uuid] = ex
	}
	b, _ := json.Marshal(gpuMap)

	newPeak := curPeak
	if totalPowerW > newPeak {
		newPeak = totalPowerW
	}
	if err != nil {
		_, err = tx.Exec(`INSERT INTO power_hourly(hour_utc, kwh, cost, peak_power_w, tier_name, rate_per_kwh, gpu_json, samples) VALUES (?,?,?,?,?,?,?,?)`,
			hourKey, deltaKWh, deltaCost, newPeak, tierName, rate, string(b), 1)
	} else {
		_, err = tx.Exec(`UPDATE power_hourly SET kwh=?, cost=?, peak_power_w=?, tier_name=?, rate_per_kwh=?, gpu_json=?, samples=? WHERE hour_utc=?`,
			curKWh+deltaKWh, curCost+deltaCost, newPeak, tierName, rate, string(b), curSamples+1, hourKey)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// ComputePowerSummaryFromHourly aggregates frozen hourly power & cost rows across [fromISO, toISO].
func (s *Store) ComputePowerSummaryFromHourly(fromISO, toISO string, cfg config.PowerConfig) (sysinfo.PowerSummary, int, error) {
	cur := cfg.Currency
	if cur == "" {
		cur = "$"
	}
	curTier, curRate := sysinfo.LookupRate(cfg, time.Now().UTC())
	ps := sysinfo.PowerSummary{
		Currency:    cur,
		TOUEnabled:  cfg.TOUEnabled,
		Timezone:    cfg.Timezone,
		CurrentRate: curRate,
		CurrentTier: curTier,
		ByTier:      []sysinfo.TierCost{},
		ByGPU:       []sysinfo.GPUPowerCost{},
	}
	var clauses []string
	var args []any
	if fromISO != "" {
		if t, err := time.Parse(time.RFC3339, fromISO); err == nil {
			clauses = append(clauses, "hour_utc >= ?")
			args = append(args, t.UTC().Format("2006-01-02T15"))
		} else if len(fromISO) >= 13 {
			clauses = append(clauses, "hour_utc >= ?")
			args = append(args, fromISO[:13])
		}
	}
	if toISO != "" {
		if t, err := time.Parse(time.RFC3339, toISO); err == nil {
			clauses = append(clauses, "hour_utc <= ?")
			args = append(args, t.UTC().Format("2006-01-02T15"))
		} else if len(toISO) >= 13 {
			clauses = append(clauses, "hour_utc <= ?")
			args = append(args, toISO[:13])
		}
	}
	q := `SELECT hour_utc, kwh, cost, peak_power_w, tier_name, rate_per_kwh, gpu_json, samples FROM power_hourly`
	if len(clauses) > 0 {
		q += " WHERE " + joinAnd(clauses)
	}
	q += " ORDER BY hour_utc ASC"

	rows, err := s.db.Query(q, args...)
	if err != nil {
		return ps, 0, err
	}
	defer rows.Close()

	tierMap := map[string]*sysinfo.TierCost{}
	gpuAcc := map[string]*struct {
		cost    sysinfo.GPUPowerCost
		powSum  float64
		samples int
	}{}
	filterActive := len(cfg.IncludedGPUs) > 0
	included := map[string]bool{}
	for _, g := range cfg.IncludedGPUs {
		included[g] = true
	}
	isGPUIncluded := func(uuid, name string) bool {
		if !filterActive {
			return true
		}
		return included[uuid] || (name != "" && included[name])
	}

	hourCount := 0
	for rows.Next() {
		var hourUTC, tierName, gpuJSON string
		var kwh, cost, peakW, rate float64
		var samples int
		if err := rows.Scan(&hourUTC, &kwh, &cost, &peakW, &tierName, &rate, &gpuJSON, &samples); err != nil {
			return ps, hourCount, err
		}
		hourCount++
		if peakW > ps.PeakPowerW {
			ps.PeakPowerW = peakW
		}
		ps.SampleCount += samples
		if tierName == "" {
			tierName = "Default"
		}
		tc, ok := tierMap[tierName]
		if !ok {
			tc = &sysinfo.TierCost{Name: tierName, RatePerKWh: rate}
			tierMap[tierName] = tc
		}

		// When specific GPUs are selected, sum only those GPUs into totals & tiers.
		if filterActive && gpuJSON != "" {
			gm := map[string]GPUHourlyEntry{}
			if json.Unmarshal([]byte(gpuJSON), &gm) == nil {
				var hrKWh, hrCost float64
				for uuid, ge := range gm {
					if !isGPUIncluded(uuid, ge.Name) {
						continue
					}
					hrKWh += ge.KWh
					hrCost += ge.Cost
					ga, ok := gpuAcc[uuid]
					if !ok {
						ga = &struct {
							cost    sysinfo.GPUPowerCost
							powSum  float64
							samples int
						}{cost: sysinfo.GPUPowerCost{UUID: uuid, Name: ge.Name}}
						gpuAcc[uuid] = ga
					}
					if ge.Name != "" {
						ga.cost.Name = ge.Name
					}
					ga.cost.KWh += ge.KWh
					ga.cost.Cost += ge.Cost
					ga.powSum += ge.PowerW
					ga.samples += ge.Samples
				}
				ps.TotalKWh += hrKWh
				ps.TotalCost += hrCost
				tc.KWh += hrKWh
				tc.Cost += hrCost
				continue
			}
		}

		ps.TotalKWh += kwh
		ps.TotalCost += cost
		tc.KWh += kwh
		tc.Cost += cost

		if gpuJSON != "" {
			gm := map[string]GPUHourlyEntry{}
			if json.Unmarshal([]byte(gpuJSON), &gm) == nil {
				for uuid, ge := range gm {
					ga, ok := gpuAcc[uuid]
					if !ok {
						ga = &struct {
							cost    sysinfo.GPUPowerCost
							powSum  float64
							samples int
						}{cost: sysinfo.GPUPowerCost{UUID: uuid, Name: ge.Name}}
						gpuAcc[uuid] = ga
					}
					if ge.Name != "" {
						ga.cost.Name = ge.Name
					}
					ga.cost.KWh += ge.KWh
					ga.cost.Cost += ge.Cost
					ga.powSum += ge.PowerW
					ga.samples += ge.Samples
				}
			}
		}
	}
	if hourCount > 0 {
		ps.AvgPowerW = (ps.TotalKWh * 1000.0) / float64(hourCount)
	}
	for _, tc := range tierMap {
		ps.ByTier = append(ps.ByTier, *tc)
	}
	sort.Slice(ps.ByTier, func(i, j int) bool { return ps.ByTier[i].Cost > ps.ByTier[j].Cost })
	for _, ga := range gpuAcc {
		if ga.samples > 0 {
			ga.cost.AvgPowerW = ga.powSum / float64(ga.samples)
		}
		ps.ByGPU = append(ps.ByGPU, ga.cost)
	}
	sort.Slice(ps.ByGPU, func(i, j int) bool { return ps.ByGPU[i].Cost > ps.ByGPU[j].Cost })
	return ps, hourCount, nil
}

// PruneHardwareSamples24h discards detailed CPU/memory/GPU samples older than 24 hours.
// Frozen power_hourly rows remain preserved for long-term electricity cost reporting.
func (s *Store) PruneHardwareSamples24h() (int64, error) {
	cutoff := time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339)
	res, err := s.db.Exec(`DELETE FROM hardware_samples WHERE sampled_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// BackfillPowerHourlyIfEmpty migrates existing hardware_samples into power_hourly once if empty.
// Deadlock-free: reads all rows into memory and closes the cursor BEFORE writing a single transaction.
func (s *Store) BackfillPowerHourlyIfEmpty(cfg config.PowerConfig) error {
	start := time.Now()
	var cnt int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM power_hourly`).Scan(&cnt); err != nil || cnt > 0 {
		return err
	}
	type rawSample struct {
		t    time.Time
		totW float64
		gpus []sysinfo.GPUInfo
	}
	rows, err := s.db.Query(`SELECT sampled_at, total_power_w, gpus_json FROM hardware_samples ORDER BY sampled_at ASC`)
	if err != nil {
		return err
	}
	var all []rawSample
	for rows.Next() {
		var tsStr, gJSON string
		var totW float64
		if rows.Scan(&tsStr, &totW, &gJSON) != nil {
			continue
		}
		t, err := time.Parse(time.RFC3339, tsStr)
		if err != nil {
			continue
		}
		var gpus []sysinfo.GPUInfo
		_ = json.Unmarshal([]byte(gJSON), &gpus)
		all = append(all, rawSample{t: t, totW: totW, gpus: gpus})
	}
	_ = rows.Close() // MUST close cursor before opening write tx on single-conn SQLite!

	if len(all) < 2 {
		return nil
	}

	type agg struct {
		kwh     float64
		cost    float64
		peakW   float64
		tier    string
		rate    float64
		gpus    map[string]GPUHourlyEntry
		samples int
	}
	buckets := map[string]*agg{}
	for i := 1; i < len(all); i++ {
		prev := all[i-1]
		cur := all[i]
		dt := cur.t.Sub(prev.t).Hours()
		if dt <= 0 || dt > 0.25 {
			continue
		}
		hk := prev.t.UTC().Format("2006-01-02T15")
		a, ok := buckets[hk]
		if !ok {
			tier, rate := sysinfo.LookupRate(cfg, prev.t)
			a = &agg{tier: tier, rate: rate, gpus: map[string]GPUHourlyEntry{}}
			buckets[hk] = a
		}
		avgW := (prev.totW + cur.totW) / 2.0
		dKWh := (avgW / 1000.0) * dt
		a.kwh += dKWh
		a.cost += dKWh * a.rate
		if cur.totW > a.peakW {
			a.peakW = cur.totW
		}
		a.samples++
		for _, g := range prev.gpus {
			gk := (g.PowerW / 1000.0) * dt
			ex := a.gpus[g.UUID]
			if g.Name != "" {
				ex.Name = g.Name
			}
			ex.KWh += gk
			ex.Cost += gk * a.rate
			ex.PowerW += g.PowerW
			ex.Samples++
			a.gpus[g.UUID] = ex
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.Prepare(`INSERT OR REPLACE INTO power_hourly(hour_utc, kwh, cost, peak_power_w, tier_name, rate_per_kwh, gpu_json, samples) VALUES (?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for hk, a := range buckets {
		gb, _ := json.Marshal(a.gpus)
		if _, err := stmt.Exec(hk, a.kwh, a.cost, a.peakW, a.tier, a.rate, string(gb), a.samples); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	log.Printf("[startup] backfilled power_hourly: %d hourly buckets from %d samples in %s", len(buckets), len(all), time.Since(start).Round(time.Millisecond))
	return nil
}

func joinAnd(parts []string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += " AND "
		}
		out += p
	}
	return out
}
