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
	NodeID         int64  `json:"node_id,omitempty"`
	EnrollmentID   int64  `json:"enrollment_id,omitempty"`
	UpdatedAt      int64  `json:"updated_at"`
}

func normalizeHubURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil {
		return strings.TrimRight(s, "/")
	}
	switch strings.ToLower(u.Scheme) {
	case "wss":
		u.Scheme = "https"
	case "ws":
		u.Scheme = "http"
	default:
		u.Scheme = strings.ToLower(u.Scheme)
	}
	u.Host = strings.ToLower(u.Host)
	u.RawQuery = ""
	u.Fragment = ""
	u.Path = strings.TrimRight(u.Path, "/")
	return u.String()
}

func sameHubURL(a, b string) bool {
	na, nb := normalizeHubURL(a), normalizeHubURL(b)
	return na != "" && na == nb
}

func identityFilePath(dataDir string) string {
	return filepath.Join(dataDir, "agent-identity.json")
}

func candidateIdentityFilePath(dataDir string) string {
	return filepath.Join(dataDir, "agent-identity.candidate.json")
}

func loadIdentityFile(path string) (persistedAgentIdentity, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return persistedAgentIdentity{}, false
	}
	var id persistedAgentIdentity
	if json.Unmarshal(b, &id) != nil || strings.TrimSpace(id.NodeToken) == "" {
		return persistedAgentIdentity{}, false
	}
	return id, true
}

func writeIdentityFileAtomic(dataDir, destPath string, id persistedAgentIdentity) error {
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
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, destPath)
}

func loadPersistedIdentity(dataDir string) (persistedAgentIdentity, bool) {
	if dataDir == "" {
		return persistedAgentIdentity{}, false
	}
	return loadIdentityFile(identityFilePath(dataDir))
}

func loadConfirmedIdentity(dataDir, hubURL string) (persistedAgentIdentity, bool) {
	id, ok := loadPersistedIdentity(dataDir)
	if !ok {
		return persistedAgentIdentity{}, false
	}
	if hubURL != "" && id.HubURL != "" && !sameHubURL(id.HubURL, hubURL) {
		return persistedAgentIdentity{}, false
	}
	return id, true
}

func loadCandidateIdentity(dataDir, hubURL string) (persistedAgentIdentity, bool) {
	if dataDir == "" {
		return persistedAgentIdentity{}, false
	}
	id, ok := loadIdentityFile(candidateIdentityFilePath(dataDir))
	if !ok {
		return persistedAgentIdentity{}, false
	}
	if hubURL != "" && id.HubURL != "" && !sameHubURL(id.HubURL, hubURL) {
		return persistedAgentIdentity{}, false
	}
	return id, true
}

func savePersistedIdentity(dataDir string, id persistedAgentIdentity) error {
	return writeIdentityFileAtomic(dataDir, identityFilePath(dataDir), id)
}

func saveCandidateIdentity(dataDir string, id persistedAgentIdentity) error {
	return writeIdentityFileAtomic(dataDir, candidateIdentityFilePath(dataDir), id)
}

func clearCandidateIdentity(dataDir string) {
	if dataDir == "" {
		return
	}
	_ = os.Remove(candidateIdentityFilePath(dataDir))
}

// promoteCandidateIdentity atomically promotes a confirmed token into
// agent-identity.json and removes the temporary candidate file.
func promoteCandidateIdentity(dataDir, hubURL, nodeToken, codeHash string, nodeID, enrollmentID int64) error {
	if dataDir == "" || strings.TrimSpace(nodeToken) == "" {
		return nil
	}
	if existing, ok := loadCandidateIdentity(dataDir, hubURL); ok && existing.NodeToken == nodeToken {
		if codeHash == "" {
			codeHash = existing.EnrollCodeHash
		}
		if nodeID == 0 {
			nodeID = existing.NodeID
		}
		if enrollmentID == 0 {
			enrollmentID = existing.EnrollmentID
		}
	}
	id := persistedAgentIdentity{
		HubURL:         normalizeHubURL(hubURL),
		NodeToken:      strings.TrimSpace(nodeToken),
		EnrollCodeHash: codeHash,
		NodeID:         nodeID,
		EnrollmentID:   enrollmentID,
		UpdatedAt:      time.Now().Unix(),
	}
	if err := savePersistedIdentity(dataDir, id); err != nil {
		return err
	}
	clearCandidateIdentity(dataDir)
	return nil
}

func hashCode(code string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(code)))
	return hex.EncodeToString(sum[:])
}

// ResolveEnrollment exchanges a one-time enrollment code for a candidate runtime
// credential. The candidate credential is saved atomically to a SEPARATE
// agent-identity.candidate.json file BEFORE calling the Hub, keeping any
// previously confirmed agent-identity.json completely untouched until the Hub
// confirms identity promotion on WebSocket Hello.
func (c *Client) ResolveEnrollment(ctx context.Context, httpClient *http.Client) (string, error) {
	tok, _, err := c.resolveEnrollmentDetail(ctx, httpClient)
	return tok, err
}

