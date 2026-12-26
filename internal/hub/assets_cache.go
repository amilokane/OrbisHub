package hub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/notify"
	p "github.com/orbishub/orbishub/internal/protocol"
	"github.com/orbishub/orbishub/internal/updater"
)

const (
	defaultAssetCacheMaxBytes int64 = 512 << 20 // 512 MiB
	maxSingleAssetBytes       int64 = 256 << 20 // 256 MiB
)

var (
	strictAssetVersionRe = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+$`)
	eventErrorCodeRe     = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,64}$`)
)

type assetFlight struct {
	done chan struct{}
	info model.CachedAssetInfo
	err  error
}

type assetCacheManager struct {
	mu       sync.Mutex
	flights  map[string]*assetFlight
	inUse    map[string]int
	maxBytes int64
}

func newAssetCacheManager() *assetCacheManager {
	return &assetCacheManager{
		flights:  map[string]*assetFlight{},
		inUse:    map[string]int{},
		maxBytes: defaultAssetCacheMaxBytes,
	}
}

func (s *Server) assetCacheDir() string {
	base := strings.TrimSpace(s.cfg.DataDir)
	if base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "asset-cache")
}

func (s *Server) assetClient() *http.Client {
	if s.assetHTTPClient != nil {
		return s.assetHTTPClient
	}
	c := notify.SafeHTTPClient()
	c.Timeout = 3 * time.Minute
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if req.URL.Scheme != "https" {
			return errors.New("refused non-HTTPS redirect")
		}
		return nil
	}
	return c
}

func validateAssetKey(component, version, goos, goarch string) (normComp, normVer, normOS, normArch string, err error) {
	normComp = strings.ToLower(strings.TrimSpace(component))
	switch normComp {
	case "orbishub", "singbox", "xray":
	default:
		return "", "", "", "", errors.New("component must be orbishub, singbox, or xray")
	}
	normOS = strings.ToLower(strings.TrimSpace(goos))
	if normOS != "linux" {
		return "", "", "", "", errors.New("os must be linux")
	}
	normArch = strings.ToLower(strings.TrimSpace(goarch))
	if normArch != "amd64" && normArch != "arm64" {
		return "", "", "", "", errors.New("arch must be amd64 or arm64")
	}
	normVer = strings.TrimSpace(version)
	if !strictAssetVersionRe.MatchString(normVer) {
		return "", "", "", "", errors.New("version must be a strict release semver such as v1.7.0")
	}
	if !strings.HasPrefix(normVer, "v") {
		normVer = "v" + normVer
	}
	return normComp, normVer, normOS, normArch, nil
}

type officialAssetTarget struct {
	Filename    string
	DownloadURL string
	SumsURL     string // for orbishub SHA256SUMS.txt or xray .dgst
	ReleaseAPI  string // GitHub release API URL for digest lookup
}

func officialAssetSpec(component, normVer, goos, goarch string) (officialAssetTarget, error) {
	plain := strings.TrimPrefix(normVer, "v")
	switch component {
	case "orbishub":
		file := fmt.Sprintf("orbishub-%s-%s", goos, goarch)
		base := "https://github.com/" + updater.ReleaseRepo + "/releases/download/" + normVer
		return officialAssetTarget{
			Filename:    file,
			DownloadURL: base + "/" + file,
			SumsURL:     base + "/SHA256SUMS.txt",
		}, nil
	case "singbox":
		file := fmt.Sprintf("sing-box-%s-%s-%s.tar.gz", plain, goos, goarch)
		base := "https://github.com/SagerNet/sing-box/releases/download/" + normVer
		return officialAssetTarget{
			Filename:    file,
			DownloadURL: base + "/" + file,
			ReleaseAPI:  "https://api.github.com/repos/SagerNet/sing-box/releases/tags/" + normVer,
		}, nil
	case "xray":
		xrayArch := "64"
		if goarch == "arm64" {
			xrayArch = "arm64-v8a"
		}
		file := fmt.Sprintf("Xray-%s-%s.zip", goos, xrayArch)
		base := "https://github.com/XTLS/Xray-core/releases/download/" + normVer
		return officialAssetTarget{
			Filename:    file,
			DownloadURL: base + "/" + file,
			SumsURL:     base + "/" + file + ".dgst",
			ReleaseAPI:  "https://api.github.com/repos/XTLS/Xray-core/releases/tags/" + normVer,
		}, nil
	default:
		return officialAssetTarget{}, errors.New("unsupported component")
	}
}

