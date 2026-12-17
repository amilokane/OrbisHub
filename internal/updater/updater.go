package updater

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/notify"
)

const (
	ReleaseRepo     = "amilokane/OrbisHub"
	RestartExitCode = 42
	maxBinaryBytes  = 128 << 20
)

type ReleaseInfo struct {
	TagName     string `json:"tag_name"`
	Name        string `json:"name"`
	PublishedAt string `json:"published_at"`
	HTMLURL     string `json:"html_url"`
	Body        string `json:"body"`
}

var (
	restartFlag        atomic.Bool
	cacheMu            sync.Mutex
	cachedInfo         *ReleaseInfo
	cachedAt           time.Time
	cachedProxy        string
	defaultUpdaterHTTP = newSafeClient()
	selfUpgradeOnce    sync.Once
	selfUpgradeOK      bool
	selfUpgradeMode    string
)

func RequestRestart()     { restartFlag.Store(true) }
func RestartNeeded() bool { return restartFlag.Load() }

// CanSelfUpgrade detects whether the running binary can be atomically replaced
// in place and restarted by a process supervisor such as systemd.
func CanSelfUpgrade() (bool, string) {
	selfUpgradeOnce.Do(func() {
		selfUpgradeOK, selfUpgradeMode = detectSelfUpgrade()
	})
	return selfUpgradeOK, selfUpgradeMode
}

func detectSelfUpgrade() (bool, string) {
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return false, "docker"
	}
	if runtime.GOOS != "linux" {
		return false, runtime.GOOS
	}
	exe, err := os.Executable()
	if err != nil {
		return false, "linux"
	}
	resolved, err := filepath.EvalSymlinks(exe)
	if err == nil {
		exe = resolved
	}
	dir := filepath.Dir(exe)
	probe, err := os.CreateTemp(dir, ".orbishub-upgrade-probe-*")
	if err != nil {
		return false, "systemd-readonly"
	}
	name := probe.Name()
	_ = probe.Close()
	_ = os.Remove(name)
	return true, "systemd"
}

// CompareVersions compares two semantic version strings (ignoring leading 'v'
// and any build/prerelease suffix after '+' or '-').
// Returns -1 if a < b, 0 if equal, 1 if a > b.
func CompareVersions(a, b string) int {
	pa, pb := parseSemver(a), parseSemver(b)
	for i := range 3 {
		if pa[i] < pb[i] {
			return -1
		}
		if pa[i] > pb[i] {
			return 1
		}
	}
	return 0
}

func parseSemver(v string) [3]int {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	if idx := strings.IndexAny(v, "+-"); idx >= 0 {
		v = v[:idx]
	}
	parts := strings.Split(v, ".")
	var out [3]int
	for i := 0; i < len(parts) && i < 3; i++ {
		n, err := strconv.Atoi(parts[i])
		if err == nil && n >= 0 {
			out[i] = n
		}
	}
	return out
}

func newSafeClient() *http.Client {
	c := notify.SafeHTTPClient()
	c.Timeout = 90 * time.Second
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		if req.URL.Scheme != "https" {
			return errors.New("refused non-HTTPS redirect")
		}
		return nil
	}
	return c
}

func safeClient() *http.Client {
	return defaultUpdaterHTTP
}

// FetchLatestRelease fetches the latest GitHub release metadata with a 5-minute cache.
func FetchLatestRelease(ctx context.Context, client *http.Client, githubProxy string, force bool) (ReleaseInfo, error) {
	if !force {
		cacheMu.Lock()
		if cachedInfo != nil && cachedProxy == githubProxy && time.Since(cachedAt) < 5*time.Minute {
			out := *cachedInfo
			cacheMu.Unlock()
			return out, nil
		}
		cacheMu.Unlock()
	}
	if client == nil {
		client = safeClient()
	}
	endpoint := "https://api.github.com/repos/" + ReleaseRepo + "/releases/latest"
	directCtx := ctx
	useProxy := githubProxy != "" && model.ValidGitHubProxy(githubProxy)
	if useProxy {
		var cancel context.CancelFunc
		directCtx, cancel = context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
	}
	info, err := fetchRelease(directCtx, client, endpoint)
	if err != nil && useProxy {
		info, err = fetchRelease(ctx, client, strings.TrimRight(githubProxy, "/")+"/"+endpoint)
	}
	if err != nil {
		return ReleaseInfo{}, err
	}
	cacheMu.Lock()
	copyInfo := info
	cachedInfo = &copyInfo
	cachedAt = time.Now()
	cachedProxy = githubProxy
	cacheMu.Unlock()
	return info, nil
}

func fetchRelease(ctx context.Context, client *http.Client, endpoint string) (ReleaseInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return ReleaseInfo{}, err
	}
	req.Header.Set("User-Agent", "OrbisHub-Updater")
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return ReleaseInfo{}, fmt.Errorf("fetch latest release: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ReleaseInfo{}, fmt.Errorf("GitHub API returned HTTP %d", resp.StatusCode)
	}
	var info ReleaseInfo
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&info); err != nil {
		return ReleaseInfo{}, fmt.Errorf("decode release metadata: %w", err)
	}
	if info.TagName == "" {
		return ReleaseInfo{}, errors.New("empty tag_name in release metadata")
	}
	return info, nil
}

