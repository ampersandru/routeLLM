package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/routellm/routellm/internal/proxy"
)

// handleAnthropicMessages translates Anthropic POST /v1/messages requests to OpenAI
// /v1/chat/completions through the normal routeLLM proxy pipeline, and translates the
// response (JSON or SSE stream) back to Anthropic Messages API format.
func (s *Server) handleAnthropicMessages(w http.ResponseWriter, r *http.Request, ident proxy.AppIdentity) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 32*1024*1024))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"type": "error", "error": map[string]any{"type": "invalid_request_error", "message": "failed to read body"}})
		return
	}
	var req map[string]any
	if err := json.Unmarshal(raw, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"type": "error", "error": map[string]any{"type": "invalid_request_error", "message": "invalid JSON body"}})
		return
	}

	model, _ := req["model"].(string)
	stream, _ := req["stream"].(bool)

	oaiMsgs := make([]map[string]any, 0, 8)
	if sys := req["system"]; sys != nil {
		switch v := sys.(type) {
		case string:
			if v != "" {
				oaiMsgs = append(oaiMsgs, map[string]any{"role": "system", "content": v})
			}
		case []any:
			var parts []string
			for _, blk := range v {
				if m, ok := blk.(map[string]any); ok {
					if t, ok := m["text"].(string); ok {
						parts = append(parts, t)
					}
				}
			}
			if len(parts) > 0 {
				oaiMsgs = append(oaiMsgs, map[string]any{"role": "system", "content": strings.Join(parts, "\n")})
			}
		}
	}

	if msgs, ok := req["messages"].([]any); ok {
		for _, item := range msgs {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			role, _ := m["role"].(string)
			switch c := m["content"].(type) {
			case string:
				oaiMsgs = append(oaiMsgs, map[string]any{"role": role, "content": c})
			case []any:
				var textParts []string
				var toolCalls []map[string]any
				var toolResults []map[string]any
				for _, blk := range c {
					bm, ok := blk.(map[string]any)
					if !ok {
						continue
					}
					switch bm["type"] {
					case "text":
						if t, ok := bm["text"].(string); ok {
							textParts = append(textParts, t)
						}
					case "tool_use":
						id, _ := bm["id"].(string)
						name, _ := bm["name"].(string)
						args, _ := json.Marshal(bm["input"])
						toolCalls = append(toolCalls, map[string]any{
							"id":   id,
							"type": "function",
							"function": map[string]any{
								"name":      name,
								"arguments": string(args),
							},
						})
					case "tool_result":
						tid, _ := bm["tool_use_id"].(string)
						resTxt := ""
						switch rv := bm["content"].(type) {
						case string:
							resTxt = rv
						default:
							b, _ := json.Marshal(rv)
							resTxt = string(b)
						}
						toolResults = append(toolResults, map[string]any{
							"role":         "tool",
							"tool_call_id": tid,
							"content":      resTxt,
						})
					}
				}
				if len(toolCalls) > 0 {
					msgObj := map[string]any{"role": role, "tool_calls": toolCalls}
					if len(textParts) > 0 {
						msgObj["content"] = strings.Join(textParts, "\n")
					}
					oaiMsgs = append(oaiMsgs, msgObj)
				} else if len(textParts) > 0 {
					oaiMsgs = append(oaiMsgs, map[string]any{"role": role, "content": strings.Join(textParts, "\n")})
				}
				oaiMsgs = append(oaiMsgs, toolResults...)
			}
		}
	}

	oaiReq := map[string]any{
		"model":    model,
		"messages": oaiMsgs,
		"stream":   false, // translate non-streaming cleanly and synthesize Anthropic SSE when stream=true
	}
	for _, k := range []string{"max_tokens", "temperature", "top_p"} {
		if v, ok := req[k]; ok {
			oaiReq[k] = v
		}
	}
	if stops, ok := req["stop_sequences"]; ok {
		oaiReq["stop"] = stops
	}
	if tools, ok := req["tools"].([]any); ok && len(tools) > 0 {
		oaiTools := make([]map[string]any, 0, len(tools))
		for _, t := range tools {
			tm, ok := t.(map[string]any)
			if !ok {
				continue
			}
			oaiTools = append(oaiTools, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        tm["name"],
					"description": tm["description"],
					"parameters":  tm["input_schema"],
				},
			})
		}
		oaiReq["tools"] = oaiTools
	}

	oaiBytes, _ := json.Marshal(oaiReq)
	subReq := r.Clone(r.Context())
	subReq.Body = io.NopCloser(bytes.NewReader(oaiBytes))
	subReq.ContentLength = int64(len(oaiBytes))
	subReq.Header = r.Header.Clone()
	subReq.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	s.px.HandleChatCompletions(rec, subReq, ident)

	// Forward routing headers
	for k, vals := range rec.Header() {
		if strings.HasPrefix(strings.ToLower(k), "x-routellm-") {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
	}
	if rec.Code >= 400 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
		return
	}

	var oaiResp struct {
		ID      string `json:"id"`
		Model   string `json:"model"`
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
				ToolCalls        []struct {
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &oaiResp); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"type": "error", "error": map[string]any{"type": "api_error", "message": "failed to decode upstream response"}})
		return
	}

	content := make([]map[string]any, 0, 2)
	stopReason := "end_turn"
	if len(oaiResp.Choices) > 0 {
		ch := oaiResp.Choices[0]
		if ch.FinishReason == "length" {
			stopReason = "max_tokens"
		} else if ch.FinishReason == "tool_calls" {
			stopReason = "tool_use"
		}
		if ch.Message.ReasoningContent != "" {
			content = append(content, map[string]any{"type": "thinking", "thinking": ch.Message.ReasoningContent})
		}
		if ch.Message.Content != "" || len(ch.Message.ToolCalls) == 0 {
			content = append(content, map[string]any{"type": "text", "text": ch.Message.Content})
		}
		for _, tc := range ch.Message.ToolCalls {
			var inp any
			_ = json.Unmarshal([]byte(tc.Function.Arguments), &inp)
			if inp == nil {
				inp = map[string]any{}
			}
			content = append(content, map[string]any{
				"type":  "tool_use",
				"id":    tc.ID,
				"name":  tc.Function.Name,
				"input": inp,
			})
		}
	}

	msgID := oaiResp.ID
	if msgID == "" {
		msgID = "msg_routellm"
	}

	if !stream {
		writeJSON(w, http.StatusOK, map[string]any{
			"id":            msgID,
			"type":          "message",
			"role":          "assistant",
			"model":         model,
			"content":       content,
			"stop_reason":   stopReason,
			"stop_sequence": nil,
			"usage": map[string]any{
				"input_tokens":  oaiResp.Usage.PromptTokens,
				"output_tokens": oaiResp.Usage.CompletionTokens,
			},
		})
		return
	}

	// Emit Anthropic SSE events cleanly
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	fl, _ := w.(http.Flusher)
	emit := func(event string, data any) {
		b, _ := json.Marshal(data)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		if fl != nil {
			fl.Flush()
		}
	}
	emit("message_start", map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id": msgID, "type": "message", "role": "assistant", "model": model,
			"content": []any{}, "stop_reason": nil, "stop_sequence": nil,
			"usage": map[string]any{"input_tokens": oaiResp.Usage.PromptTokens, "output_tokens": 0},
		},
	})
	for idx, blk := range content {
		if blk["type"] == "text" {
			emit("content_block_start", map[string]any{"type": "content_block_start", "index": idx, "content_block": map[string]any{"type": "text", "text": ""}})
			emit("content_block_delta", map[string]any{"type": "content_block_delta", "index": idx, "delta": map[string]any{"type": "text_delta", "text": blk["text"]}})
			emit("content_block_stop", map[string]any{"type": "content_block_stop", "index": idx})
		} else if blk["type"] == "tool_use" {
			emit("content_block_start", map[string]any{"type": "content_block_start", "index": idx, "content_block": map[string]any{"type": "tool_use", "id": blk["id"], "name": blk["name"], "input": map[string]any{}}})
			ab, _ := json.Marshal(blk["input"])
			emit("content_block_delta", map[string]any{"type": "content_block_delta", "index": idx, "delta": map[string]any{"type": "input_json_delta", "partial_json": string(ab)}})
			emit("content_block_stop", map[string]any{"type": "content_block_stop", "index": idx})
		}
	}
	emit("message_delta", map[string]any{
		"type":  "message_delta",
		"delta": map[string]any{"stop_reason": stopReason, "stop_sequence": nil},
		"usage": map[string]any{"output_tokens": oaiResp.Usage.CompletionTokens},
	})
	emit("message_stop", map[string]any{"type": "message_stop"})
}
