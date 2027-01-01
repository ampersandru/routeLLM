package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/routellm/routellm/internal/config"
	"github.com/routellm/routellm/internal/store"
)

type openRouterPrice struct {
	ID              string
	PriceInPerMTok  float64
	PriceOutPerMTok float64
}

var (
	orCacheMu sync.Mutex
	orCacheAt time.Time
	orCache   map[string]openRouterPrice
)

func fetchOpenRouterCatalog(ctx context.Context, force bool) (map[string]openRouterPrice, error) {
	orCacheMu.Lock()
	if !force && orCache != nil && time.Since(orCacheAt) < 10*time.Minute {
		cp := orCache
		orCacheMu.Unlock()
		return cp, nil
	}
	orCacheMu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://openrouter.ai/api/v1/models", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("openrouter HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var payload struct {
		Data []struct {
			ID      string `json:"id"`
			Pricing struct {
				Prompt     string `json:"prompt"`
				Completion string `json:"completion"`
			} `json:"pricing"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&payload); err != nil {
		return nil, fmt.Errorf("decode openrouter response: %w", err)
	}
	out := make(map[string]openRouterPrice, len(payload.Data))
	for _, m := range payload.Data {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			continue
		}
		pIn, errIn := strconv.ParseFloat(strings.TrimSpace(m.Pricing.Prompt), 64)
		pOut, errOut := strconv.ParseFloat(strings.TrimSpace(m.Pricing.Completion), 64)
		if errIn != nil || errOut != nil || pIn < 0 || pOut < 0 {
			continue
		}
		out[strings.ToLower(id)] = openRouterPrice{
			ID:              id,
			PriceInPerMTok:  pIn * 1_000_000,
			PriceOutPerMTok: pOut * 1_000_000,
		}
	}
	orCacheMu.Lock()
	orCache = out
	orCacheAt = time.Now()
	orCacheMu.Unlock()
	return out, nil
}

// startOpenRouterPricingLoop periodically refreshes pricing for models configured with OpenRouterModel.
func (s *Server) startOpenRouterPricingLoop(ctx context.Context) {
	go func() {
		// Brief startup delay so HTTP listener binds immediately.
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}
		s.syncDueOpenRouterModels(ctx, false)
		tick := time.NewTicker(15 * time.Minute)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				s.syncDueOpenRouterModels(ctx, false)
			}
		}
	}()
}

func (s *Server) syncDueOpenRouterModels(ctx context.Context, forceAll bool) (int, []string) {
	snap := s.snap.Load()
	if snap == nil {
		return 0, nil
	}
	now := time.Now().UTC()
	var dueIdx []int
	for i, m := range snap.Models {
		slug := config.NormalizeOpenRouterModel(m.OpenRouterModel)
		if !m.TrackCosts || slug == "" {
			continue
		}
		hours := m.OpenRouterRefreshHours
		if hours <= 0 {
			hours = 24
		}
		if forceAll || m.OpenRouterLastSyncedAt == "" {
			dueIdx = append(dueIdx, i)
			continue
		}
		last, err := time.Parse(time.RFC3339, m.OpenRouterLastSyncedAt)
		if err != nil || now.Sub(last) >= time.Duration(hours)*time.Hour {
			dueIdx = append(dueIdx, i)
		}
	}
	if len(dueIdx) == 0 {
		return 0, nil
	}
	cat, err := fetchOpenRouterCatalog(ctx, forceAll)
	if err != nil {
		log.Printf("[openrouter] catalog fetch failed: %v", err)
		return 0, []string{err.Error()}
	}
	clone := *snap
	clone.Models = append([]config.RealModel(nil), snap.Models...)
	updated := 0
	var errs []string
	type priceChange struct {
		modelID, label string
		oldIn, oldOut  float64
		newIn, newOut  float64
	}
	var priceChanges []priceChange
	for _, i := range dueIdx {
		m := &clone.Models[i]
		slug := config.NormalizeOpenRouterModel(m.OpenRouterModel)
		m.OpenRouterModel = slug
		p, ok := cat[strings.ToLower(slug)]
		if !ok {
			m.OpenRouterLastError = fmt.Sprintf("model %q not found on OpenRouter", slug)
			errs = append(errs, m.ID+": "+m.OpenRouterLastError)
			continue
		}
		oldIn, oldOut := m.PriceInPerMTok, m.PriceOutPerMTok
		priceDiff := oldIn != p.PriceInPerMTok || oldOut != p.PriceOutPerMTok
		changed := len(m.PriceHistory) == 0 || priceDiff
		m.PriceInPerMTok = p.PriceInPerMTok
		m.PriceOutPerMTok = p.PriceOutPerMTok
		m.OpenRouterLastSyncedAt = now.Format(time.RFC3339)
		m.OpenRouterLastError = ""
		if changed {
			m.PriceHistory = append(m.PriceHistory, config.ModelPriceEvent{
				Date:            m.OpenRouterLastSyncedAt,
				PriceInPerMTok:  p.PriceInPerMTok,
				PriceOutPerMTok: p.PriceOutPerMTok,
				Source:          "openrouter",
			})
			if len(m.PriceHistory) > 200 {
				m.PriceHistory = m.PriceHistory[len(m.PriceHistory)-200:]
			}
		}
		if priceDiff {
			label := m.DisplayName
			if label == "" {
				label = m.UpstreamModel
			}
			if label == "" {
				label = m.ID
			}
			priceChanges = append(priceChanges, priceChange{
				modelID: m.ID, label: label,
				oldIn: oldIn, oldOut: oldOut,
				newIn: p.PriceInPerMTok, newOut: p.PriceOutPerMTok,
			})
		}
		updated++
	}
	if updated == 0 && len(errs) == 0 {
		return 0, nil
	}
	saved, saveErr := s.store.SaveSnapshot(&clone, snap.Version, "openrouter-sync", "Refresh OpenRouter model pricing")
	if saveErr != nil {
		log.Printf("[openrouter] failed to save snapshot: %v", saveErr)
		return 0, append(errs, saveErr.Error())
	}
	s.snap.Store(saved)
	for _, pc := range priceChanges {
		title := fmt.Sprintf("routeLLM Price Change: %s", pc.label)
		body := fmt.Sprintf("Model %s (%s) pricing updated via OpenRouter:\nPrevious: $%.4f / $%.4f per 1M\nNew: $%.4f / $%.4f per 1M",
			pc.label, pc.modelID, pc.oldIn, pc.oldOut, pc.newIn, pc.newOut)
		go s.notifier.SendEvent(saved.Notifications, "price_change", "price:"+pc.modelID+":"+now.Format(time.RFC3339), title, body, false, 0)
	}
	if updated > 0 {
		log.Printf("[openrouter] synced %d model price(s) (policy v%d)", updated, saved.Version)
	}
	return updated, errs
}

func (s *Server) handleOpenRouterSync(w http.ResponseWriter, r *http.Request, sess store.Session) {
	var body struct {
		OpenRouterModel string `json:"openrouter_model"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body)
	if raw := strings.TrimSpace(body.OpenRouterModel); raw != "" {
		slug := config.NormalizeOpenRouterModel(raw)
		cat, err := fetchOpenRouterCatalog(r.Context(), true)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
			return
		}
		p, ok := cat[strings.ToLower(slug)]
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": fmt.Sprintf("model %q not found on OpenRouter", slug)})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"openrouter_model":   p.ID,
			"price_in_per_mtok":  p.PriceInPerMTok,
			"price_out_per_mtok": p.PriceOutPerMTok,
			"synced_at":          time.Now().UTC().Format(time.RFC3339),
		})
		return
	}
	updated, errs := s.syncDueOpenRouterModels(r.Context(), true)
	writeJSON(w, http.StatusOK, map[string]any{
		"updated": updated,
		"errors":  errs,
	})
}
