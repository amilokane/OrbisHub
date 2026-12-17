package hub

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

const defaultWarpRegisterURL = "https://api.cloudflareclient.com/v0a2158/reg"

var defaultWarpHTTPClient = &http.Client{Timeout: 15 * time.Second}

type warpRegisterResult struct {
	Type         string   `json:"type"`
	WGPrivateKey string   `json:"wg_private_key"`
	WGPeerPubKey string   `json:"wg_peer_public_key"`
	WGEndpoint   string   `json:"wg_endpoint"`
	WGLocalAddrs []string `json:"wg_local_addrs"`
	WGReserved   []int    `json:"wg_reserved"`
	WGMTU        int      `json:"wg_mtu"`
	DeviceID     string   `json:"device_id,omitempty"`
}

func registerCloudflareWARP(ctx context.Context, client *http.Client, endpointURL string) (warpRegisterResult, error) {
	privKey, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return warpRegisterResult{}, err
	}
	privB64 := base64.StdEncoding.EncodeToString(privKey.Bytes())
	pubB64 := base64.StdEncoding.EncodeToString(privKey.PublicKey().Bytes())

	payload := map[string]any{
		"key":           pubB64,
		"install_id":    "",
		"fcm_token":     "",
		"tos":           time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		"model":         "PC",
		"serial_number": "",
		"locale":        "en_US",
	}
	rawBody, err := json.Marshal(payload)
	if err != nil {
		return warpRegisterResult{}, err
	}
	if endpointURL == "" {
		endpointURL = defaultWarpRegisterURL
	}
	if client == nil {
		client = defaultWarpHTTPClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointURL, bytes.NewReader(rawBody))
	if err != nil {
		return warpRegisterResult{}, err
	}
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	req.Header.Set("CF-Client-Version", "a-6.11-2223")
	req.Header.Set("User-Agent", "okhttp/3.12.1")

	resp, err := client.Do(req)
	if err != nil {
		return warpRegisterResult{}, fmt.Errorf("contact Cloudflare WARP API: %w", err)
	}
	defer resp.Body.Close()
	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return warpRegisterResult{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return warpRegisterResult{}, fmt.Errorf("Cloudflare WARP API returned HTTP %d", resp.StatusCode)
	}

	var parsed struct {
		ID     string `json:"id"`
		Config struct {
			ClientID string `json:"client_id"`
			Peers    []struct {
				PublicKey string `json:"public_key"`
				Endpoint  struct {
					Host string `json:"host"`
					V4   string `json:"v4"`
				} `json:"endpoint"`
			} `json:"peers"`
			Interface struct {
				Addresses struct {
					V4 string `json:"v4"`
					V6 string `json:"v6"`
				} `json:"addresses"`
			} `json:"interface"`
		} `json:"config"`
	}
	if err := json.Unmarshal(bodyBytes, &parsed); err != nil {
		return warpRegisterResult{}, fmt.Errorf("parse Cloudflare WARP response: %w", err)
	}
	if len(parsed.Config.Peers) == 0 || parsed.Config.Peers[0].PublicKey == "" {
		return warpRegisterResult{}, errors.New("Cloudflare WARP response missing peer key")
	}

	peer := parsed.Config.Peers[0]
	endpoint := strings.TrimSpace(peer.Endpoint.Host)
	if endpoint == "" {
		endpoint = strings.TrimSpace(peer.Endpoint.V4)
	}
	if endpoint == "" {
		endpoint = "engage.cloudflareclient.com:2408"
	} else if !strings.Contains(endpoint, ":") {
		endpoint += ":2408"
	}

	var addrs []string
	if v4 := strings.TrimSpace(parsed.Config.Interface.Addresses.V4); v4 != "" {
		if !strings.Contains(v4, "/") {
			v4 += "/32"
		}
		addrs = append(addrs, v4)
	}
	if v6 := strings.TrimSpace(parsed.Config.Interface.Addresses.V6); v6 != "" {
		if !strings.Contains(v6, "/") {
			v6 += "/128"
		}
		addrs = append(addrs, v6)
	}
	if len(addrs) == 0 {
		addrs = []string{"172.16.0.2/32"}
	}

	var reserved []int
	if cid := strings.TrimSpace(parsed.Config.ClientID); cid != "" {
		if dec, err := base64.StdEncoding.DecodeString(cid); err == nil && len(dec) >= 3 {
			reserved = []int{int(dec[0]), int(dec[1]), int(dec[2])}
		}
	}

	res := warpRegisterResult{
		Type:         "wireguard",
		WGPrivateKey: privB64,
		WGPeerPubKey: strings.TrimSpace(peer.PublicKey),
		WGEndpoint:   endpoint,
		WGLocalAddrs: addrs,
		WGReserved:   reserved,
		WGMTU:        1280,
		DeviceID:     parsed.ID,
	}
	check := model.NodeUnlockConfig{
		Enabled:      true,
		Type:         "wireguard",
		Mode:         "all",
		WGPrivateKey: res.WGPrivateKey,
		WGPeerPubKey: res.WGPeerPubKey,
		WGEndpoint:   res.WGEndpoint,
		WGLocalAddrs: res.WGLocalAddrs,
		WGReserved:   res.WGReserved,
		WGMTU:        res.WGMTU,
	}
	if err := validateWireGuard(&check); err != nil {
		return warpRegisterResult{}, fmt.Errorf("WARP returned invalid WireGuard config: %w", err)
	}
	return res, nil
}

