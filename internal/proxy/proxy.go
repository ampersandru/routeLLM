package proxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/routellm/routellm/internal/admission"
	"github.com/routellm/routellm/internal/auth"
	"github.com/routellm/routellm/internal/config"
	"github.com/routellm/routellm/internal/params"
	"github.com/routellm/routellm/internal/router"
	"github.com/routellm/routellm/internal/telemetry"
)

// RequestRecord is the persisted telemetry row for one logical request.
type RequestRecord struct {
	ID              string   `json:"id"`
	StartedAt       string   `json:"started_at"`
	FinishedAt      string   `json:"finished_at"`
	AppID           string   `json:"app_id"`
	AppName         string   `json:"app_name"`
	CredentialID    string   `json:"credential_id"`
	PublicModel     string   `json:"public_model"`
	ResolvedAlias   string   `json:"resolved_alias"`
	VirtualModel    string   `json:"virtual_model"`
	UpstreamModel   string   `json:"upstream_model"`
	EndpointID      string   `json:"endpoint_id"`
	BackendGroup    string   `json:"backend_group"`
	PolicyVersion   int64    `json:"policy_version"`
	StatusCode      int      `json:"status_code"`
	StatusClass     string   `json:"status_class"`
	ErrorClass      string   `json:"error_class"`
	Stream          bool     `json:"stream"`
	FinishReason    string   `json:"finish_reason"`
	QueueMS         int64    `json:"queue_ms"`
	ConnectMS       int64    `json:"connect_ms"`
	PrefillMS       int64    `json:"prefill_ms"`
	DecodeMS        int64    `json:"decode_ms"`
	TotalMS         int64    `json:"total_ms"`
	TTFTRouterMS    *int64   `json:"ttft_router_ms"`
	TTFTUpstreamMS  *int64   `json:"ttft_upstream_ms"`
	InputTokens     *int     `json:"input_tokens"`
	CachedTokens    *int     `json:"cached_tokens"`
	OutputTokens    *int     `json:"output_tokens"`
	UsageSource     string   `json:"usage_source"`
	PrefillTPS      *float64 `json:"prefill_tps"`
	DecodeTPS       *float64 `json:"decode_tps"`
	DraftAcceptance *float64 `json:"draft_acceptance"`
	ExpertVRAMPct   *float64 `json:"expert_vram_pct"`
	ExpertPCIePct   *float64 `json:"expert_pcie_pct"`
	RouteReasonJSON string   `json:"route_reason_json"`
	RetryCount      int      `json:"retry_count"`
	State           string   `json:"state"`
}

// AttemptRecord is the persisted telemetry row for one upstream attempt.
type AttemptRecord struct {
	ID             string `json:"id"`
	RequestID      string `json:"request_id"`
	AttemptNum     int    `json:"attempt_num"`
	EndpointID     string `json:"endpoint_id"`
	BackendGroup   string `json:"backend_group"`
	UpstreamModel  string `json:"upstream_model"`
	AliasName      string `json:"alias_name"`
	StartedAt      string `json:"started_at"`
	FinishedAt     string `json:"finished_at"`
	StatusCode     int    `json:"status_code"`
	ErrorClass     string `json:"error_class"`
	QueueMS        int64  `json:"queue_ms"`
	ConnectMS      int64  `json:"connect_ms"`
	TotalMS        int64  `json:"total_ms"`
	DecisionReason string `json:"decision_reason"`
}

// AppIdentity carries authenticated caller info attached by auth middleware.
type AppIdentity struct {
	AppID         string
	AppName       string
	CredentialID  string
	AllowedModels []string
}

// Recorder persists request & attempt telemetry asynchronously.
type Recorder interface {
	RecordRequest(rec RequestRecord)
	RecordAttempt(att AttemptRecord)
}

// ActiveRequestInfo describes an in-flight request for the live dashboard.
type ActiveRequestInfo struct {
	ID           string `json:"id"`
	AppName      string `json:"app_name"`
	PublicModel  string `json:"public_model"`
	Alias        string `json:"resolved_alias"`
	EndpointID   string `json:"endpoint_id"`
	BackendGroup string `json:"backend_group"`
	Stream       bool   `json:"stream"`
	StartedAt    string `json:"started_at"`
	ElapsedMS    int64  `json:"elapsed_ms"`
}

type activeEntry struct {
	info  ActiveRequestInfo
	start time.Time
}