func assetCacheKey(component, normVer, goos, goarch string) string {
	return fmt.Sprintf("%s-%s-%s-%s", component, normVer, goos, goarch)
}

func (s *Server) assetPaths(key string) (binPath, metaPath string) {
	dir := s.assetCacheDir()
	return filepath.Join(dir, key+".bin"), filepath.Join(dir, key+".json")
}

func computeFileSHA256(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func (s *Server) readVerifiedCachedAsset(component, version, goos, goarch string) (info model.CachedAssetInfo, binPath string, ok bool, corrupt bool) {
	c, v, o, a, err := validateAssetKey(component, version, goos, goarch)
	if err != nil {
		return model.CachedAssetInfo{}, "", false, false
	}
	key := assetCacheKey(c, v, o, a)
	binPath, metaPath := s.assetPaths(key)
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		return model.CachedAssetInfo{}, "", false, false
	}
	if err := json.Unmarshal(raw, &info); err != nil || !model.ValidSHA256(info.SHA256) || info.Component != c || info.OS != o || info.Arch != a || info.Version != v {
		_ = os.Remove(binPath)
		_ = os.Remove(metaPath)
		return model.CachedAssetInfo{}, "", false, true
	}
	sum, size, err := computeFileSHA256(binPath)
	if err != nil {
		if os.IsNotExist(err) {
			_ = os.Remove(metaPath)
			return model.CachedAssetInfo{}, "", false, false
		}
		return model.CachedAssetInfo{}, "", false, true
	}
	if !strings.EqualFold(sum, info.SHA256) || (info.Size > 0 && size != info.Size) {
		_ = os.Remove(binPath)
		_ = os.Remove(metaPath)
		return model.CachedAssetInfo{}, "", false, true
	}
	return info, binPath, true, false
}

func (s *Server) listCachedAssets() ([]model.CachedAssetInfo, int64) {
	dir := s.assetCacheDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []model.CachedAssetInfo{}, 0
	}
	items := []model.CachedAssetInfo{}
	var total int64
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, ent.Name()))
		if err != nil {
			continue
		}
		var info model.CachedAssetInfo
		if json.Unmarshal(raw, &info) != nil || !model.ValidSHA256(info.SHA256) {
			continue
		}
		binPath := strings.TrimSuffix(filepath.Join(dir, ent.Name()), ".json") + ".bin"
		st, serr := os.Stat(binPath)
		if serr != nil || !st.Mode().IsRegular() {
			continue
		}
		info.Size = st.Size()
		total += st.Size()
		items = append(items, info)
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].VerifiedAt > items[j].VerifiedAt
	})
	return items, total
}

func (s *Server) evictAssetCacheForSpace(needed int64) error {
	if s.assetCache == nil {
		return nil
	}
	maxBytes := s.assetCache.maxBytes
	if maxBytes <= 0 {
		maxBytes = defaultAssetCacheMaxBytes
	}
	if needed > maxBytes {
		return errors.New("asset exceeds configured cache capacity")
	}
	items, total := s.listCachedAssets()
	if total+needed <= maxBytes {
		return nil
	}
	// Evict oldest first, skipping files currently being served.
	sort.Slice(items, func(i, j int) bool {
		return items[i].VerifiedAt < items[j].VerifiedAt
	})
	for _, it := range items {
		if total+needed <= maxBytes {
			break
		}
		key := assetCacheKey(it.Component, it.Version, it.OS, it.Arch)
		if s.assetCache.inUse[key] > 0 {
			continue
		}
		binPath, metaPath := s.assetPaths(key)
		if err := os.Remove(binPath); err != nil {
			continue
		}
		_ = os.Remove(metaPath)
		total -= it.Size
	}
	if total+needed > maxBytes {
		return errors.New("asset cache full; active downloads prevent eviction")
	}
	return nil
}

