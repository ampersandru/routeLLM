package notify

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/routellm/routellm/internal/config"
)

// Dispatcher sends alert notifications to Discord, ntfy, Gotify, Apprise, and Matrix
// with per-key cooldown deduplication.
type Dispatcher struct {
	mu       sync.Mutex
	lastSent map[string]time.Time
	client   *http.Client
}

func NewDispatcher() *Dispatcher {
	return &Dispatcher{
		lastSent: map[string]time.Time{},
		client:   &http.Client{Timeout: 8 * time.Second},
	}
}

// Send dispatches an alert if enabled and not inside the cooldown window (unless force=true).
// eventType is one of: "circuit_open", "vram_block", "endpoint_down", "endpoint_up", "gpu_temp", "test".
func (d *Dispatcher) Send(cfg config.NotificationsConfig, dedupKey, title, body string, force bool) []string {
	return d.SendEvent(cfg, "legacy", dedupKey, title, body, force, 0)
}

func (d *Dispatcher) SendEvent(cfg config.NotificationsConfig, eventType, dedupKey, title, body string, force bool, gpuTempC float64) []string {
	if !force && !cfg.Enabled && len(cfg.Channels) == 0 {
		return nil
	}
	cooldown := cfg.CooldownSec
	if cooldown <= 0 {
		cooldown = 300
	}
	if !force && dedupKey != "" {
		d.mu.Lock()
		if prev, ok := d.lastSent[dedupKey]; ok && time.Since(prev) < time.Duration(cooldown)*time.Second {
			d.mu.Unlock()
			return nil
		}
		d.lastSent[dedupKey] = time.Now()
		d.mu.Unlock()
	}

	var errs []string
	// New per-channel notification list
	for _, ch := range cfg.Channels {
		if !force && !ch.Enabled {
			continue
		}
		if !force && !channelMatchesEvent(ch, eventType, gpuTempC) {
			continue
		}
		if err := d.sendChannel(ch, title, body); err != nil {
			errs = append(errs, ch.Name+": "+err.Error())
		}
	}
	// Backwards-compatible legacy single-channel fields (opt-in events like price_change only go to configured channels).
	if (cfg.Enabled || force) && eventType != "price_change" {
		if cfg.DiscordWebhookURL != "" {
			if err := d.sendDiscord(cfg.DiscordWebhookURL, title, body); err != nil {
				errs = append(errs, "discord: "+err.Error())
			}
		}
		if cfg.NtfyURL != "" {
			if err := d.sendNtfy(cfg.NtfyURL, cfg.NtfyToken, title, body); err != nil {
				errs = append(errs, "ntfy: "+err.Error())
			}
		}
		if cfg.GotifyURL != "" && cfg.GotifyToken != "" {
			if err := d.sendGotify(cfg.GotifyURL, cfg.GotifyToken, title, body); err != nil {
				errs = append(errs, "gotify: "+err.Error())
			}
		}
		if cfg.AppriseURL != "" {
			if err := d.sendApprise(cfg.AppriseURL, cfg.AppriseTargets, title, body); err != nil {
				errs = append(errs, "apprise: "+err.Error())
			}
		}
		if cfg.MatrixHomeserver != "" && cfg.MatrixRoomID != "" && cfg.MatrixAccessToken != "" {
			if err := d.sendMatrix(cfg.MatrixHomeserver, cfg.MatrixRoomID, cfg.MatrixAccessToken, title, body); err != nil {
				errs = append(errs, "matrix: "+err.Error())
			}
		}
	}
	return errs
}

func channelMatchesEvent(ch config.NotificationChannel, eventType string, gpuTempC float64) bool {
	switch eventType {
	case "circuit_open":
		return ch.OnCircuitOpen
	case "vram_block":
		return ch.OnVRAMBlock
	case "endpoint_down":
		return ch.OnEndpointDown
	case "endpoint_up":
		return ch.OnEndpointUp
	case "price_change":
		return ch.OnPriceChange
	case "gpu_temp":
		return ch.OnGPUTempC > 0 && gpuTempC >= ch.OnGPUTempC
	default:
		return true
	}
}

func (d *Dispatcher) sendChannel(ch config.NotificationChannel, title, body string) error {
	switch ch.Provider {
	case "discord":
		return d.sendDiscord(ch.URL, title, body)
	case "ntfy":
		return d.sendNtfy(ch.URL, ch.Token, title, body)
	case "gotify":
		return d.sendGotify(ch.URL, ch.Token, title, body)
	case "apprise":
		return d.sendApprise(ch.URL, ch.Targets, title, body)
	case "matrix":
		return d.sendMatrix(ch.URL, ch.RoomID, ch.Token, title, body)
	default:
		return fmt.Errorf("unknown provider %q", ch.Provider)
	}
}

// SendSingleChannel sends a test message to one channel.
func (d *Dispatcher) SendSingleChannel(ch config.NotificationChannel, title, body string) error {
	return d.sendChannel(ch, title, body)
}

func (d *Dispatcher) postJSON(endpoint string, payload any, authHeader string) error {
	b, _ := json.Marshal(payload)
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

func (d *Dispatcher) sendDiscord(webhookURL, title, body string) error {
	return d.postJSON(webhookURL, map[string]any{
		"embeds": []map[string]any{{
			"title":       title,
			"description": body,
			"color":       15760438, // routeLLM accent orange
		}},
	}, "")
}

func (d *Dispatcher) sendNtfy(topicURL, token, title, body string) error {
	req, err := http.NewRequest(http.MethodPost, topicURL, strings.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Title", title)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

func (d *Dispatcher) sendGotify(baseURL, token, title, body string) error {
	u := strings.TrimRight(baseURL, "/") + "/message?token=" + url.QueryEscape(token)
	return d.postJSON(u, map[string]any{
		"title":    title,
		"message":  body,
		"priority": 7,
	}, "")
}

func (d *Dispatcher) sendApprise(appriseURL, targets, title, body string) error {
	payload := map[string]any{
		"title": title,
		"body":  body,
	}
	if strings.TrimSpace(targets) != "" {
		payload["urls"] = strings.TrimSpace(targets)
	}
	return d.postJSON(appriseURL, payload, "")
}

func (d *Dispatcher) sendMatrix(homeserver, roomID, accessToken, title, body string) error {
	txnID := fmt.Sprintf("%d", time.Now().UnixNano())
	u := fmt.Sprintf("%s/_matrix/client/v3/rooms/%s/send/m.room.message/%s",
		strings.TrimRight(homeserver, "/"),
		url.PathEscape(roomID),
		url.PathEscape(txnID),
	)
	return d.postJSON(u, map[string]any{
		"msgtype": "m.text",
		"body":    title + "\n" + body,
	}, "Bearer "+accessToken)
}
