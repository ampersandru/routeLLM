package store

import (
	"database/sql"
	"log"
	"sort"
	"time"

	"github.com/routellm/routellm/internal/config"
)

type statsHourlyKey struct {
	hourUTC       string
	appName       string
	endpointID    string
	virtualModel  string
	resolvedAlias string
	upstreamModel string
}

type statsHourlyVal struct {
	requests     int64
	success      int64
	errCnt       int64
	canceled     int64
	interrupted  int64
	inTok           int64
	cachedTok       int64
	outTok          int64
	apiSavingUSD    float64
	apiSavingInUSD  float64
	apiSavingOutUSD float64
}

// ModelSavingSummary holds frozen historical savings for one upstream model.
type ModelSavingSummary struct {
	Key             string  `json:"key"`
	Requests        int64   `json:"requests"`
	InputTokens     int64   `json:"input_tokens"`
	OutputTokens    int64   `json:"output_tokens"`
	PriceInPerMTok  float64 `json:"price_in_per_mtok"`
	PriceOutPerMTok float64 `json:"price_out_per_mtok"`
	SavingsInUSD    float64 `json:"savings_in_usd"`
	SavingsOutUSD   float64 `json:"savings_out_usd"`
	SavingsUSD      float64 `json:"savings_usd"`
}

func buildModelPriceMap(snap *config.Snapshot) map[string][2]float64 {
	prices := map[string][2]float64{}
	if snap == nil {
		return prices
	}
	for _, m := range snap.Models {
		p := [2]float64{m.PriceInPerMTok, m.PriceOutPerMTok}
		if m.UpstreamModel != "" {
			prices[m.UpstreamModel] = p
		}
		if m.ID != "" {
			prices[m.ID] = p
		}
	}
	return prices
}

