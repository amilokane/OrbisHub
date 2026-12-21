package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/notify"
	"github.com/orbishub/orbishub/internal/updater"
)

type KernelRelease struct {
	Tag         string `json:"tag"`
	Name        string `json:"name"`
	PublishedAt string `json:"published_at"`
}

type kernelReleaseCacheEntry struct {
	items     []KernelRelease
	fetchedAt time.Time
}

var (
	kernelReleaseMu    sync.Mutex
	kernelReleaseCache = map[string]kernelReleaseCacheEntry{}
)

var kernelReleaseRepos = map[string]struct {
	repo       string
	minVersion string
}{
	"singbox": {repo: "SagerNet/sing-box", minVersion: "1.12.0"},
	"xray":    {repo: "XTLS/Xray-core", minVersion: "24.11.0"},
}

func (s *Server) listKernelReleases(w http.ResponseWriter, r *http.Request) {
	kind := chi.URLParam(r, "kernel")
	meta, ok := kernelReleaseRepos[kind]
	if !ok {
		fail(w, http.StatusNotFound, "unknown kernel")
		return
	}
	force := r.URL.Query().Get("force") == "1" || strings.EqualFold(r.URL.Query().Get("force"), "true")
	if !force {
		kernelReleaseMu.Lock()
		entry, found := kernelReleaseCache[kind]
		kernelReleaseMu.Unlock()
		if found && time.Since(entry.fetchedAt) < 10*time.Minute {
			reply(w, http.StatusOK, map[string]any{"kernel_type": kind, "releases": entry.items})
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	proxy := ""
	if st, serr := s.cachedSettings(); serr == nil {
		proxy = st.GitHubProxy
	}
	items, err := fetchKernelReleasesWithProxy(ctx, nil, meta.repo, meta.minVersion, proxy)
	if err != nil {
		// Return 200 with empty list + warning so the UI smoothly falls back to manual version input.
		reply(w, http.StatusOK, map[string]any{"kernel_type": kind, "releases": []KernelRelease{}, "error": err.Error()})
		return
	}
	kernelReleaseMu.Lock()
	kernelReleaseCache[kind] = kernelReleaseCacheEntry{items: items, fetchedAt: time.Now()}
	kernelReleaseMu.Unlock()
	reply(w, http.StatusOK, map[string]any{"kernel_type": kind, "releases": items})
}

var defaultKernelReleaseClient = notify.SafeHTTPClient()

func fetchKernelReleases(ctx context.Context, client *http.Client, repo, minVersion string) ([]KernelRelease, error) {
	return fetchKernelReleasesWithProxy(ctx, client, repo, minVersion, "")
}

func fetchKernelReleasesWithProxy(ctx context.Context, client *http.Client, repo, minVersion, githubProxy string) ([]KernelRelease, error) {
	if client == nil {
		client = defaultKernelReleaseClient
	}
	endpoint := "https://api.github.com/repos/" + repo + "/releases?per_page=30"
	doFetch := func(c context.Context, rawURL string) ([]KernelRelease, error) {
		req, err := http.NewRequestWithContext(c, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "OrbisHub-KernelReleases")
		req.Header.Set("Accept", "application/vnd.github+json")
		resp, err := client.Do(req)
		if err != nil {
			return nil, errors.New("could not reach GitHub API")
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("GitHub API returned HTTP %d", resp.StatusCode)
		}
		var raw []struct {
			TagName     string `json:"tag_name"`
			Name        string `json:"name"`
			PublishedAt string `json:"published_at"`
			Draft       bool   `json:"draft"`
			Prerelease  bool   `json:"prerelease"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&raw); err != nil {
			return nil, errors.New("invalid GitHub release response")
		}
		out := make([]KernelRelease, 0, 15)
		for _, r := range raw {
			if r.Draft || r.Prerelease || r.TagName == "" {
				continue
			}
			if minVersion != "" && updater.CompareVersions(r.TagName, minVersion) < 0 {
				continue
			}
			out = append(out, KernelRelease{
				Tag:         r.TagName,
				Name:        r.Name,
				PublishedAt: r.PublishedAt,
			})
			if len(out) >= 15 {
				break
			}
		}
		return out, nil
	}
	useProxy := githubProxy != "" && model.ValidGitHubProxy(githubProxy)
	directCtx := ctx
	if useProxy {
		var cancel context.CancelFunc
		directCtx, cancel = context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
	}
	items, err := doFetch(directCtx, endpoint)
	if err != nil && useProxy {
		return doFetch(ctx, strings.TrimRight(githubProxy, "/")+"/"+endpoint)
	}
	return items, err
}