func parseOfficialSHA256FromText(text, filename string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		// Xray .dgst format: "SHA2-256= <hex>"
		if strings.HasPrefix(strings.ToUpper(line), "SHA2-256=") {
			cand := strings.TrimSpace(line[len("SHA2-256="):])
			if model.ValidSHA256(cand) {
				return strings.ToLower(cand)
			}
		}
		// Standard SHA256SUMS.txt format: "<hex>  <filename>"
		fields := strings.Fields(line)
		if len(fields) >= 2 && model.ValidSHA256(fields[0]) {
			name := strings.TrimPrefix(fields[1], "*")
			if name == filename || filepath.Base(name) == filename {
				return strings.ToLower(fields[0])
			}
		}
	}
	return ""
}

func (s *Server) fetchAssetBytes(ctx context.Context, rawURL, proxy string, limit int64) ([]byte, error) {
	client := s.assetClient()
	tryURL := func(reqCtx context.Context, u string) ([]byte, error) {
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "OrbisHub-AssetCache")
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		return io.ReadAll(io.LimitReader(resp.Body, limit))
	}
	useProxy := proxy != "" && model.ValidGitHubProxy(proxy)
	directCtx := ctx
	if useProxy {
		var cancel context.CancelFunc
		directCtx, cancel = context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
	}
	data, err := tryURL(directCtx, rawURL)
	if err != nil && useProxy {
		return tryURL(ctx, strings.TrimRight(proxy, "/")+"/"+rawURL)
	}
	return data, err
}

func (s *Server) resolveOfficialAssetSHA256(ctx context.Context, target officialAssetTarget, proxy string) (string, error) {
	if target.SumsURL != "" {
		if raw, err := s.fetchAssetBytes(ctx, target.SumsURL, proxy, 2<<20); err == nil {
			if digest := parseOfficialSHA256FromText(string(raw), target.Filename); digest != "" {
				return digest, nil
			}
		}
	}
	if target.ReleaseAPI != "" {
		raw, err := s.fetchAssetBytes(ctx, target.ReleaseAPI, proxy, 4<<20)
		if err != nil {
			return "", fmt.Errorf("fetch official release metadata: %w", err)
		}
		var rel struct {
			Assets []struct {
				Name   string `json:"name"`
				URL    string `json:"browser_download_url"`
				Digest string `json:"digest"`
			} `json:"assets"`
		}
		if err := json.Unmarshal(raw, &rel); err != nil {
			return "", fmt.Errorf("parse release metadata: %w", err)
		}
		for _, a := range rel.Assets {
			if a.Name == target.Filename || a.URL == target.DownloadURL {
				if hexHash, ok := strings.CutPrefix(a.Digest, "sha256:"); ok && model.ValidSHA256(hexHash) {
					return strings.ToLower(hexHash), nil
				}
			}
		}
	}
	return "", errors.New("official SHA-256 checksum unavailable for this release asset")
}

