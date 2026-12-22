package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/routellm/routellm/internal/proxy"
	"github.com/routellm/routellm/internal/store"
)

type memResponseWriter struct {
	header http.Header
	body   bytes.Buffer
	code   int
}

func newMemResponseWriter() *memResponseWriter {
	return &memResponseWriter{header: make(http.Header), code: http.StatusOK}
}

func (m *memResponseWriter) Header() http.Header         { return m.header }
func (m *memResponseWriter) Write(p []byte) (int, error) { return m.body.Write(p) }
func (m *memResponseWriter) WriteHeader(code int)        { m.code = code }
func (m *memResponseWriter) Flush()                      {}

var mutatingMCPTools = map[string]bool{
	"update_config":        true,
	"set_alias_params":     true,
	"upsert_app":           true,
	"upsert_helper":        true,
	"delete_helper":        true,
	"upsert_rule":          true,
	"delete_rule":          true,
	"upsert_alias":         true,
	"upsert_virtual_model": true,
	"upsert_endpoint":      true,
	"upsert_model":         true,
	"upsert_group":         true,
}

func openAIToolsFromMCP() []map[string]any {
	defs := allMCPToolDefs()
	tools := make([]map[string]any, 0, len(defs))
	for _, d := range defs {
		tools = append(tools, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        d["name"],
				"description": d["description"],
				"parameters":  d["inputSchema"],
			},
		})
	}
	return tools
}

