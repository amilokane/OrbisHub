package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

var cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")

// IsBlockedOutboundAddr reports whether addr targets a local, private, link-local,
// CGNAT, multicast, or unspecified destination unsuitable for outbound webhooks.
func IsBlockedOutboundAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	return !addr.IsValid() ||
		addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() ||
		addr.IsInterfaceLocalMulticast() ||
		cgnatPrefix.Contains(addr)
}

// ValidatePublicAPIBase enforces HTTPS and rejects localhost or non-public IP literals
// for custom Telegram API base URLs in production.
func ValidatePublicAPIBase(raw string) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return errors.New("Telegram API base URL must use https:// with a public host")
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return errors.New("Telegram API base URL must not target a local host")
	}
	if addr, err := netip.ParseAddr(host); err == nil && IsBlockedOutboundAddr(addr) {
		return errors.New("Telegram API base URL must target a public address")
	}
	return nil
}

// SafeHTTPClient returns an HTTP client whose dialer blocks connections to non-public IPs
// (mitigating SSRF and DNS rebinding) and disables redirects.
func SafeHTTPClient() *http.Client {
	dialer := &net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(network, address string, c syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			addr, err := netip.ParseAddr(host)
			if err != nil || IsBlockedOutboundAddr(addr) {
				return errors.New("blocked non-public destination address")
			}
			return nil
		},
	}
	return &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			// Do not honor environment proxies so dialer.Control always enforces SSRF IP checks directly.
			Proxy:                 nil,
			DialContext:           dialer.DialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          10,
			IdleConnTimeout:       60 * time.Second,
			TLSHandshakeTimeout:   5 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

var defaultSafeClient = SafeHTTPClient()

// InlineButton represents a Telegram inline keyboard URL button attached below a message.
type InlineButton struct {
	Text string `json:"text"`
	URL  string `json:"url"`
}

// SendTelegram sends a plain-text Telegram message. It never returns a
// transport or parsing error containing the request URL.
func SendTelegram(ctx context.Context, client *http.Client, c model.TelegramConfig, text string) error {
	return sendTelegram(ctx, client, c, text, "", nil)
}

// SendTelegramHTML sends an HTML-formatted Telegram message (parse_mode=HTML).
// Callers must escape dynamic content via html.EscapeString or use template builders.
func SendTelegramHTML(ctx context.Context, client *http.Client, c model.TelegramConfig, htmlText string) error {
	return sendTelegram(ctx, client, c, htmlText, "HTML", nil)
}

// SendTelegramCard sends an HTML-formatted Telegram message with optional native inline URL buttons.
func SendTelegramCard(ctx context.Context, client *http.Client, c model.TelegramConfig, htmlText string, buttons []InlineButton) error {
	return sendTelegram(ctx, client, c, htmlText, "HTML", buttons)
}

func sendTelegram(ctx context.Context, client *http.Client, c model.TelegramConfig, text, parseMode string, buttons []InlineButton) error {
	base := strings.TrimRight(c.APIBase, "/")
	if base == "" {
		base = "https://api.telegram.org"
	}
	payload := map[string]any{
		"chat_id":                  c.ChatID,
		"text":                     text,
		"disable_web_page_preview": true,
	}
	if parseMode != "" {
		payload["parse_mode"] = parseMode
	}
	if len(buttons) > 0 {
		row := make([]map[string]string, 0, len(buttons))
		for _, btn := range buttons {
			if strings.TrimSpace(btn.Text) != "" && isValidTelegramButtonURL(btn.URL) {
				row = append(row, map[string]string{"text": btn.Text, "url": btn.URL})
			}
		}
		if len(row) > 0 {
			payload["reply_markup"] = map[string]any{
				"inline_keyboard": [][]map[string]string{row},
			}
		}
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return errors.New("invalid Telegram message")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/bot"+url.PathEscape(c.BotToken)+"/sendMessage", bytes.NewReader(data))
	if err != nil {
		return errors.New("invalid Telegram request")
	}
	req.Header.Set("Content-Type", "application/json")
	if client == nil {
		client = defaultSafeClient
	}
	// The token is part of the URL. Do not follow redirects or forward a Referer.
	sender := *client
	sender.Timeout = 0
	sender.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := sender.Do(req)
	if err != nil {
		return errors.New("Telegram request failed")
	}
	defer resp.Body.Close()
	var result struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&result); err != nil {
		return fmt.Errorf("invalid Telegram response (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !result.OK {
		description := result.Description
		if c.BotToken != "" {
			for _, secret := range []string{c.BotToken, url.PathEscape(c.BotToken), url.QueryEscape(c.BotToken)} {
				description = strings.ReplaceAll(description, secret, "[redacted]")
			}
		}
		return fmt.Errorf("Telegram rejected message (HTTP %d): %s", resp.StatusCode, description)
	}
	return nil
}

// SendTelegramDocument uploads a file (e.g., encrypted JSON backup) to the configured Telegram chat.
func SendTelegramDocument(ctx context.Context, client *http.Client, c model.TelegramConfig, filename string, data []byte, caption string) error {
	base := strings.TrimRight(c.APIBase, "/")
	if base == "" {
		base = "https://api.telegram.org"
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("chat_id", c.ChatID)
	if caption != "" {
		_ = mw.WriteField("caption", caption)
	}
	part, err := mw.CreateFormFile("document", filename)
	if err != nil {
		return errors.New("failed to build Telegram document payload")
	}
	if _, err := part.Write(data); err != nil {
		return errors.New("failed to write Telegram document payload")
	}
	if err := mw.Close(); err != nil {
		return errors.New("failed to finalize Telegram document payload")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/bot"+url.PathEscape(c.BotToken)+"/sendDocument", &body)
	if err != nil {
		return errors.New("invalid Telegram document request")
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if client == nil {
		client = defaultSafeClient
	}
	sender := *client
	sender.Timeout = 0
	sender.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := sender.Do(req)
	if err != nil {
		return errors.New("Telegram document upload failed")
	}
	defer resp.Body.Close()
	var result struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&result); err != nil {
		return fmt.Errorf("invalid Telegram response (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !result.OK {
		description := result.Description
		if c.BotToken != "" {
			for _, secret := range []string{c.BotToken, url.PathEscape(c.BotToken), url.QueryEscape(c.BotToken)} {
				description = strings.ReplaceAll(description, secret, "[redacted]")
			}
		}
		return fmt.Errorf("Telegram rejected document (HTTP %d): %s", resp.StatusCode, description)
	}
	return nil
}