// DownloadAndReplaceSelf downloads the target release binary for the current
// Linux architecture, verifies its SHA-256 against SHA256SUMS.txt, and
// atomically replaces the currently running executable.
func DownloadAndReplaceSelf(ctx context.Context, client *http.Client, targetVersion, githubProxy string) (string, error) {
	if runtime.GOOS != "linux" {
		return "", errors.New("self-upgrade is only supported on Linux")
	}
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		return "", fmt.Errorf("unsupported architecture: %s", runtime.GOARCH)
	}
	if targetVersion == "" || targetVersion == "latest" {
		rel, err := FetchLatestRelease(ctx, client, githubProxy, true)
		if err != nil {
			return "", err
		}
		targetVersion = rel.TagName
	}
	if !strings.HasPrefix(targetVersion, "v") {
		targetVersion = "v" + targetVersion
	}
	if strings.ContainsAny(targetVersion, "/\\?#@ ") {
		return "", errors.New("invalid target version")
	}
	prefix := ""
	if githubProxy != "" {
		if !model.ValidGitHubProxy(githubProxy) {
			return "", errors.New("invalid github_proxy URL")
		}
		prefix = strings.TrimRight(githubProxy, "/") + "/"
	}
	if client == nil {
		client = safeClient()
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	dir := filepath.Dir(exe)
	asset := "orbishub-linux-" + runtime.GOARCH
	base := "https://github.com/" + ReleaseRepo + "/releases/download/" + targetVersion

	// Fetch official SHA256SUMS.txt (prefer direct GitHub, fallback to proxy if configured).
	directCtx := ctx
	if prefix != "" {
		var cancel context.CancelFunc
		directCtx, cancel = context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
	}
	sumsRaw, err := fetchBytes(directCtx, client, base+"/SHA256SUMS.txt", 1<<20)
	if err != nil && prefix != "" {
		sumsRaw, err = fetchBytes(ctx, client, prefix+base+"/SHA256SUMS.txt", 1<<20)
	}
	if err != nil {
		return "", fmt.Errorf("download SHA256SUMS.txt: %w", err)
	}
	expected := parseChecksum(string(sumsRaw), asset)
	if expected == "" {
		return "", fmt.Errorf("no SHA256 entry for %s in SHA256SUMS.txt", asset)
	}

	var tmpPath string
	if prefix != "" {
		tmpPath, err = downloadVerifiedBinary(ctx, client, dir, prefix+base+"/"+asset, expected)
		if err != nil && ctx.Err() == nil {
			if directPath, derr := downloadVerifiedBinary(ctx, client, dir, base+"/"+asset, expected); derr == nil {
				tmpPath, err = directPath, nil
			} else {
				err = fmt.Errorf("proxy failed (%w); direct fallback failed (%v)", err, derr)
			}
		}
	} else {
		tmpPath, err = downloadVerifiedBinary(ctx, client, dir, base+"/"+asset, expected)
	}
	if err != nil {
		return "", err
	}
	if err := os.Rename(tmpPath, exe); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("replace executable: %w", err)
	}
	return targetVersion, nil
}

func downloadVerifiedBinary(ctx context.Context, client *http.Client, dir, rawURL, expected string) (string, error) {
	tmp, err := os.CreateTemp(dir, ".orbishub-update-*.tmp")
	if err != nil {
		return "", fmt.Errorf("cannot write to %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		_ = tmp.Close()
		return "", err
	}
	req.Header.Set("User-Agent", "OrbisHub-Updater")
	resp, err := client.Do(req)
	if err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("download binary: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_ = tmp.Close()
		return "", fmt.Errorf("binary download returned HTTP %d", resp.StatusCode)
	}
	hasher := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, hasher), io.LimitReader(resp.Body, maxBinaryBytes+1))
	var syncErr error
	if err == nil {
		syncErr = tmp.Sync()
	}
	cerr := tmp.Close()
	if err != nil || syncErr != nil || cerr != nil {
		return "", fmt.Errorf("write binary: %w", errors.Join(err, syncErr, cerr))
	}
	if n == 0 || n > maxBinaryBytes {
		return "", errors.New("downloaded binary size out of bounds")
	}
	actual := fmt.Sprintf("%x", hasher.Sum(nil))
	if !strings.EqualFold(actual, expected) {
		return "", errors.New("downloaded binary SHA256 mismatch")
	}
	if err := os.Chmod(tmpPath, 0755); err != nil {
		return "", err
	}
	cleanup = false
	return tmpPath, nil
}

func fetchBytes(ctx context.Context, client *http.Client, rawURL string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "OrbisHub-Updater")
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

func parseChecksum(sums, filename string) string {
	for _, line := range strings.Split(sums, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			name := strings.TrimPrefix(fields[1], "*")
			if name == filename && model.ValidSHA256(fields[0]) {
				return strings.ToLower(fields[0])
			}
		}
	}
	return ""
}