func (s *Server) prefetchAsset(ctx context.Context, component, version, goos, goarch, proxy string) (model.CachedAssetInfo, error) {
	c, v, o, a, err := validateAssetKey(component, version, goos, goarch)
	if err != nil {
		return model.CachedAssetInfo{}, err
	}
	if info, _, ok, _ := s.readVerifiedCachedAsset(c, v, o, a); ok {
		return info, nil
	}
	key := assetCacheKey(c, v, o, a)
	s.assetCache.mu.Lock()
	if existing, busy := s.assetCache.flights[key]; busy {
		s.assetCache.mu.Unlock()
		select {
		case <-existing.done:
			return existing.info, existing.err
		case <-ctx.Done():
			return model.CachedAssetInfo{}, ctx.Err()
		}
	}
	fl := &assetFlight{done: make(chan struct{})}
	s.assetCache.flights[key] = fl
	s.assetCache.mu.Unlock()

	defer func() {
		s.assetCache.mu.Lock()
		delete(s.assetCache.flights, key)
		s.assetCache.mu.Unlock()
		close(fl.done)
	}()

	target, err := officialAssetSpec(c, v, o, a)
	if err != nil {
		fl.err = err
		return model.CachedAssetInfo{}, err
	}
	expectedDigest, err := s.resolveOfficialAssetSHA256(ctx, target, proxy)
	if err != nil {
		fl.err = err
		return model.CachedAssetInfo{}, err
	}

	dir := s.assetCacheDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		fl.err = err
		return model.CachedAssetInfo{}, err
	}
	tmp, err := os.CreateTemp(dir, ".prefetch-*.tmp")
	if err != nil {
		fl.err = err
		return model.CachedAssetInfo{}, err
	}
	tmpPath := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	downloadTo := func(rawURL string) (int64, string, error) {
		if _, err := tmp.Seek(0, io.SeekStart); err != nil {
			return 0, "", err
		}
		if err := tmp.Truncate(0); err != nil {
			return 0, "", err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return 0, "", err
		}
		req.Header.Set("User-Agent", "OrbisHub-AssetCache")
		resp, err := s.assetClient().Do(req)
		if err != nil {
			return 0, "", err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return 0, "", fmt.Errorf("download returned HTTP %d", resp.StatusCode)
		}
		h := sha256.New()
		n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(resp.Body, maxSingleAssetBytes+1))
		if err != nil {
			return 0, "", err
		}
		if n == 0 || n > maxSingleAssetBytes {
			return 0, "", errors.New("downloaded asset size invalid")
		}
		return n, hex.EncodeToString(h.Sum(nil)), nil
	}

	var size int64
	var actualDigest string
	source := "official"
	useProxy := proxy != "" && model.ValidGitHubProxy(proxy)
	if useProxy {
		source = "github_proxy"
		size, actualDigest, err = downloadTo(strings.TrimRight(proxy, "/") + "/" + target.DownloadURL)
		if err != nil && ctx.Err() == nil {
			source = "official"
			size, actualDigest, err = downloadTo(target.DownloadURL)
		}
	} else {
		size, actualDigest, err = downloadTo(target.DownloadURL)
	}
	if closeErr := tmp.Close(); err == nil && closeErr != nil {
		err = closeErr
	}
	if err != nil {
		fl.err = err
		return model.CachedAssetInfo{}, err
	}
	if !strings.EqualFold(actualDigest, expectedDigest) {
		fl.err = errors.New("asset SHA-256 verification failed")
		return model.CachedAssetInfo{}, fl.err
	}
	s.assetCache.mu.Lock()
	defer s.assetCache.mu.Unlock()
	if err := s.evictAssetCacheForSpace(size); err != nil {
		fl.err = err
		return model.CachedAssetInfo{}, err
	}

	binPath, metaPath := s.assetPaths(key)
	info := model.CachedAssetInfo{
		Component:  c,
		Version:    v,
		OS:         o,
		Arch:       a,
		Filename:   target.Filename,
		SHA256:     strings.ToLower(actualDigest),
		Size:       size,
		VerifiedAt: time.Now().Unix(),
		Source:     source,
	}
	metaBytes, err := json.Marshal(info)
	if err != nil {
		fl.err = err
		return model.CachedAssetInfo{}, err
	}
	metaTmp := metaPath + ".tmp"
	if err := os.WriteFile(metaTmp, metaBytes, 0600); err != nil {
		fl.err = err
		return model.CachedAssetInfo{}, err
	}
	if err := os.Rename(tmpPath, binPath); err != nil {
		_ = os.Remove(metaTmp)
		fl.err = err
		return model.CachedAssetInfo{}, err
	}
	cleanupTmp = false
	if err := os.Rename(metaTmp, metaPath); err != nil {
		_ = os.Remove(metaTmp)
		_ = os.Remove(binPath)
		fl.err = err
		return model.CachedAssetInfo{}, err
	}
	fl.info = info
	return info, nil
}

