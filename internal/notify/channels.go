package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

// ValidatePublicURL enforces HTTP(S) to a public host (not localhost/private/link-local)
// to mitigate SSRF for user-configured outbound integrations (Webhook, Bark, WebDAV).
func ValidatePublicURL(raw string, label string) error {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
		return fmt.Errorf("%s URL must use http(s):// with a public host", label)
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return fmt.Errorf("%s URL must not target a local host", label)
	}
	if addr, err := netip.ParseAddr(host); err == nil && IsBlockedOutboundAddr(addr) {
		return fmt.Errorf("%s URL must target a public address", label)
	}
	return nil
}

// SendWebhook dispatches a JSON alert payload to a custom HTTP webhook endpoint,
// signing the body with HMAC-SHA256 in X-OrbisHub-Signature when Secret is configured.
func SendWebhook(ctx context.Context, client *http.Client, cfg model.WebhookConfig, eventType, title, summary string, ts time.Time) error {
	payload := map[string]any{
		"source":     "orbishub",
		"event_type": eventType,
		"title":      title,
		"message":    summary,
		"timestamp":  ts.UTC().Format(time.RFC3339),
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return errors.New("invalid webhook payload")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSpace(cfg.URL), bytes.NewReader(data))
	if err != nil {
		return errors.New("invalid webhook request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "OrbisHub-Webhook/1.0")
	if cfg.Secret != "" {
		mac := hmac.New(sha256.New, []byte(cfg.Secret))
		mac.Write(data)
		req.Header.Set("X-OrbisHub-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	if client == nil {
		client = defaultSafeClient
	}
	sender := *client
	sender.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := sender.Do(req)
	if err != nil {
		return errors.New("webhook request failed")
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 8<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
	}
	return nil
}

// SendBark pushes a notification to an Apple Bark server (POST /push).
func SendBark(ctx context.Context, client *http.Client, cfg model.BarkConfig, title, body, linkURL string) error {
	base := strings.TrimRight(strings.TrimSpace(cfg.URL), "/")
	if base == "" {
		base = "https://api.day.app"
	}
	group := strings.TrimSpace(cfg.Group)
	if group == "" {
		group = "OrbisHub"
	}
	payload := map[string]any{
		"device_key": cfg.DeviceKey,
		"title":      title,
		"body":       body,
		"group":      group,
	}
	if strings.HasPrefix(linkURL, "http://") || strings.HasPrefix(linkURL, "https://") {
		payload["url"] = linkURL
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return errors.New("invalid Bark payload")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/push", bytes.NewReader(data))
	if err != nil {
		return errors.New("invalid Bark request")
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	if client == nil {
		client = defaultSafeClient
	}
	sender := *client
	sender.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := sender.Do(req)
	if err != nil {
		return errors.New("Bark push request failed")
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 16<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Bark server returned HTTP %d", resp.StatusCode)
	}
	return nil
}

// UploadWebDAV uploads a backup artifact via standard HTTP PUT with optional Basic auth.
func UploadWebDAV(ctx context.Context, client *http.Client, baseURL, username, password, filename string, data []byte) error {
	target := strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/" + url.PathEscape(filename)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, target, bytes.NewReader(data))
	if err != nil {
		return errors.New("invalid WebDAV request")
	}
	req.Header.Set("Content-Type", "application/json")
	if username != "" || password != "" {
		req.SetBasicAuth(username, password)
	}
	if client == nil {
		client = defaultSafeClient
	}
	sender := *client
	sender.Timeout = 0
	sender.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := sender.Do(req)
	if err != nil {
		return errors.New("WebDAV upload failed")
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 8<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("WebDAV server returned HTTP %d", resp.StatusCode)
	}
	return nil
}
