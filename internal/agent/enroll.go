package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/orbishub/orbishub/internal/crypto"
	"github.com/orbishub/orbishub/internal/version"
)

type persistedAgentIdentity struct {
	HubURL         string `json:"hub_url"`
	NodeToken      string `json:"node_token"`
	EnrollCodeHash string `json:"enroll_code_hash,omitempty"`
	UpdatedAt      int64  `json:"updated_at"`
}

func identityFilePath(dataDir string) string {
	return filepath.Join(dataDir, "agent-identity.json")
}

func loadPersistedIdentity(dataDir string) (persistedAgentIdentity, bool) {
	if dataDir == "" {
		return persistedAgentIdentity{}, false
	}
	b, err := os.ReadFile(identityFilePath(dataDir))
	if err != nil {
		return persistedAgentIdentity{}, false
	}
	var id persistedAgentIdentity
	if json.Unmarshal(b, &id) != nil || strings.TrimSpace(id.NodeToken) == "" {
		return persistedAgentIdentity{}, false
	}
	return id, true
}

func savePersistedIdentity(dataDir string, id persistedAgentIdentity) error {
	if dataDir == "" {
		return nil
	}
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(id, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dataDir, "agent-identity-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	_ = tmp.Chmod(0600)
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, identityFilePath(dataDir))
}

func hashCode(code string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(code)))
	return hex.EncodeToString(sum[:])
}

// ResolveEnrollment exchanges a one-time enrollment code for a persistent runtime
// credential. The candidate credential is saved atomically to disk BEFORE the HTTPS
// enrollment call so that even if the response is lost after Hub commits, the Agent
// can immediately reconnect and complete promotion on WebSocket Hello.
func (c *Client) ResolveEnrollment(ctx context.Context, httpClient *http.Client) (string, error) {
	code := strings.TrimSpace(c.Config.EnrollCode)
	if code == "" {
		if tok := strings.TrimSpace(c.Config.NodeToken); tok != "" {
			return tok, nil
		}
		if id, ok := loadPersistedIdentity(c.Config.DataDir); ok {
			return id.NodeToken, nil
		}
		return "", errors.New("missing node token and enrollment code")
	}

	codeHash := hashCode(code)
	candidate := ""
	if existing, ok := loadPersistedIdentity(c.Config.DataDir); ok {
		if existing.HubURL == c.Config.HubURL && existing.EnrollCodeHash == codeHash && existing.NodeToken != "" {
			// Already generated & persisted a candidate for this enrollment code
			// (e.g., previous response was lost after Hub consumed the code).
			candidate = existing.NodeToken
		}
	}
	if candidate == "" {
		candidate = crypto.RandomHex(32)
		if err := savePersistedIdentity(c.Config.DataDir, persistedAgentIdentity{
			HubURL:         c.Config.HubURL,
			NodeToken:      candidate,
			EnrollCodeHash: codeHash,
			UpdatedAt:      time.Now().Unix(),
		}); err != nil {
			return "", fmt.Errorf("persist candidate identity: %w", err)
		}
	}

	u, err := url.Parse(c.Config.HubURL)
	if err != nil {
		return "", err
	}
	switch u.Scheme {
	case "wss":
		u.Scheme = "https"
	case "ws":
		u.Scheme = "http"
	}
	u.Path = u.JoinPath("api/agent/enroll").Path
	u.RawQuery = ""
	u.Fragment = ""

	host, _ := os.Hostname()
	payload, _ := json.Marshal(map[string]string{
		"code":            code,
		"candidate_token": candidate,
		"agent_version":   version.Version,
		"os":              runtime.GOOS,
		"arch":            runtime.GOARCH,
		"hostname":        host,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	res, err := httpClient.Do(req)
	if err != nil {
		// Response may have been lost after Hub committed; caller can try connecting with candidate.
		return candidate, err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if res.StatusCode >= 500 || res.StatusCode == http.StatusTooManyRequests {
		return candidate, fmt.Errorf("enrollment temporarily unavailable: %d", res.StatusCode)
	}
	if res.StatusCode == http.StatusConflict {
		// Code already consumed (potentially by an earlier attempt whose response was lost).
		// Return persisted candidate so WS handshake can verify & promote it.
		return candidate, nil
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return "", fmt.Errorf("agent enrollment failed (HTTP %d): %s", res.StatusCode, strings.TrimSpace(string(body)))
	}
	var out struct {
		NodeToken string `json:"node_token"`
	}
	if json.Unmarshal(body, &out) == nil && strings.TrimSpace(out.NodeToken) != "" {
		candidate = strings.TrimSpace(out.NodeToken)
		_ = savePersistedIdentity(c.Config.DataDir, persistedAgentIdentity{
			HubURL:         c.Config.HubURL,
			NodeToken:      candidate,
			EnrollCodeHash: codeHash,
			UpdatedAt:      time.Now().Unix(),
		})
	}
	return candidate, nil
}