// --- Batch G HTTP Handlers ---

func sanitizeEventDetail(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 256 {
		s = s[:256]
	}
	for _, prefix := range []string{"enroll_", "ev_", "dl_"} {
		if idx := strings.Index(s, prefix); idx >= 0 {
			end := idx + len(prefix)
			for end < len(s) && ((s[end] >= '0' && s[end] <= '9') || (s[end] >= 'a' && s[end] <= 'f') || (s[end] >= 'A' && s[end] <= 'F')) {
				end++
			}
			s = s[:idx] + "[redacted]" + s[end:]
		}
	}
	return s
}

// POST /api/agent/install-events
// Scoped exclusively to enrollment event_token (rejects admin JWT, node token, and download_token).
func (s *Server) postAgentInstallEvent(w http.ResponseWriter, r *http.Request) {
	ip := s.subscriptionClientIP(r)
	if s.wsLimiter != nil {
		if ok, retry := s.wsLimiter.allow(ip, time.Now()); !ok {
			writeRateLimited(w, retry)
			return
		}
	}
	tok := bearer(r)
	if tok == "" {
		fail(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	enroll, err := s.store.LookupEnrollmentByEventToken(tok)
	if err != nil {
		fail(w, http.StatusUnauthorized, "invalid install event token")
		return
	}
	if enroll.Status == "revoked" || enroll.Status == "expired" || (enroll.ExpiresAt > 0 && time.Now().Unix() > enroll.ExpiresAt+900) {
		fail(w, http.StatusUnauthorized, "enrollment expired or revoked")
		return
	}
	var in struct {
		Seq        int    `json:"seq"`
		Stage      string `json:"stage"`
		Result     string `json:"result"`
		ErrorCode  string `json:"error_code"`
		DurationMs int64  `json:"duration_ms"`
		Detail     string `json:"detail"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	if err := dec.Decode(&in); err != nil || dec.Decode(new(any)) != io.EOF {
		fail(w, http.StatusBadRequest, "invalid event payload")
		return
	}
	if in.Seq < 1 || in.Seq > 1000 {
		fail(w, http.StatusBadRequest, "invalid event seq")
		return
	}
	switch in.Stage {
	case "preflight", "download", "verify", "start":
	default:
		fail(w, http.StatusBadRequest, "invalid stage")
		return
	}
	switch in.Result {
	case "started", "done", "failed":
	default:
		fail(w, http.StatusBadRequest, "invalid result")
		return
	}
	if in.DurationMs < 0 {
		in.DurationMs = 0
	}
	errCode := strings.TrimSpace(in.ErrorCode)
	if errCode != "" && !eventErrorCodeRe.MatchString(errCode) {
		fail(w, http.StatusBadRequest, "invalid error_code")
		return
	}
	recorded, err := s.store.RecordInstallEvent(model.InstallEvent{
		EnrollmentID: enroll.ID,
		NodeID:       enroll.NodeID,
		Seq:          in.Seq,
		Stage:        in.Stage,
		Result:       in.Result,
		ErrorCode:    errCode,
		DurationMs:   in.DurationMs,
		Detail:       sanitizeEventDetail(in.Detail),
		CreatedAt:    time.Now().Unix(),
	})
	if err != nil {
		result(w, nil, err)
		return
	}
	reply(w, http.StatusOK, map[string]any{"status": "ok", "recorded": recorded})
}

// GET /install/assets/{component}/{version}/{os}/{arch}
// Scoped to enrollment download_token OR active authenticated node Bearer token.
// Strictly rejects event_token (download scope separated from event reporting scope).
func (s *Server) serveCachedAsset(w http.ResponseWriter, r *http.Request) {
	ip := s.subscriptionClientIP(r)
	if s.wsLimiter != nil {
		if ok, retry := s.wsLimiter.allow(ip, time.Now()); !ok {
			writeRateLimited(w, retry)
			return
		}
	}
	tok := bearer(r)
	if tok == "" {
		fail(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	authorized := false
	if enroll, err := s.store.LookupEnrollmentByDownloadToken(tok); err == nil {
		if enroll.Status != "revoked" && enroll.Status != "expired" && time.Now().Unix() <= enroll.ExpiresAt+900 {
			authorized = true
		}
	} else if node, err := s.store.GetByToken(tok); err == nil && node.Enabled && node.PendingAction == "" {
		authorized = true
	}
	if !authorized {
		fail(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	comp, ver, goos, goarch, err := validateAssetKey(
		chi.URLParam(r, "component"),
		chi.URLParam(r, "version"),
		chi.URLParam(r, "os"),
		chi.URLParam(r, "arch"),
	)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	key := assetCacheKey(comp, ver, goos, goarch)
	s.assetCache.mu.Lock()
	s.assetCache.inUse[key]++
	s.assetCache.mu.Unlock()
	defer func() {
		s.assetCache.mu.Lock()
		if s.assetCache.inUse[key] > 1 {
			s.assetCache.inUse[key]--
		} else {
			delete(s.assetCache.inUse, key)
		}
		s.assetCache.mu.Unlock()
	}()

	info, binPath, ok, corrupt := s.readVerifiedCachedAsset(comp, ver, goos, goarch)
	if corrupt {
		failCode(w, http.StatusServiceUnavailable, "asset_corrupt", "cached asset failed integrity check and was cleared")
		return
	}
	if !ok {
		fail(w, http.StatusNotFound, "asset not cached")
		return
	}
	f, err := os.Open(binPath)
	if err != nil {
		fail(w, http.StatusNotFound, "asset not cached")
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		fail(w, http.StatusInternalServerError, "failed to read asset")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename=%q`, info.Filename))
	w.Header().Set("X-Asset-SHA256", info.SHA256)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeContent(w, r, info.Filename, st.ModTime(), f)
}

func (s *Server) listAssetCacheHandler(w http.ResponseWriter, r *http.Request) {
	items, total := s.listCachedAssets()
	maxBytes := defaultAssetCacheMaxBytes
	if s.assetCache != nil && s.assetCache.maxBytes > 0 {
		maxBytes = s.assetCache.maxBytes
	}
	reply(w, http.StatusOK, map[string]any{
		"items":       items,
		"total_bytes": total,
		"max_bytes":   maxBytes,
	})
}

func (s *Server) prefetchAssetCacheHandler(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Component string `json:"component"`
		Version   string `json:"version"`
		OS        string `json:"os"`
		Arch      string `json:"arch"`
	}
	if !body(w, r, &in) {
		return
	}
	if in.OS == "" {
		in.OS = "linux"
	}
	if in.Arch == "" {
		in.Arch = "amd64"
	}
	settings, err := s.cachedSettings()
	if err != nil {
		result(w, nil, err)
		return
	}
	ver := strings.TrimSpace(in.Version)
	if ver == "" || strings.EqualFold(ver, "latest") {
		resolved, rerr := s.resolveLatestComponentVersion(r.Context(), strings.ToLower(strings.TrimSpace(in.Component)), settings.GitHubProxy)
		if rerr != nil {
			fail(w, http.StatusBadGateway, "resolve latest release: "+rerr.Error())
			return
		}
		ver = resolved
	}
	info, err := s.prefetchAsset(r.Context(), in.Component, ver, in.OS, in.Arch, settings.GitHubProxy)
	if err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	actor, _ := r.Context().Value(adminKey{}).(model.Admin)
	s.recordAudit(r, actor.Username, "asset_cache.prefetch", fmt.Sprintf("%s:%s:%s/%s", info.Component, info.Version, info.OS, info.Arch), "ok", info.SHA256[:12])
	reply(w, http.StatusOK, info)
}

