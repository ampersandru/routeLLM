package proxy

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/routellm/routellm/internal/admission"
	"github.com/routellm/routellm/internal/config"
	"github.com/routellm/routellm/internal/telemetry"
)

func TestEmbeddingsAndRerankPassthrough(t *testing.T) {
	var seenPath, seenModel string
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.Path
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		seenModel, _ = body["model"].(string)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "embeddings") {
			_, _ = w.Write([]byte(`{"object":"list","data":[{"embedding":[0.1,0.2]}],"usage":{"prompt_tokens":12}}`))
			return
		}
		_, _ = w.Write([]byte(`{"results":[{"index":0,"relevance_score":0.95}]}`))
	}))
	defer mock.Close()

	snap := config.DefaultSnapshot()
	snap.Groups = append(snap.Groups, config.GroupConfig{ID: "aux", Name: "Aux", Capacity: 2})
	snap.Endpoints = append(snap.Endpoints, config.Endpoint{
		ID: "ep-embed", Name: "Embed", BaseURL: mock.URL + "/v1", Adapter: "embedding", GroupID: "aux", Enabled: true,
	}, config.Endpoint{
		ID: "ep-rerank", Name: "Rerank", BaseURL: mock.URL, Adapter: "rerank", GroupID: "aux", Enabled: true,
	})
	snap.Models = append(snap.Models, config.RealModel{
		ID: "mod-embed", EndpointID: "ep-embed", UpstreamModel: "embeddinggemma2", ContextWindow: 8192, MaxOutputTokens: 0,
	}, config.RealModel{
		ID: "mod-rerank", EndpointID: "ep-rerank", UpstreamModel: "hindsight-ai/hs-rerank-1", ContextWindow: 8192, MaxOutputTokens: 0,
	})
	snap.Aliases = append(snap.Aliases, config.Alias{
		ID: "a-embed", Name: "embed:gemma2", ModelID: "mod-embed", Pinned: true, Enabled: true,
	}, config.Alias{
		ID: "a-rerank", Name: "rerank:hs-rerank-1", ModelID: "mod-rerank", Pinned: true, Enabled: true,
	})

	adm := admission.NewManager(snap.Groups)
	tel := telemetry.NewProvider(snap.Telemetry)
	h := NewHandler(func() *config.Snapshot { return snap }, adm, tel, nil, []byte("test-secret-key-123456"))

	// Embeddings
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/embeddings", bytes.NewReader([]byte(`{"model":"embed:gemma2","input":"hello world"}`)))
	h.HandlePassthrough("/v1/embeddings")(rr, req, AppIdentity{AppID: "a1", AppName: "Test", AllowedModels: []string{"*"}})
	if rr.Code != 200 || seenPath != "/v1/embeddings" || seenModel != "embeddinggemma2" {
		t.Fatalf("embeddings failed: code=%d path=%s model=%s body=%s", rr.Code, seenPath, seenModel, rr.Body.String())
	}

	// Rerank
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/rerank", bytes.NewReader([]byte(`{"model":"rerank:hs-rerank-1","query":"cat","documents":["dog","cat"]}`)))
	h.HandlePassthrough("/v1/rerank")(rr, req, AppIdentity{AppID: "a1", AppName: "Test", AllowedModels: []string{"*"}})
	if rr.Code != 200 || seenPath != "/v1/rerank" || seenModel != "hindsight-ai/hs-rerank-1" {
		t.Fatalf("rerank failed: code=%d path=%s model=%s body=%s", rr.Code, seenPath, seenModel, rr.Body.String())
	}
}

func TestStreamingSSEFragmentation(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		chunks := []string{
			"data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"hmm\"}}]}\n\n",
			"data: {\"choices\":[{\"delta\":{\"content\":\"hel",
			"lo\"}}]}\n\n",
			"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5}}\n\n",
			"data: [DONE]\n\n",
		}
		for _, c := range chunks {
			_, _ = w.Write([]byte(c))
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer mock.Close()

	snap := config.DefaultSnapshot()
	snap.Endpoints[0].BaseURL = mock.URL + "/v1"
	adm := admission.NewManager(snap.Groups)
	tel := telemetry.NewProvider(snap.Telemetry)
	h := NewHandler(func() *config.Snapshot { return snap }, adm, tel, nil, []byte("test-secret-key-123456"))

	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader([]byte(`{"model":"3090:instruct","stream":true,"messages":[{"role":"user","content":"hi"}]}`)))
	h.HandleChatCompletions(rr, req, AppIdentity{AppID: "a1", AppName: "Test", AllowedModels: []string{"*"}})
	out := rr.Body.String()
	if rr.Code != 200 || !strings.Contains(out, "hello") || !strings.Contains(out, "[DONE]") {
		t.Fatalf("SSE failed: code=%d body=%s", rr.Code, out)
	}
}