// Handler implements the OpenAI-compatible proxy endpoints.
type Handler struct {
	getSnap   func() *config.Snapshot
	adm       *admission.Manager
	tel       *telemetry.Provider
	recorder  Recorder
	keySecret []byte

	OnCircuitOpen func(groupID, endpointID, reason string)
	OnVRAMBlock   func(endpointID, reason string)
	OnTokenUsage      func(appID string, totalTokens int64)
	OnRequestRecorded func(rec RequestRecord)
	GetModelSpend     func(snap *config.Snapshot) map[string]float64

	mu     sync.RWMutex
	active map[string]activeEntry

	preprocSem chan struct{}
	transport  *http.Transport
	insecureT  *http.Transport
}

func NewHandler(getSnap func() *config.Snapshot, adm *admission.Manager, tel *telemetry.Provider, rec Recorder, keySecret []byte) *Handler {
	baseDial := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		Proxy:                 nil, // Never send LAN inference traffic through inherited HTTP proxy
		DialContext:           baseDial.DialContext,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 120 * time.Second,
	}
	insecTr := tr.Clone()
	insecTr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} // Only used if endpoint explicitly enables it
	return &Handler{
		getSnap:    getSnap,
		adm:        adm,
		tel:        tel,
		recorder:   rec,
		keySecret:  keySecret,
		active:     map[string]activeEntry{},
		preprocSem: make(chan struct{}, 4),
		transport:  tr,
		insecureT:  insecTr,
	}
}

func (h *Handler) resolveEndpointKey(ep config.Endpoint) string {
	if ep.APIKeyEnc != "" && len(h.keySecret) > 0 {
		if plain, err := auth.DecryptSecret(h.keySecret, ep.APIKeyEnc); err == nil && plain != "" {
			return plain
		}
	}
	if apiKey, err := config.ResolveSecret(ep.APIKeyRef); err == nil {
		return apiKey
	}
	return ""
}

func (h *Handler) ActiveRequests() []ActiveRequestInfo {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]ActiveRequestInfo, 0, len(h.active))
	for _, e := range h.active {
		info := e.info
		info.ElapsedMS = time.Since(e.start).Milliseconds()
		out = append(out, info)
	}
	return out
}

func (h *Handler) trackStart(recID string, info ActiveRequestInfo) {
	h.mu.Lock()
	h.active[recID] = activeEntry{info: info, start: time.Now()}
	h.mu.Unlock()
}

func (h *Handler) trackEnd(recID string) {
	h.mu.Lock()
	delete(h.active, recID)
	h.mu.Unlock()
}

// HandleModels serves GET /v1/models scoped to the authenticated app's allowed models.
// Consumes zero inference slots and never wakes any model.
func (h *Handler) HandleModels(w http.ResponseWriter, r *http.Request, ident AppIdentity) {
	snap := h.getSnap()
	allowed := makeAllowedSet(ident.AllowedModels)
	type modelObj struct {
		ID      string `json:"id"`
		Object  string `json:"object"`
		Created int64  `json:"created"`
		OwnedBy string `json:"owned_by"`
	}
	var data []modelObj
	for _, name := range snap.PublicModelNames() {
		if allowed["*"] || allowed[name] {
			data = append(data, modelObj{
				ID:      name,
				Object:  "model",
				Created: 0,
				OwnedBy: "routellm",
			})
		}
	}
	if data == nil {
		data = []modelObj{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"object": "list",
		"data":   data,
	})
}