func (s *Server) resolveLatestComponentVersion(ctx context.Context, component, proxy string) (string, error) {
	switch component {
	case "orbishub":
		rel, err := updater.FetchLatestRelease(ctx, s.assetClient(), proxy, false)
		if err != nil {
			return "", err
		}
		return rel.TagName, nil
	case "singbox", "xray":
		meta := kernelReleaseRepos[component]
		rels, err := fetchKernelReleasesWithProxy(ctx, s.assetClient(), meta.repo, meta.minVersion, proxy)
		if err != nil || len(rels) == 0 {
			if err != nil {
				return "", err
			}
			return "", errors.New("no official release found")
		}
		return rels[0].Tag, nil
	default:
		return "", errors.New("unsupported component")
	}
}

func (s *Server) clearAssetCacheHandler(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filterComp := strings.ToLower(strings.TrimSpace(q.Get("component")))
	filterVer := strings.TrimSpace(q.Get("version"))
	filterOS := strings.ToLower(strings.TrimSpace(q.Get("os")))
	filterArch := strings.ToLower(strings.TrimSpace(q.Get("arch")))

	s.assetCache.mu.Lock()
	items, _ := s.listCachedAssets()
	removed, skippedInUse := 0, 0
	for _, it := range items {
		if filterComp != "" && it.Component != filterComp {
			continue
		}
		if filterVer != "" && strings.TrimPrefix(it.Version, "v") != strings.TrimPrefix(filterVer, "v") {
			continue
		}
		if filterOS != "" && it.OS != filterOS {
			continue
		}
		if filterArch != "" && it.Arch != filterArch {
			continue
		}
		key := assetCacheKey(it.Component, it.Version, it.OS, it.Arch)
		if s.assetCache.inUse[key] > 0 {
			skippedInUse++
			continue
		}
		binPath, metaPath := s.assetPaths(key)
		if err := os.Remove(binPath); err != nil {
			continue
		}
		_ = os.Remove(metaPath)
		removed++
	}
	s.assetCache.mu.Unlock()
	reply(w, http.StatusOK, map[string]any{"removed": removed, "skipped_in_use": skippedInUse})
}