// ParseWireGuardConf parses a standard WireGuard / wgcf-profile.conf text into unlock fields.
func ParseWireGuardConf(raw string) (warpRegisterResult, error) {
	res := warpRegisterResult{Type: "wireguard", WGMTU: 1280}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "[") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := strings.TrimSpace(v)
		switch key {
		case "privatekey":
			res.WGPrivateKey = val
		case "publickey":
			res.WGPeerPubKey = val
		case "endpoint":
			res.WGEndpoint = val
		case "mtu":
			if n, err := strconv.Atoi(val); err == nil {
				res.WGMTU = n
			}
		case "address":
			for _, part := range strings.Split(val, ",") {
				if addr := strings.TrimSpace(part); addr != "" {
					if !strings.Contains(addr, "/") {
						if strings.Contains(addr, ":") {
							addr += "/128"
						} else {
							addr += "/32"
						}
					}
					res.WGLocalAddrs = append(res.WGLocalAddrs, addr)
				}
			}
		case "reserved":
			clean := strings.Trim(val, "[] ")
			var parsed []int
			for _, part := range strings.Split(clean, ",") {
				if n, err := strconv.Atoi(strings.TrimSpace(part)); err == nil {
					parsed = append(parsed, n)
				}
			}
			if len(parsed) == 3 {
				res.WGReserved = parsed
			}
		}
	}
	check := model.NodeUnlockConfig{
		Enabled:      true,
		Type:         "wireguard",
		Mode:         "all",
		WGPrivateKey: res.WGPrivateKey,
		WGPeerPubKey: res.WGPeerPubKey,
		WGEndpoint:   res.WGEndpoint,
		WGLocalAddrs: res.WGLocalAddrs,
		WGReserved:   res.WGReserved,
		WGMTU:        res.WGMTU,
	}
	if err := validateWireGuard(&check); err != nil {
		return warpRegisterResult{}, err
	}
	return res, nil
}

func (s *Server) registerWarpHandler(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	res, err := registerCloudflareWARP(ctx, s.warpClient, "")
	if err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	reply(w, http.StatusOK, res)
}

func (s *Server) parseWireGuardConfHandler(w http.ResponseWriter, r *http.Request) {
	markAuditRecorded(r)
	var in struct {
		Content string `json:"content"`
	}
	if !body(w, r, &in) {
		return
	}
	res, err := ParseWireGuardConf(in.Content)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	reply(w, http.StatusOK, res)
}