// HandleChatCompletions serves POST /v1/chat/completions (streaming and non-streaming).
func (h *Handler) HandleChatCompletions(w http.ResponseWriter, r *http.Request, ident AppIdentity) {
	snap := h.getSnap()
	reqStart := time.Now().UTC()
	reqID := newID("req")

	// Bound concurrent large-body preprocessing separately from inference slots.
	select {
	case h.preprocSem <- struct{}{}:
		defer func() { <-h.preprocSem }()
	case <-r.Context().Done():
		return
	}

	maxBody := snap.Server.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = 32 * 1024 * 1024
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeOpenAIError(w, http.StatusRequestEntityTooLarge, "invalid_request_error", "request body exceeds configured limit")
			return
		}
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "failed to read request body")
		return
	}
	if len(rawBody) == 0 {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "empty request body")
		return
	}

	var clientBody map[string]any
	if err := json.Unmarshal(rawBody, &clientBody); err != nil || clientBody == nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "request body must be a valid JSON object")
		return
	}

	publicModel, _ := clientBody["model"].(string)
	if publicModel == "" {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "missing required field 'model'")
		return
	}
	stream, _ := clientBody["stream"].(bool)

	var spendMap map[string]float64
	if h.GetModelSpend != nil {
		spendMap = h.GetModelSpend(snap)
	}
	facts := router.RequestFacts{
		Model:           publicModel,
		AppName:         ident.AppName,
		PayloadBytes:    int64(len(rawBody)),
		EstimatedTokens: router.EstimateTextTokens(clientBody),
		ModelSpendUSD:   spendMap,
		HasMedia:        router.HasMedia(clientBody["messages"]),
		HasTools:        router.HasTools(clientBody),
		AllowedSet:      makeAllowedSet(ident.AllowedModels),
	}

	dec, err := router.Plan(snap, h.adm, h.tel, facts)
	if err != nil {
		msg := err.Error()
		if strings.HasPrefix(msg, "forbidden:") {
			writeOpenAIError(w, http.StatusForbidden, "permission_error", msg)
			return
		}
		if strings.HasPrefix(msg, "unknown model") {
			writeOpenAIError(w, http.StatusNotFound, "invalid_request_error", msg)
			return
		}
		writeOpenAIError(w, http.StatusServiceUnavailable, "routing_error", msg)
		return
	}

	// Atomically reserve a backend slot. If virtual and primary was busy, we already tried
	// to pick an idle secondary in Plan; re-check atomically so concurrent arrivals cannot race.
	queueStart := time.Now()
	var lease *admission.Lease
	var queueDur time.Duration

	if dec.IsVirtual && dec.Virtual != nil {
		for _, ev := range dec.Evaluations {
			if !ev.Eligible {
				continue
			}
			candAlias, okA := snap.FindAliasByName(ev.AliasName)
			if !okA {
				continue
			}
			candModel, okM := snap.FindModel(candAlias.ModelID)
			if !okM {
				continue
			}
			candEP, okE := snap.FindEndpoint(candModel.EndpointID)
			if !okE {
				continue
			}
			tryLease, tryErr := h.adm.TryAcquire(candEP.GroupID)
			if tryErr == nil && tryLease != nil {
				lease = tryLease
				dec.ChosenAlias = candAlias
				dec.ChosenModel = candModel
				dec.ChosenEP = candEP
				dec.AliasName = candAlias.Name
				dec.EndpointID = candEP.ID
				dec.GroupID = candEP.GroupID
				dec.UpstreamModel = candModel.UpstreamModel
				queueDur = time.Since(queueStart)
				break
			}
		}
	}

	if lease == nil {
		// Wait on primary (or pinned alias) bounded queue.
		qTimeout := time.Duration(snap.Server.QueueTimeoutSec) * time.Second
		if qTimeout <= 0 {
			qTimeout = 840 * time.Second
		}
		lease, queueDur, err = h.adm.Acquire(r.Context(), dec.GroupID, ident.AppID, qTimeout)
		// If the primary group is circuit-open (or queue full) on a virtual model, automatically fail over
		// to the first capable non-circuit-open candidate (e.g. 5060ti:vision when strata is down).
		if err != nil && dec.IsVirtual && dec.Virtual != nil && (errors.Is(err, admission.ErrCircuitOpen) || errors.Is(err, admission.ErrQueueFull)) {
			for _, candName := range dec.Virtual.Candidates {
				if candName == dec.AliasName {
					continue
				}
				candAlias, okA := snap.FindAliasByName(candName)
				if !okA || !candAlias.Enabled {
					continue
				}
				candModel, okM := snap.FindModel(candAlias.ModelID)
				if !okM {
					continue
				}
				if facts.HasMedia && !candModel.Capabilities.Vision {
					continue
				}
				if facts.HasTools && !candModel.Capabilities.Tools {
					continue
				}
				candEP, okE := snap.FindEndpoint(candModel.EndpointID)
				if !okE || !candEP.Enabled || candEP.GroupID == dec.GroupID {
					continue
				}
				altLease, altQDur, altErr := h.adm.Acquire(r.Context(), candEP.GroupID, ident.AppID, qTimeout)
				if altErr == nil && altLease != nil {
					lease = altLease
					queueDur = altQDur
					err = nil
					dec.ChosenAlias = candAlias
					dec.ChosenModel = candModel
					dec.ChosenEP = candEP
					dec.AliasName = candAlias.Name
					dec.EndpointID = candEP.ID
					dec.GroupID = candEP.GroupID
					dec.UpstreamModel = candModel.UpstreamModel
					dec.MatchedRules = append(dec.MatchedRules, "auto_failover:"+candAlias.Name)
					break
				}
			}
		}
		if err != nil {
			status := http.StatusServiceUnavailable
			errClass := "queue_timeout"
			if errors.Is(err, admission.ErrQueueFull) {
				status = http.StatusTooManyRequests
				errClass = "queue_full"
				w.Header().Set("Retry-After", "2")
			} else if errors.Is(err, admission.ErrCircuitOpen) {
				errClass = "circuit_open"
				w.Header().Set("Retry-After", "10")
				if h.OnCircuitOpen != nil {
					go h.OnCircuitOpen(dec.GroupID, dec.EndpointID, err.Error())
				}
			}
			if errors.Is(err, context.Canceled) {
				return
			}
			if h.recorder != nil {
				nowStr := time.Now().UTC().Format(time.RFC3339Nano)
				reasonBytes, _ := json.Marshal(map[string]any{"error": err.Error(), "error_class": errClass})
				virtName := ""
				if dec.Virtual != nil {
					virtName = dec.Virtual.Name
				}
				h.recorder.RecordRequest(RequestRecord{
					ID:              reqID,
					AppID:           ident.AppID,
					AppName:         ident.AppName,
					CredentialID:    ident.CredentialID,
					PublicModel:     publicModel,
					VirtualModel:    virtName,
					ResolvedAlias:   dec.AliasName,
					UpstreamModel:   dec.UpstreamModel,
					EndpointID:      dec.EndpointID,
					BackendGroup:    dec.GroupID,
					RouteReasonJSON: string(reasonBytes),
					StartedAt:       reqStart.Format(time.RFC3339Nano),
					FinishedAt:      nowStr,
					State:           "error",
					StatusCode:      status,
					StatusClass:     "5xx",
					ErrorClass:      errClass,
					PolicyVersion:   snap.Version,
				})
			}
			writeOpenAIError(w, status, "server_busy", err.Error())
			return
		}
	}
	// Wrap in a closure so failover reassignment (`lease = altLease`) always releases
	// the CURRENT active lease instead of the original one.
	defer func() {
		if lease != nil {
			lease.Release()
		}
	}()

	// Apply deterministic parameter precedence & backend-specific adapter AFTER slot selection.
	upstreamBody, _, err := params.Transform(clientBody, dec.Virtual, dec.ChosenAlias, dec.ChosenModel, dec.ChosenEP)
	if err != nil {
		var ve *params.ValidationError
		if errors.As(err, &ve) {
			writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", ve.Message)
			return
		}
		writeOpenAIError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}

	payloadBytes, err := json.Marshal(upstreamBody)
	if err != nil {
		writeOpenAIError(w, http.StatusInternalServerError, "internal_error", "failed to encode upstream request")
		return
	}

	// Build upstream request with safe /v1 URL joining.
	targetURL := config.JoinEndpointURL(dec.ChosenEP.BaseURL, "/v1/chat/completions")
	totalTimeout := time.Duration(snap.Server.TotalTimeoutSec) * time.Second
	if totalTimeout <= 0 {
		totalTimeout = 900 * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), totalTimeout)
	defer cancel()

	upReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(payloadBytes))
	if err != nil {
		writeOpenAIError(w, http.StatusInternalServerError, "internal_error", "invalid upstream URL")
		return
	}
	upReq.Header.Set("Content-Type", "application/json")
	upReq.Header.Set("X-Request-ID", reqID)
	if apiKey := h.resolveEndpointKey(dec.ChosenEP); apiKey != "" {
		upReq.Header.Set("Authorization", "Bearer "+apiKey)
	}

	h.trackStart(reqID, ActiveRequestInfo{
		ID:           reqID,
		AppName:      ident.AppName,
		PublicModel:  publicModel,
		Alias:        dec.AliasName,
		EndpointID:   dec.EndpointID,
		BackendGroup: dec.GroupID,
		Stream:       stream,
		StartedAt:    reqStart.Format(time.RFC3339),
	})
	defer h.trackEnd(reqID)

	attID := newID("att")
	attStart := time.Now().UTC()
	connectStart := time.Now()

	tr := h.transport
	if dec.ChosenEP.TLSInsecureSkip {
		tr = h.insecureT
	}
	client := &http.Client{Transport: tr}
	resp, err := client.Do(upReq)
	connectDur := time.Since(connectStart)

	// Pre-header automatic failover for virtual models: if the primary fails to connect, returns 5xx,
	// 404 (e.g. model swapped/unloaded on upstream), or 429 BEFORE any response headers/body are sent
	// to the client, try the next eligible candidate alias.
	retryCount := 0
	var failedAttempts []AttemptRecord
	if dec.IsVirtual && dec.Virtual != nil && (err != nil || resp.StatusCode >= 500 || resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusTooManyRequests) && !errors.Is(r.Context().Err(), context.Canceled) {
		firstGroup := dec.GroupID
		h.adm.RecordFailure(firstGroup)
		for _, candName := range dec.Virtual.Candidates {
			if candName == dec.AliasName {
				continue
			}
			candAlias, okA := snap.FindAliasByName(candName)
			if !okA || !candAlias.Enabled {
				continue
			}
			candModel, okM := snap.FindModel(candAlias.ModelID)
			if !okM {
				continue
			}
			candEP, okE := snap.FindEndpoint(candModel.EndpointID)
			if !okE || !candEP.Enabled {
				continue
			}
			if facts.HasMedia && !candModel.Capabilities.Vision {
				continue
			}
			if facts.HasTools && !candModel.Capabilities.Tools {
				continue
			}
			altLease, altErr := h.adm.TryAcquire(candEP.GroupID)
			if altErr != nil || altLease == nil {
				continue
			}
			altBody, _, trErr := params.Transform(clientBody, dec.Virtual, candAlias, candModel, candEP)
			if trErr != nil {
				altLease.Release()
				continue
			}
			altPayload, mErr := json.Marshal(altBody)
			if mErr != nil {
				altLease.Release()
				continue
			}
			if resp != nil {
				_ = resp.Body.Close()
			}
			altURL := config.JoinEndpointURL(candEP.BaseURL, "/v1/chat/completions")
			altReq, rErr := http.NewRequestWithContext(ctx, http.MethodPost, altURL, bytes.NewReader(altPayload))
			if rErr != nil {
				altLease.Release()
				continue
			}
			altReq.Header.Set("Content-Type", "application/json")
			altReq.Header.Set("X-Request-ID", reqID)
			if apiKey := h.resolveEndpointKey(candEP); apiKey != "" {
				altReq.Header.Set("Authorization", "Bearer "+apiKey)
			}
			altTr := h.transport
			if candEP.TLSInsecureSkip {
				altTr = h.insecureT
			}
			altClient := &http.Client{Transport: altTr}
			retryCount++
			altStart := time.Now()
			altResp, altDoErr := altClient.Do(altReq)
			connectDur = time.Since(altStart)
			// Buffer failed attempt record so it is persisted AFTER the parent requests row (prevents FK rollback).
			errCls := "upstream_connect_error"
			sc := 0
			if resp != nil {
				sc = resp.StatusCode
				errCls = fmt.Sprintf("http_%d", sc)
			}
			failedAttempts = append(failedAttempts, AttemptRecord{
				ID: newID("att"), RequestID: reqID, AttemptNum: retryCount,
				EndpointID: dec.EndpointID, BackendGroup: dec.GroupID, UpstreamModel: dec.UpstreamModel,
				AliasName: dec.AliasName, StartedAt: attStart.Format(time.RFC3339Nano),
				FinishedAt: time.Now().UTC().Format(time.RFC3339Nano), StatusCode: sc,
				ErrorClass: errCls, DecisionReason: "failed_over_to_" + candAlias.Name,
			})
			// Switch active lease & decision to fallback candidate.
			lease.Release()
			lease = altLease
			dec.ChosenAlias = candAlias
			dec.ChosenModel = candModel
			dec.ChosenEP = candEP
			dec.AliasName = candAlias.Name
			dec.EndpointID = candEP.ID
			dec.GroupID = candEP.GroupID
			dec.UpstreamModel = candModel.UpstreamModel
			dec.MatchedRules = append(dec.MatchedRules, "auto_failover:"+candAlias.Name)
			resp = altResp
			err = altDoErr
			attStart = altStart.UTC()
			if err == nil && resp.StatusCode < 500 {
				break
			}
		}
	}

	routeReasonBytes, _ := json.Marshal(dec)
	rec := RequestRecord{
		ID:              reqID,
		StartedAt:       reqStart.Format(time.RFC3339Nano),
		AppID:           ident.AppID,
		AppName:         ident.AppName,
		CredentialID:    ident.CredentialID,
		PublicModel:     publicModel,
		ResolvedAlias:   dec.AliasName,
		EndpointID:      dec.EndpointID,
		BackendGroup:    dec.GroupID,
		UpstreamModel:   dec.UpstreamModel,
		PolicyVersion:   snap.Version,
		Stream:          stream,
		QueueMS:         queueDur.Milliseconds(),
		ConnectMS:       connectDur.Milliseconds(),
		UsageSource:     "unknown",
		RouteReasonJSON: string(routeReasonBytes),
		RetryCount:      retryCount,
		State:           "completed",
	}
	if dec.IsVirtual {
		rec.VirtualModel = publicModel
	}

	if err != nil {
		// Client canceled before response headers.
		if errors.Is(r.Context().Err(), context.Canceled) {
			rec.StatusCode = 499
			rec.StatusClass = "canceled"
			rec.ErrorClass = "client_canceled"
			rec.State = "canceled"
		} else {
			h.adm.RecordFailure(dec.GroupID)
			rec.StatusCode = http.StatusBadGateway
			rec.StatusClass = "5xx"
			rec.ErrorClass = "upstream_connect_error"
			rec.State = "error"
			writeOpenAIError(w, http.StatusBadGateway, "upstream_error", "upstream backend connection failed")
		}
		rec.FinishedAt = time.Now().UTC().Format(time.RFC3339Nano)
		rec.TotalMS = time.Since(reqStart).Milliseconds()
		h.persist(rec, attID, attStart, dec, queueDur, connectDur, "upstream_error", failedAttempts...)
		return
	}
	defer resp.Body.Close()

	rec.StatusCode = resp.StatusCode
	rec.StatusClass = statusClass(resp.StatusCode)
	if resp.StatusCode >= 500 {
		h.adm.RecordFailure(dec.GroupID)
		rec.ErrorClass = fmt.Sprintf("http_%d", resp.StatusCode)
		rec.State = "error"
	} else {
		// 2xx or 4xx client errors never trip the backend circuit breaker.
		h.adm.RecordSuccess(dec.GroupID)
		if resp.StatusCode >= 400 {
			rec.ErrorClass = fmt.Sprintf("http_%d", resp.StatusCode)
			rec.State = "error"
		}
	}

	// Propagate safe headers.
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	if ra := resp.Header.Get("Retry-After"); ra != "" {
		w.Header().Set("Retry-After", ra)
	}
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("X-Request-ID", reqID)
	w.Header().Set("X-RouteLLM-Backend", dec.GroupID)
	w.Header().Set("X-RouteLLM-Alias", dec.AliasName)
	w.Header().Set("X-RouteLLM-Endpoint", dec.EndpointID)
	w.WriteHeader(resp.StatusCode)

	flusher, _ := w.(http.Flusher)
	isSSE := stream && strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream")

	if isSSE && resp.StatusCode == http.StatusOK {
		h.streamSSE(r.Context(), w, flusher, resp.Body, &rec, reqStart, connectStart, snap.Server.MaxSSEEventBytes)
	} else {
		body, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			if errors.Is(r.Context().Err(), context.Canceled) {
				rec.State = "canceled"
				rec.ErrorClass = "client_canceled"
			} else {
				rec.State = "error"
				rec.ErrorClass = "upstream_read_error"
			}
		} else {
			_, _ = w.Write(body)
			if flusher != nil {
				flusher.Flush()
			}
			extractUsageFromJSON(body, &rec)
		}
	}

	rec.FinishedAt = time.Now().UTC().Format(time.RFC3339Nano)
	rec.TotalMS = time.Since(reqStart).Milliseconds()
	if rec.DecodeTPS == nil && rec.OutputTokens != nil && *rec.OutputTokens > 0 && rec.DecodeMS > 0 {
		tps := float64(*rec.OutputTokens) / (float64(rec.DecodeMS) / 1000.0)
		rec.DecodeTPS = &tps
	}
	h.persist(rec, attID, attStart, dec, queueDur, connectDur, rec.ErrorClass, failedAttempts...)
}