// handleAIChat runs an admin assistant turn against the selected routeLLM model/virtual/alias
// using the internal "routeLLM" app identity (no separate app or API key required).
// Streams SSE step events so the popup shows live progress and supports immediate cancellation.
// Creates an "ai" online backup BEFORE the first mutating tool call.
func (s *Server) handleAIChat(w http.ResponseWriter, r *http.Request, sess store.Session) {
	var body struct {
		Model    string           `json:"model"`
		Messages []map[string]any `json:"messages"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	model := strings.TrimSpace(body.Model)
	if model == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "please select a model or alias"})
		return
	}
	if len(body.Messages) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "messages cannot be empty"})
		return
	}

	flusher, canFlush := w.(http.Flusher)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	sendEvent := func(evt string, payload map[string]any) {
		b, _ := json.Marshal(payload)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", evt, b)
		if canFlush {
			flusher.Flush()
		}
	}

	sysPrompt := `You are the built-in routeLLM AI assistant. Be concise and accurate.
IMPORTANT RULES:
- For inspecting config, ALWAYS call get_config_summary (tiny, fast) instead of get_config. Only call get_config if you truly need raw power/TOU/notification JSON.
- For adding/editing/deleting rules, aliases, virtual models, endpoints, models, groups, apps, or helpers, ALWAYS use the targeted tools (upsert_rule, delete_rule, upsert_alias, upsert_virtual_model, upsert_endpoint, upsert_model, upsert_group, set_alias_params, upsert_app, upsert_helper, delete_helper). NEVER call update_config to rewrite the whole snapshot for a simple edit.
- Routing rule time windows use exact fields: time_from (24h HH:MM, e.g. "16:30"), time_to (24h HH:MM, e.g. "21:00"), days ("all"|"weekdays"|"weekends"|"mon,wed,fri"). To route to a group use action="route_group" and target_group="<group_id>".
- get_stats returns exact estimated_api_savings_usd, electricity_cost, electricity_kwh, net_savings_usd, and savings_by_model.
- When asked about savings or costs, report the exact dollar numbers from get_stats directly.`

	convo := make([]map[string]any, 0, len(body.Messages)+10)
	convo = append(convo, map[string]any{"role": "system", "content": sysPrompt})
	convo = append(convo, body.Messages...)

	tools := openAIToolsFromMCP()
	ident := proxy.AppIdentity{
		AppID:         "routellm-internal",
		AppName:       "routeLLM",
		AllowedModels: []string{"*"},
	}

	var executedTools []string
	var backupCreated string
	var finalReply string

	const maxRounds = 8
	for round := 0; round < maxRounds; round++ {
		if r.Context().Err() != nil {
			sendEvent("error", map[string]any{"error": "cancelled"})
			return
		}
		sendEvent("step", map[string]any{
			"kind":  "thinking",
			"label": fmt.Sprintf("Thinking (step %d)…", round+1),
		})

		reqPayload := map[string]any{
			"model":       model,
			"messages":    convo,
			"tools":       tools,
			"tool_choice": "auto",
			"stream":      false,
		}
		rawReq, _ := json.Marshal(reqPayload)
		subReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, "/v1/chat/completions", bytes.NewReader(rawReq))
		if err != nil {
			sendEvent("error", map[string]any{"error": err.Error()})
			return
		}
		subReq.Header.Set("Content-Type", "application/json")
		subReq.RemoteAddr = "127.0.0.1:0"

		rec := newMemResponseWriter()
		s.px.HandleChatCompletions(rec, subReq, ident)

		if r.Context().Err() != nil {
			sendEvent("error", map[string]any{"error": "cancelled"})
			return
		}

		if rec.code >= 400 {
			msg := strings.TrimSpace(rec.body.String())
			var errResp map[string]any
			if json.Unmarshal(rec.body.Bytes(), &errResp) == nil {
				if eObj, ok := errResp["error"].(map[string]any); ok {
					if m, ok := eObj["message"].(string); ok {
						msg = m
					}
				}
			}
			sendEvent("error", map[string]any{"error": msg})
			return
		}

		var resp struct {
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Message      struct {
					Role      string `json:"role"`
					Content   any    `json:"content"`
					ToolCalls []struct {
						ID       string `json:"id"`
						Type     string `json:"type"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"message"`
			} `json:"choices"`
		}
		if err := json.Unmarshal(rec.body.Bytes(), &resp); err != nil || len(resp.Choices) == 0 {
			sendEvent("error", map[string]any{"error": "invalid response from selected model"})
			return
		}

		msg := resp.Choices[0].Message
		if len(msg.ToolCalls) == 0 {
			switch v := msg.Content.(type) {
			case string:
				finalReply = v
			default:
				b, _ := json.Marshal(v)
				finalReply = string(b)
			}
			if resp.Choices[0].FinishReason == "length" && finalReply != "" {
				finalReply += "\n\n(Note: model hit its max output token limit on this step.)"
			}
			break
		}

		convo = append(convo, map[string]any{
			"role":       "assistant",
			"content":    msg.Content,
			"tool_calls": msg.ToolCalls,
		})

		for _, tc := range msg.ToolCalls {
			if r.Context().Err() != nil {
				sendEvent("error", map[string]any{"error": "cancelled"})
				return
			}
			toolName := tc.Function.Name
			executedTools = append(executedTools, toolName)

			// Create backup strictly BEFORE the first mutating tool call executes.
			if mutatingMCPTools[toolName] && backupCreated == "" {
				sendEvent("step", map[string]any{
					"kind":  "backup_start",
					"label": "Creating backup before editing…",
				})
				if name, bErr := s.createBackup(r.Context(), "ai", sess.Username+" (AI)"); bErr == nil {
					backupCreated = name
					sendEvent("step", map[string]any{
						"kind":  "backup_done",
						"label": "Backup created before edits: " + name,
						"name":  name,
					})
				} else {
					sendEvent("step", map[string]any{
						"kind":  "tool_done",
						"label": "Backup warning: " + bErr.Error(),
						"ok":    false,
					})
				}
			}

			sendEvent("step", map[string]any{
				"kind":  "tool_start",
				"name":  toolName,
				"label": "Running " + toolName + "…",
			})

			var args map[string]any
			if tc.Function.Arguments != "" {
				_ = json.Unmarshal([]byte(tc.Function.Arguments), &args)
			}
			out, tErr := s.callMCPTool(r, toolName, args)
			var content string
			if tErr != nil {
				content = fmt.Sprintf(`{"error": %q}`, tErr.Error())
				sendEvent("step", map[string]any{
					"kind":  "tool_done",
					"name":  toolName,
					"label": toolName + " failed: " + tErr.Error(),
					"ok":    false,
				})
			} else {
				b, _ := json.Marshal(out)
				content = string(b)
				sendEvent("step", map[string]any{
					"kind":  "tool_done",
					"name":  toolName,
					"label": toolName + " completed",
					"ok":    true,
				})
			}
			convo = append(convo, map[string]any{
				"role":         "tool",
				"tool_call_id": tc.ID,
				"content":      content,
			})
		}
	}

	if finalReply == "" && len(executedTools) > 0 {
		finalReply = "Completed actions: " + strings.Join(executedTools, ", ")
	}

	sendEvent("done", map[string]any{
		"reply":          finalReply,
		"model":          model,
		"tool_calls":     executedTools,
		"backup_created": backupCreated,
	})
}