// AddStatsHourlyDelta records one completed request into the frozen stats_hourly rollup table.
// API savings cost is calculated right now using the model's current price so future rate edits don't alter history.
func (s *Store) AddStatsHourlyDelta(startedAt, statusClass, state, appName, endpointID, virtualModel, resolvedAlias, upstreamModel string, inTok, cachedTok, outTok int64, priceInPerMTok, priceOutPerMTok float64) error {
	if len(startedAt) < 13 {
		startedAt = time.Now().UTC().Format(time.RFC3339)
	}
	hourUTC := startedAt[:13]
	isErr := statusClass == "4xx" || statusClass == "5xx" || state == "error"
	var succ, errC, canc, intr int64
	switch {
	case state == "canceled":
		canc = 1
	case state == "interrupted":
		intr = 1
	case isErr:
		errC = 1
	default:
		succ = 1
	}
	savingIn := (float64(inTok) / 1_000_000) * priceInPerMTok
	savingOut := (float64(outTok) / 1_000_000) * priceOutPerMTok
	saving := savingIn + savingOut

	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT INTO stats_hourly(
		hour_utc, app_name, endpoint_id, virtual_model, resolved_alias, upstream_model,
		requests, success_count, error_count, canceled_count, interrupted_count,
		input_tokens, cached_tokens, output_tokens, api_savings_usd, api_savings_in_usd, api_savings_out_usd
	) VALUES (?,?,?,?,?,?, 1,?,?,?,?, ?,?,?,?,?,?)
	ON CONFLICT(hour_utc, app_name, endpoint_id, virtual_model, resolved_alias, upstream_model) DO UPDATE SET
		requests = requests + 1,
		success_count = success_count + excluded.success_count,
		error_count = error_count + excluded.error_count,
		canceled_count = canceled_count + excluded.canceled_count,
		interrupted_count = interrupted_count + excluded.interrupted_count,
		input_tokens = input_tokens + excluded.input_tokens,
		cached_tokens = cached_tokens + excluded.cached_tokens,
		output_tokens = output_tokens + excluded.output_tokens,
		api_savings_usd = api_savings_usd + excluded.api_savings_usd,
		api_savings_in_usd = api_savings_in_usd + excluded.api_savings_in_usd,
		api_savings_out_usd = api_savings_out_usd + excluded.api_savings_out_usd`,
		hourUTC, appName, endpointID, virtualModel, resolvedAlias, upstreamModel,
		succ, errC, canc, intr, inTok, cachedTok, outTok, saving, savingIn, savingOut)
	return err
}

// BackfillStatsHourlyIfEmpty migrates existing requests rows into stats_hourly once if empty.
// Deadlock-free: reads all rows into memory and closes the cursor BEFORE opening a write transaction.
func (s *Store) BackfillStatsHourlyIfEmpty(snap *config.Snapshot) error {
	start := time.Now()
	var cnt int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM stats_hourly`).Scan(&cnt); err != nil || cnt > 0 {
		return err
	}
	prices := buildModelPriceMap(snap)
	rows, err := s.db.Query(`SELECT started_at, status_class, state, app_name, endpoint_id, virtual_model, resolved_alias, COALESCE(NULLIF(upstream_model, ''), public_model), input_tokens, cached_tokens, output_tokens FROM requests`)
	if err != nil {
		return err
	}
	buckets := map[statsHourlyKey]*statsHourlyVal{}
	rawCount := 0
	for rows.Next() {
		var startedAt, sc, state, appName, ep, vModel, rAlias, model string
		var inTok, caTok, outTok sql.NullInt64
		if rows.Scan(&startedAt, &sc, &state, &appName, &ep, &vModel, &rAlias, &model, &inTok, &caTok, &outTok) != nil {
			continue
		}
		rawCount++
		if len(startedAt) < 13 {
			continue
		}
		k := statsHourlyKey{
			hourUTC:       startedAt[:13],
			appName:       appName,
			endpointID:    ep,
			virtualModel:  vModel,
			resolvedAlias: rAlias,
			upstreamModel: model,
		}
		v, ok := buckets[k]
		if !ok {
			v = &statsHourlyVal{}
			buckets[k] = v
		}
		v.requests++
		isErr := sc == "4xx" || sc == "5xx" || state == "error"
		switch {
		case state == "canceled":
			v.canceled++
		case state == "interrupted":
			v.interrupted++
		case isErr:
			v.errCnt++
		default:
			v.success++
		}
		if inTok.Valid {
			v.inTok += inTok.Int64
		}
		if caTok.Valid {
			v.cachedTok += caTok.Int64
		}
		if outTok.Valid {
			v.outTok += outTok.Int64
		}
		pp := prices[model]
		sin := (float64(inTok.Int64) / 1_000_000) * pp[0]
		sout := (float64(outTok.Int64) / 1_000_000) * pp[1]
		v.apiSavingInUSD += sin
		v.apiSavingOutUSD += sout
		v.apiSavingUSD += sin + sout
	}
	_ = rows.Close() // MUST close cursor before write tx!
	if len(buckets) == 0 {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.Prepare(`INSERT OR REPLACE INTO stats_hourly(
		hour_utc, app_name, endpoint_id, virtual_model, resolved_alias, upstream_model,
		requests, success_count, error_count, canceled_count, interrupted_count,
		input_tokens, cached_tokens, output_tokens, api_savings_usd, api_savings_in_usd, api_savings_out_usd
	) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for k, v := range buckets {
		if _, err := stmt.Exec(
			k.hourUTC, k.appName, k.endpointID, k.virtualModel, k.resolvedAlias, k.upstreamModel,
			v.requests, v.success, v.errCnt, v.canceled, v.interrupted,
			v.inTok, v.cachedTok, v.outTok, v.apiSavingUSD, v.apiSavingInUSD, v.apiSavingOutUSD,
		); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	log.Printf("[startup] backfilled stats_hourly: %d hourly buckets from %d requests in %s", len(buckets), rawCount, time.Since(start).Round(time.Millisecond))
	return nil
}

// ComputeStatsFromHourly builds StatsSummary + frozen per-model savings directly from stats_hourly.
func (s *Store) ComputeStatsFromHourly(f RequestFilter, snap *config.Snapshot) (StatsSummary, []ModelSavingSummary, int, error) {
	var st StatsSummary
	var clauses []string
	var args []any
	if f.From != "" {
		if t, err := time.Parse(time.RFC3339, f.From); err == nil {
			clauses = append(clauses, "hour_utc >= ?")
			args = append(args, t.UTC().Format("2006-01-02T15"))
		} else if len(f.From) >= 13 {
			clauses = append(clauses, "hour_utc >= ?")
			args = append(args, f.From[:13])
		}
	}
	if f.To != "" {
		if t, err := time.Parse(time.RFC3339, f.To); err == nil {
			clauses = append(clauses, "hour_utc <= ?")
			args = append(args, t.UTC().Format("2006-01-02T15"))
		} else if len(f.To) >= 13 {
			clauses = append(clauses, "hour_utc <= ?")
			args = append(args, f.To[:13])
		}
	}
	q := `SELECT hour_utc, app_name, endpoint_id, virtual_model, resolved_alias, upstream_model,
		requests, success_count, error_count, canceled_count, interrupted_count,
		input_tokens, cached_tokens, output_tokens, api_savings_usd, api_savings_in_usd, api_savings_out_usd
		FROM stats_hourly`
	if len(clauses) > 0 {
		q += " WHERE " + joinAnd(clauses)
	}
	q += " ORDER BY hour_utc ASC"

	rows, err := s.db.Query(q, args...)
	if err != nil {
		return st, nil, 0, err
	}
	defer rows.Close()

	byApp := map[string]*GroupBreakdown{}
	byEP := map[string]*GroupBreakdown{}
	byVirt := map[string]*GroupBreakdown{}
	byAlias := map[string]*GroupBreakdown{}
	byModel := map[string]*GroupBreakdown{}
	tsMap := map[string]*TimeBucket{}
	savMap := map[string]*ModelSavingSummary{}
	pricedToks := map[string]*[2]int64{}
	prices := buildModelPriceMap(snap)

	addGrp := func(m map[string]*GroupBreakdown, k string, reqs, errs, inT, outT, caT int64) {
		if k == "" {
			k = "(none)"
		}
		g, ok := m[k]
		if !ok {
			g = &GroupBreakdown{Key: k}
			m[k] = g
		}
		g.Requests += reqs
		g.Errors += errs
		g.InputTokens += inT
		g.OutputTokens += outT
		g.CachedTokens += caT
	}

	rowCnt := 0
	for rows.Next() {
		var hUTC, appName, ep, vModel, rAlias, model string
		var reqs, succ, errC, canc, intr, inT, caT, outT int64
		var savUSD, savInUSD, savOutUSD float64
		if err := rows.Scan(&hUTC, &appName, &ep, &vModel, &rAlias, &model, &reqs, &succ, &errC, &canc, &intr, &inT, &caT, &outT, &savUSD, &savInUSD, &savOutUSD); err != nil {
			return st, nil, rowCnt, err
		}
		rowCnt++
		st.TotalRequests += reqs
		st.SuccessCount += succ
		st.ErrorCount += errC
		st.CanceledCount += canc
		st.InterruptedCount += intr
		st.InputTokens += inT
		st.CachedTokens += caT
		st.OutputTokens += outT
		st.EstimatedCostUSD += savUSD

		addGrp(byApp, appName, reqs, errC, inT, outT, caT)
		addGrp(byEP, ep, reqs, errC, inT, outT, caT)
		if vModel != "" {
			addGrp(byVirt, vModel, reqs, errC, inT, outT, caT)
		}
		if rAlias != "" {
			addGrp(byAlias, rAlias, reqs, errC, inT, outT, caT)
		}
		addGrp(byModel, model, reqs, errC, inT, outT, caT)

		tb, ok := tsMap[hUTC]
		if !ok {
			tb = &TimeBucket{Bucket: hUTC}
			tsMap[hUTC] = tb
		}
		tb.Requests += reqs
		tb.InputTokens += inT
		tb.OutputTokens += outT

		if model != "" {
			ms, ok := savMap[model]
			if !ok {
				ms = &ModelSavingSummary{Key: model}
				savMap[model] = ms
			}
			ms.Requests += reqs
			ms.InputTokens += inT
			ms.OutputTokens += outT
			ms.SavingsInUSD += savInUSD
			ms.SavingsOutUSD += savOutUSD
			ms.SavingsUSD += savUSD
			if savInUSD > 0 || savOutUSD > 0 {
				pt := pricedToks[model]
				if pt == nil {
					pt = &[2]int64{}
					pricedToks[model] = pt
				}
				pt[0] += inT
				pt[1] += outT
			}
		}
	}
	st.ByApp = sortedBreakdowns(byApp)
	st.ByEndpoint = sortedBreakdowns(byEP)
	st.ByVirtualModel = sortedBreakdowns(byVirt)
	st.ByAlias = sortedBreakdowns(byAlias)
	st.ByModel = sortedBreakdowns(byModel)

	tsKeys := make([]string, 0, len(tsMap))
	for k := range tsMap {
		tsKeys = append(tsKeys, k)
	}
	sort.Strings(tsKeys)
	st.TimeSeries = make([]TimeBucket, 0, len(tsKeys))
	for _, k := range tsKeys {
		st.TimeSeries = append(st.TimeSeries, *tsMap[k])
	}
	savList := make([]ModelSavingSummary, 0, len(savMap))
	for _, v := range savMap {
		// Compute historical weighted-average $/1M rates using only rows that have split in/out costs
		// so pre-1.16.0 unsplit rows never dilute the displayed average.
		pt := pricedToks[v.Key]
		if pt != nil && pt[0] > 0 && v.SavingsInUSD > 0 {
			v.PriceInPerMTok = (v.SavingsInUSD / float64(pt[0])) * 1_000_000
		}
		if pt != nil && pt[1] > 0 && v.SavingsOutUSD > 0 {
			v.PriceOutPerMTok = (v.SavingsOutUSD / float64(pt[1])) * 1_000_000
		}
		// Fallback for legacy pre-split rows with no split cost data in the window yet.
		if (pt == nil || (pt[0] == 0 && pt[1] == 0)) && v.SavingsUSD > 0 {
			pp := prices[v.Key]
			v.PriceInPerMTok = pp[0]
			v.PriceOutPerMTok = pp[1]
		}
		savList = append(savList, *v)
	}
	sort.Slice(savList, func(i, j int) bool { return savList[i].SavingsUSD > savList[j].SavingsUSD })
	return st, savList, rowCnt, nil
}

// PruneRequestsByHours deletes raw request rows older than `hours` hours (0 = keep all).
// Historic stats_hourly and power_hourly rollups remain completely untouched.
func (s *Store) PruneRequestsByHours(hours int) (int64, error) {
	if hours <= 0 {
		return 0, nil
	}
	cutoff := time.Now().UTC().Add(-time.Duration(hours) * time.Hour).Format(time.RFC3339)
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM requests WHERE started_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