func (c *Client) resolveEnrollmentDetail(ctx context.Context, httpClient *http.Client) (token string, usingCandidate bool, err error) {
	code := strings.TrimSpace(c.Config.EnrollCode)
	normHub := normalizeHubURL(c.Config.HubURL)
	if code == "" {
		if tok := strings.TrimSpace(c.Config.NodeToken); tok != "" {
			return tok, false, nil
		}
		if id, ok := loadConfirmedIdentity(c.Config.DataDir, normHub); ok {
			return id.NodeToken, false, nil
		}
		if cand, ok := loadCandidateIdentity(c.Config.DataDir, normHub); ok {
			// Interrupted initial enrollment before confirmation: retry with candidate.
			return cand.NodeToken, true, nil
		}
		return "", false, errors.New("missing node token and enrollment code for this Hub")
	}

	codeHash := hashCode(code)

	// If this exact enrollment code was ALREADY confirmed and promoted for this Hub
	// (for example, a restarted container/service whose env file still holds the old
	// ORBISHUB_ENROLL_CODE), immediately reuse the confirmed identity without re-enrolling.
	if confirmed, ok := loadConfirmedIdentity(c.Config.DataDir, normHub); ok && confirmed.EnrollCodeHash == codeHash {
		clearCandidateIdentity(c.Config.DataDir)
		return confirmed.NodeToken, false, nil
	}

	candidate := ""
	reusedCandidate := false
	if existing, ok := loadCandidateIdentity(c.Config.DataDir, normHub); ok && existing.EnrollCodeHash == codeHash {
		// Reuse previously persisted candidate for this enrollment code
		// (e.g., previous response was lost after Hub consumed the code).
		candidate = existing.NodeToken
		reusedCandidate = true
	}
	if candidate == "" {
		candidate = crypto.RandomHex(32)
		if err := saveCandidateIdentity(c.Config.DataDir, persistedAgentIdentity{
			HubURL:         normHub,
			NodeToken:      candidate,
			EnrollCodeHash: codeHash,
			UpdatedAt:      time.Now().Unix(),
		}); err != nil {
			return "", false, fmt.Errorf("persist candidate identity: %w", err)
		}
	}

	u, err := url.Parse(c.Config.HubURL)
	if err != nil {
		return "", false, err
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
		return "", false, err
	}
	req.Header.Set("Content-Type", "application/json")
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	res, err := httpClient.Do(req)
	if err != nil {
		// Response may have been lost after Hub committed; keep candidate file so caller
		// can try connecting with candidate while leaving confirmed identity untouched.
		return candidate, true, err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if res.StatusCode >= 500 || res.StatusCode == http.StatusTooManyRequests {
		return candidate, true, fmt.Errorf("enrollment temporarily unavailable: %d", res.StatusCode)
	}
	if res.StatusCode == http.StatusConflict {
		var errBody struct {
			Error string `json:"error"`
			Code  string `json:"code"`
		}
		_ = json.Unmarshal(body, &errBody)
		isConsumed := errBody.Code == "enrollment_consumed" || (errBody.Code == "" && strings.Contains(strings.ToLower(errBody.Error), "already used"))
		if isConsumed && reusedCandidate {
			// Code already consumed by our earlier attempt whose response was lost.
			// Try WS with the previously persisted candidate without modifying confirmed identity.
			return candidate, true, nil
		}
		clearCandidateIdentity(c.Config.DataDir)
		msg := strings.TrimSpace(errBody.Error)
		if msg == "" {
			msg = strings.TrimSpace(string(body))
		}
		return "", false, fmt.Errorf("agent enrollment rejected (HTTP 409): %s", msg)
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		// Permanent failure before promotion (e.g., 401 expired/invalid code).
		// Remove temporary candidate only; preserve confirmed agent-identity.json!
		clearCandidateIdentity(c.Config.DataDir)
		return "", false, fmt.Errorf("agent enrollment failed (HTTP %d): %s", res.StatusCode, strings.TrimSpace(string(body)))
	}
	var out struct {
		NodeID       int64  `json:"node_id"`
		EnrollmentID int64  `json:"enrollment_id"`
		NodeToken    string `json:"node_token"`
	}
	if json.Unmarshal(body, &out) == nil && strings.TrimSpace(out.NodeToken) != "" {
		candidate = strings.TrimSpace(out.NodeToken)
		_ = saveCandidateIdentity(c.Config.DataDir, persistedAgentIdentity{
			HubURL:         normHub,
			NodeToken:      candidate,
			EnrollCodeHash: codeHash,
			NodeID:         out.NodeID,
			EnrollmentID:   out.EnrollmentID,
			UpdatedAt:      time.Now().Unix(),
		})
	}
	return candidate, true, nil
}