// attachHubCachedKernelAsset populates HubAssetURL, AssetAuthToken, SHA256, and
// DownloadStrategy="auto" on InstallKernelPayload when the Hub already holds a
// verified cached archive matching the target node's OS/Arch.
func (s *Server) attachHubCachedKernelAsset(ctx context.Context, node model.Node, settings model.SystemSettings, payload *p.InstallKernelPayload) {
	hubURL := strings.TrimRight(strings.TrimSpace(settings.HubPublicURL), "/")
	if hubURL == "" || payload == nil {
		return
	}
	nodeOS := strings.ToLower(strings.TrimSpace(node.OS))
	nodeArch := strings.ToLower(strings.TrimSpace(node.Arch))
	if nodeOS != "linux" || (nodeArch != "amd64" && nodeArch != "arm64") {
		return
	}
	targetVer := strings.TrimSpace(payload.Version)
	if targetVer == "" || strings.EqualFold(targetVer, "latest") {
		lookup, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		release, err := s.resolveLatestComponentVersion(lookup, payload.KernelType, settings.GitHubProxy)
		if err != nil {
			return
		}
		targetVer = release
		payload.Version = release
	}
	matched, _, ok, _ := s.readVerifiedCachedAsset(payload.KernelType, targetVer, nodeOS, nodeArch)
	if !ok || payload.SHA256 != "" && !strings.EqualFold(payload.SHA256, matched.SHA256) {
		return
	}
	payload.Version = matched.Version
	payload.SHA256 = matched.SHA256
	payload.DownloadStrategy = "auto"
	payload.HubAssetURL = fmt.Sprintf("%s/install/assets/%s/%s/%s/%s", hubURL, matched.Component, matched.Version, matched.OS, matched.Arch)
	payload.AssetAuthToken = node.Token
}
