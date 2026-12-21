package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/routellm/routellm/internal/admission"
	"github.com/routellm/routellm/internal/config"
	"github.com/routellm/routellm/internal/router"
)

// HandlePassthrough proxies auxiliary OpenAI-compatible & local inference endpoints
// such as /v1/embeddings, /v1/rerank, /rerank, and /v1/decisions.
func (h *Handler) HandlePassthrough(relPath string) func(http.ResponseWriter, *http.Request, AppIdentity) {
	return func(w http.ResponseWriter, r *http.Request, ident AppIdentity) {
		snap := h.getSnap()
		reqStart := time.Now().UTC()
		reqID := newID("req")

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
		var body map[string]any
		if err := json.Unmarshal(rawBody, &body); err != nil || body == nil {
			writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "request body must be a valid JSON object")
			return
		}
		publicModel, _ := body["model"].(string)
		if publicModel == "" {
			// Allow model-less requests (e.g. TEI /rerank, Hindsight /v1/systemone) when a single matching alias exists.
			wantAdapter := "passthrough"
			switch {
			case strings.Contains(relPath, "rerank"):
				wantAdapter = "rerank"
			case strings.Contains(relPath, "embedding"):
				wantAdapter = "embedding"
			}
			var matches []string
			for _, a := range snap.Aliases {
				if !a.Enabled {
					continue
				}
				if m, ok := snap.FindModel(a.ModelID); ok {
					if ep, ok2 := snap.FindEndpoint(m.EndpointID); ok2 && ep.Enabled && ep.Adapter == wantAdapter {
						matches = append(matches, a.Name)
					}
				}
			}
			if len(matches) == 1 {
				publicModel = matches[0]
			} else {
				writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "missing required field 'model'")
				return
			}
		}

		dec, err := router.Plan(snap, h.adm, h.tel, router.RequestFacts{
			Model:        publicModel,
			PayloadBytes: int64(len(rawBody)),
			AllowedSet:   makeAllowedSet(ident.AllowedModels),
		})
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

		qTimeout := time.Duration(snap.Server.QueueTimeoutSec) * time.Second
		if qTimeout <= 0 {
			qTimeout = 120 * time.Second
		}
		lease, queueDur, err := h.adm.Acquire(r.Context(), dec.GroupID, ident.AppID, qTimeout)
		if err != nil {
			status := http.StatusServiceUnavailable
			if errors.Is(err, admission.ErrQueueFull) {
				status = http.StatusTooManyRequests
				w.Header().Set("Retry-After", "2")
			}
			writeOpenAIError(w, status, "server_busy", err.Error())
			return
		}
		defer lease.Release()

		// Rewrite model to exact upstream deployment ID; keep all other fields intact.
		body["model"] = dec.UpstreamModel
		outBytes, err := json.Marshal(body)
		if err != nil {
			writeOpenAIError(w, http.StatusInternalServerError, "internal_error", "failed to encode upstream request")
			return
		}

		targetURL := config.JoinEndpointURL(dec.ChosenEP.BaseURL, relPath)
		totalTimeout := time.Duration(snap.Server.TotalTimeoutSec) * time.Second
		if totalTimeout <= 0 {
			totalTimeout = 120 * time.Second
		}
		ctx, cancel := context.WithTimeout(r.Context(), totalTimeout)
		defer cancel()

		upReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(outBytes))
		if err != nil {
			writeOpenAIError(w, http.StatusInternalServerError, "internal_error", "invalid upstream URL")
			return
		}
		upReq.Header.Set("Content-Type", "application/json")
		upReq.Header.Set("X-Request-ID", reqID)
		if key := h.resolveEndpointKey(dec.ChosenEP); key != "" {
			upReq.Header.Set("Authorization", "Bearer "+key)
		}

		tr := h.transport
		if dec.ChosenEP.TLSInsecureSkip {
			tr = h.insecureT
		}
		c := &http.Client{Transport: tr}
		attStart := time.Now().UTC()
		connectStart := time.Now()
		resp, err := c.Do(upReq)
		connectDur := time.Since(connectStart)

		routeReasonBytes, _ := json.Marshal(dec)
		rec := RequestRecord{
			ID:              reqID,
			StartedAt:       reqStart.Format(time.RFC3339Nano),
			AppID:           ident.AppID,
			AppName:         ident.AppName,
			CredentialID:    ident.CredentialID,
			PublicModel:     publicModel,
			ResolvedAlias:   dec.AliasName,
			UpstreamModel:   dec.UpstreamModel,
			EndpointID:      dec.EndpointID,
			BackendGroup:    dec.GroupID,
			PolicyVersion:   snap.Version,
			QueueMS:         queueDur.Milliseconds(),
			ConnectMS:       connectDur.Milliseconds(),
			UsageSource:     "unknown",
			RouteReasonJSON: string(routeReasonBytes),
			State:           "completed",
		}
		if dec.IsVirtual {
			rec.VirtualModel = publicModel
		}

		if err != nil {
			h.adm.RecordFailure(dec.GroupID)
			rec.StatusCode = http.StatusBadGateway
			rec.StatusClass = "5xx"
			rec.ErrorClass = "upstream_connect_error"
			rec.State = "error"
			rec.FinishedAt = time.Now().UTC().Format(time.RFC3339Nano)
			rec.TotalMS = time.Since(reqStart).Milliseconds()
			h.persist(rec, newID("att"), attStart, dec, queueDur, connectDur, rec.ErrorClass)
			writeOpenAIError(w, http.StatusBadGateway, "upstream_error", "upstream backend connection failed")
			return
		}
		defer resp.Body.Close()

		respBody, _ := io.ReadAll(resp.Body)
		rec.StatusCode = resp.StatusCode
		rec.StatusClass = statusClass(resp.StatusCode)
		if resp.StatusCode >= 500 {
			h.adm.RecordFailure(dec.GroupID)
			rec.State = "error"
		} else {
			h.adm.RecordSuccess(dec.GroupID)
			if resp.StatusCode >= 400 {
				rec.State = "error"
			}
		}
		extractUsageFromJSON(respBody, &rec)
		rec.FinishedAt = time.Now().UTC().Format(time.RFC3339Nano)
		rec.TotalMS = time.Since(reqStart).Milliseconds()
		h.persist(rec, newID("att"), attStart, dec, queueDur, connectDur, rec.ErrorClass)

		if ct := resp.Header.Get("Content-Type"); ct != "" {
			w.Header().Set("Content-Type", ct)
		} else {
			w.Header().Set("Content-Type", "application/json")
		}
		w.Header().Set("X-Request-ID", reqID)
		w.Header().Set("X-RouteLLM-Backend", dec.GroupID)
		w.Header().Set("X-RouteLLM-Alias", dec.AliasName)
		w.Header().Set("X-RouteLLM-Endpoint", dec.EndpointID)
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(respBody)
	}
}