func (h *Handler) streamSSE(
	ctx context.Context,
	w http.ResponseWriter,
	flusher http.Flusher,
	body io.Reader,
	rec *RequestRecord,
	reqStart, connectStart time.Time,
	maxEventBytes int,
) {
	if maxEventBytes <= 0 {
		maxEventBytes = 4 * 1024 * 1024
	}
	br := bufio.NewReaderSize(body, 64*1024)
	var firstDeltaAt time.Time
	var lineBuf bytes.Buffer

	for {
		select {
		case <-ctx.Done():
			rec.State = "canceled"
			rec.ErrorClass = "client_canceled"
			return
		default:
		}

		chunk, err := br.ReadBytes('\n')
		if len(chunk) > 0 {
			if _, wErr := w.Write(chunk); wErr != nil {
				rec.State = "canceled"
				rec.ErrorClass = "client_disconnect"
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
			// Bounded parser buffer for incremental usage / TTFT extraction.
			if lineBuf.Len()+len(chunk) <= maxEventBytes {
				lineBuf.Write(chunk)
			}
			if bytes.HasSuffix(chunk, []byte("\n")) {
				line := strings.TrimSpace(lineBuf.String())
				lineBuf.Reset()
				if strings.HasPrefix(line, "data:") {
					payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
					if payload != "" && payload != "[DONE]" {
						if firstDeltaAt.IsZero() && isContentOrToolOrReasoningDelta(payload) {
							firstDeltaAt = time.Now()
							routerTTFT := firstDeltaAt.Sub(reqStart).Milliseconds()
							upTTFT := firstDeltaAt.Sub(connectStart).Milliseconds()
							rec.TTFTRouterMS = &routerTTFT
							rec.TTFTUpstreamMS = &upTTFT
							rec.PrefillMS = upTTFT
						}
						extractUsageFromJSON([]byte(payload), rec)
					}
				}
			}
		}
		if err != nil {
			if err != io.EOF {
				if errors.Is(ctx.Err(), context.Canceled) {
					rec.State = "canceled"
					rec.ErrorClass = "client_canceled"
				} else {
					rec.State = "error"
					rec.ErrorClass = "stream_read_error"
				}
			}
			break
		}
	}
	if !firstDeltaAt.IsZero() {
		rec.DecodeMS = time.Since(firstDeltaAt).Milliseconds()
	}
}

func isContentOrToolOrReasoningDelta(payload string) bool {
	var env struct {
		Choices []struct {
			Delta struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
				Reasoning        string `json:"reasoning"`
				ToolCalls        []any  `json:"tool_calls"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if err := json.Unmarshal([]byte(payload), &env); err != nil {
		return false
	}
	for _, c := range env.Choices {
		if c.Delta.Content != "" || c.Delta.ReasoningContent != "" || c.Delta.Reasoning != "" || len(c.Delta.ToolCalls) > 0 {
			return true
		}
	}
	return false
}

func extractUsageFromJSON(raw []byte, rec *RequestRecord) {
	var env struct {
		Choices []struct {
			FinishReason *string `json:"finish_reason"`
		} `json:"choices"`
		Usage *struct {
			PromptTokens        *int `json:"prompt_tokens"`
			CompletionTokens    *int `json:"completion_tokens"`
			PromptTokensDetails *struct {
				CachedTokens *int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
		} `json:"usage"`
		Timings *struct {
			PredictedPerSecond *float64 `json:"predicted_per_second"`
			PromptPerSecond    *float64 `json:"prompt_per_second"`
		} `json:"timings"`
		BasaltMetrics *struct {
			DraftAcceptance *float64 `json:"draft_acceptance"`
			ExpertVRAMPct   *float64 `json:"expert_vram_pct"`
			ExpertPCIePct   *float64 `json:"expert_pcie_pct"`
		} `json:"basalt_metrics"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return
	}
	for _, c := range env.Choices {
		if c.FinishReason != nil && *c.FinishReason != "" {
			rec.FinishReason = *c.FinishReason
		}
	}
	if env.Usage != nil {
		if env.Usage.PromptTokens != nil {
			v := *env.Usage.PromptTokens
			rec.InputTokens = &v
			rec.UsageSource = "backend"
		}
		if env.Usage.CompletionTokens != nil {
			v := *env.Usage.CompletionTokens
			rec.OutputTokens = &v
			rec.UsageSource = "backend"
		}
		if env.Usage.PromptTokensDetails != nil && env.Usage.PromptTokensDetails.CachedTokens != nil {
			v := *env.Usage.PromptTokensDetails.CachedTokens
			rec.CachedTokens = &v
		}
	}
	if env.Timings != nil {
		if env.Timings.PredictedPerSecond != nil {
			v := *env.Timings.PredictedPerSecond
			rec.DecodeTPS = &v
		}
		if env.Timings.PromptPerSecond != nil {
			v := *env.Timings.PromptPerSecond
			rec.PrefillTPS = &v
		}
	}
	if env.BasaltMetrics != nil {
		rec.DraftAcceptance = env.BasaltMetrics.DraftAcceptance
		rec.ExpertVRAMPct = env.BasaltMetrics.ExpertVRAMPct
		rec.ExpertPCIePct = env.BasaltMetrics.ExpertPCIePct
	}
}

// UnloadEndpoint invokes a vendor-specific unload endpoint (e.g. Basalt POST /v1/unload).
// Refuses to unload when the backend concurrency group has active requests.
func (h *Handler) UnloadEndpoint(ctx context.Context, endpointID string) error {
	snap := h.getSnap()
	ep, ok := snap.FindEndpoint(endpointID)
	if !ok {
		return fmt.Errorf("unknown endpoint %q", endpointID)
	}
	if !ep.SupportsUnload || ep.UnloadPath == "" {
		return fmt.Errorf("endpoint %q does not support unload", endpointID)
	}
	for _, gs := range h.adm.Status() {
		if gs.ID == ep.GroupID && gs.Active > 0 {
			return fmt.Errorf("cannot unload %q: %d active request(s) in group %q", ep.ID, gs.Active, gs.ID)
		}
	}
	u := config.JoinEndpointURL(ep.BaseURL, ep.UnloadPath)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, nil)
	if err != nil {
		return err
	}
	if key := h.resolveEndpointKey(ep); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	c := &http.Client{Transport: h.transport, Timeout: 15 * time.Second}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("unload returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func (h *Handler) persist(rec RequestRecord, attID string, attStart time.Time, dec *router.Decision, qDur, cDur time.Duration, errClass string, failedAttempts ...AttemptRecord) {
	if h.OnTokenUsage != nil {
		var tot int64
		if rec.InputTokens != nil {
			tot += int64(*rec.InputTokens)
		}
		if rec.OutputTokens != nil {
			tot += int64(*rec.OutputTokens)
		}
		if tot > 0 {
			h.OnTokenUsage(rec.AppID, tot)
		}
	}
	if h.recorder == nil {
		return
	}
	h.recorder.RecordRequest(rec)
	if h.OnRequestRecorded != nil {
		h.OnRequestRecorded(rec)
	}
	for _, fa := range failedAttempts {
		h.recorder.RecordAttempt(fa)
	}
	h.recorder.RecordAttempt(AttemptRecord{
		ID:             attID,
		RequestID:      rec.ID,
		AttemptNum:     len(failedAttempts) + 1,
		EndpointID:     dec.EndpointID,
		BackendGroup:   dec.GroupID,
		UpstreamModel:  dec.UpstreamModel,
		AliasName:      dec.AliasName,
		StartedAt:      attStart.Format(time.RFC3339Nano),
		FinishedAt:     rec.FinishedAt,
		StatusCode:     rec.StatusCode,
		ErrorClass:     errClass,
		QueueMS:        qDur.Milliseconds(),
		ConnectMS:      cDur.Milliseconds(),
		TotalMS:        rec.TotalMS,
		DecisionReason: "primary_selected",
	})
}

func makeAllowedSet(models []string) map[string]bool {
	s := map[string]bool{}
	for _, m := range models {
		s[m] = true
	}
	return s
}

func statusClass(code int) string {
	switch {
	case code >= 200 && code < 300:
		return "2xx"
	case code >= 400 && code < 500:
		return "4xx"
	case code >= 500:
		return "5xx"
	default:
		return "other"
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeOpenAIError(w http.ResponseWriter, status int, errType, msg string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]any{
			"message": msg,
			"type":    errType,
		},
	})
}

func newID(prefix string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return prefix + "_" + hex.EncodeToString(b)
}
