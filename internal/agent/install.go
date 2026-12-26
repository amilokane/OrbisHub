package agent

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const maxArchive = 256 << 20

func safeEntry(name string) bool {
	return !strings.ContainsAny(name, "\\:") && !strings.HasPrefix(name, "/") && !strings.Contains("/"+name+"/", "/../")
}
func copyBinary(w io.Writer, r io.Reader) error {
	n, e := io.Copy(w, io.LimitReader(r, maxArchive+1))
	if e == nil && (n == 0 || n > maxArchive) {
		return errors.New("invalid binary size")
	}
	return e
}

// Extract only the expected executable to a caller-owned file, never archive paths.
func extractBinary(ctx context.Context, archive string, zipped bool, name string, w io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	found := false
	take := func(entry string, regular bool, open func() (io.ReadCloser, error)) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !safeEntry(entry) {
			return errors.New("unsafe archive path")
		}
		if path.Base(entry) != name {
			return nil
		}
		if !regular || found {
			return errors.New("invalid archive executable")
		}
		found = true
		r, e := open()
		if e != nil {
			return e
		}
		defer r.Close()
		return copyBinary(w, r)
	}
	if zipped {
		z, e := zip.OpenReader(archive)
		if e != nil {
			return e
		}
		defer z.Close()
		defer context.AfterFunc(ctx, func() { z.Close() })()
		for _, f := range z.File {
			if e = take(f.Name, f.Mode().IsRegular(), f.Open); e != nil {
				return e
			}
		}
	} else {
		f, e := os.Open(archive)
		if e != nil {
			return e
		}
		defer f.Close()
		defer context.AfterFunc(ctx, func() { f.Close() })()
		gz, e := gzip.NewReader(f)
		if e != nil {
			return e
		}
		defer gz.Close()
		tr := tar.NewReader(io.LimitReader(gz, 2*maxArchive))
		for {
			h, e := tr.Next()
			if e == io.EOF {
				break
			}
			if e != nil {
				return e
			}
			if e = take(h.Name, h.Typeflag == tar.TypeReg, func() (io.ReadCloser, error) { return io.NopCloser(tr), nil }); e != nil {
				return e
			}
		}
	}
	if !found {
		return errors.New("missing kernel executable")
	}
	return nil
}

var safeDownloadClient = newSafeDownloadClient()

func newSafeDownloadClient() *http.Client {
	dialer := &net.Dialer{
		Timeout:   15 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(network, address string, c syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			addr, err := netip.ParseAddr(host)
			if err != nil || model.IsBlockedPublicAddr(addr) {
				return errors.New("blocked non-public download destination")
			}
			return nil
		},
	}
	return &http.Client{
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           dialer.DialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          8,
			IdleConnTimeout:       60 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			if req.URL.Scheme != "https" {
				return errors.New("refused non-HTTPS download redirect")
			}
			return nil
		},
	}
}

func downloadWithAuth(ctx context.Context, client *http.Client, address, bearerToken string) (io.ReadCloser, string, error) {
	req, e := http.NewRequestWithContext(ctx, "GET", address, nil)
	if e != nil {
		return nil, "", e
	}
	req.Header.Set("User-Agent", "OrbisHub-Agent")
	if strings.TrimSpace(bearerToken) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(bearerToken))
	}
	resp, e := client.Do(req)
	if e != nil {
		return nil, "", e
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		return nil, "", fmt.Errorf("release download: %s", resp.Status)
	}
	return resp.Body, strings.TrimSpace(resp.Header.Get("X-Asset-SHA256")), nil
}

func download(ctx context.Context, client *http.Client, address string) (io.ReadCloser, error) {
	body, _, err := downloadWithAuth(ctx, client, address, "")
	return body, err
}

type githubRelease struct {
	Tag    string `json:"tag_name"`
	Assets []struct {
		URL    string `json:"browser_download_url"`
		Digest string `json:"digest"`
	} `json:"assets"`
}

func fetchRelease(ctx context.Context, client *http.Client, address string) (githubRelease, error) {
	var release githubRelease
	r, err := download(ctx, client, address)
	if err != nil {
		return release, err
	}
	defer r.Close()
	err = json.NewDecoder(io.LimitReader(r, 8<<20)).Decode(&release)
	return release, err
}

func (s *MultiKernelSupervisor) InstallKernel(parent context.Context, v p.InstallKernelPayload) error {
	return s.installKernel(parent, v, safeDownloadClient)
}

func (s *MultiKernelSupervisor) installKernel(parent context.Context, v p.InstallKernelPayload, client *http.Client) error {
	k := s.kernels[v.KernelType]
	repo := map[string]string{"singbox": "SagerNet/sing-box", "xray": "XTLS/Xray-core"}[v.KernelType]
	if k == nil || repo == "" || v.ReleaseRepo != "" && repo != v.ReleaseRepo {
		return errors.New("unknown official release")
	}
	ctx, cancel := context.WithTimeout(parent, 110*time.Second)
	defer cancel()
	prefix := ""
	if v.GitHubProxy != "" {
		if !model.ValidGitHubProxy(v.GitHubProxy) {
			return errors.New("invalid GitHub proxy")
		}
		prefix = strings.TrimRight(v.GitHubProxy, "/") + "/"
	}
	digest := v.SHA256
	if digest != "" && !model.ValidSHA256(digest) {
		return errors.New("SHA256 must contain 64 hexadecimal digits")
	}

	// Optional Hub verified asset cache path (Batch G): try Hub cache first when
	// strategy is "hub" or "auto" and HubAssetURL + trusted SHA256 are provided.
	if strings.TrimSpace(v.HubAssetURL) != "" && v.DownloadStrategy != "official" {
		hubClient := client
		if hubClient == safeDownloadClient {
			hubClient = &http.Client{Timeout: 110 * time.Second}
		}
		if err := s.installFromHubCache(ctx, k, v, digest, hubClient); err == nil {
			return nil
		} else if ctx.Err() != nil {
			return ctx.Err()
		} else if v.DownloadStrategy == "hub" {
			return fmt.Errorf("hub asset cache download failed: %w", err)
		}
	}
	releaseURL := "https://api.github.com/repos/" + repo + "/releases/"
	var release githubRelease
	var err error
	latest := v.Version == "latest" || v.Version == ""
	if latest || digest == "" {
		address := releaseURL + "tags/v" + url.PathEscape(strings.TrimPrefix(v.Version, "v"))
		if latest {
			address = releaseURL + "latest"
		}
		if latest && digest != "" && prefix != "" {
			release, err = fetchRelease(ctx, client, prefix+address)
		} else {
			metaCtx := ctx
			if prefix != "" {
				var metaCancel context.CancelFunc
				metaCtx, metaCancel = context.WithTimeout(ctx, 6*time.Second)
				defer metaCancel()
			}
			release, err = fetchRelease(metaCtx, client, address)
			if err != nil && prefix != "" && ctx.Err() == nil {
				release, err = fetchRelease(ctx, client, prefix+address)
			}
		}
		if err != nil {
			return fmt.Errorf("could not read GitHub release metadata: check network access or provide a version and SHA256: %w", err)
		}
		if latest {
			v.Version = release.Tag
		}
	}
	asset, e := k.driver.DownloadSpec(v.Version, runtime.GOOS, runtime.GOARCH)
	if e != nil {
		return e
	}
	if digest == "" {
		for _, a := range release.Assets {
			if a.URL == asset {
				if hash, ok := strings.CutPrefix(a.Digest, "sha256:"); ok && model.ValidSHA256(hash) {
					digest = hash
				}
				break
			}
		}
		if digest == "" {
			return errors.New("no official SHA256 for this release archive; supply its SHA256 to install")
		}
	}
	dir := filepath.Dir(k.bin)
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	stage, e := os.MkdirTemp(dir, "install-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(stage)
	archive := filepath.Join(stage, "archive")
	r, e := download(ctx, client, prefix+asset)
	if e != nil {
		return e
	}
	defer r.Close()
	f, e := os.Create(archive)
	if e != nil {
		return e
	}
	h := sha256.New()
	e = copyBinary(io.MultiWriter(f, h), r)
	e = errors.Join(e, f.Close())
	if e != nil {
		return e
	}
	if !strings.EqualFold(fmt.Sprintf("%x", h.Sum(nil)), digest) {
		return errors.New("archive sha256 mismatch")
	}
	bin := filepath.Join(stage, k.driver.BinaryName())
	f, e = os.OpenFile(bin, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if e != nil {
		return e
	}
	e = extractBinary(ctx, archive, strings.HasSuffix(asset, ".zip"), k.driver.BinaryName(), f)
	e = errors.Join(e, f.Close())
	if e != nil {
		return e
	}
	return k.installBinary(ctx, bin, s.Observe)
}

func (s *MultiKernelSupervisor) installFromHubCache(ctx context.Context, k *managed, v p.InstallKernelPayload, expectedDigest string, client *http.Client) error {
	if !model.ValidSHA256(expectedDigest) {
		return errors.New("hub asset cache install requires trusted SHA256")
	}
	r, headerDigest, err := downloadWithAuth(ctx, client, strings.TrimSpace(v.HubAssetURL), v.AssetAuthToken)
	if err != nil {
		return err
	}
	defer r.Close()
	if headerDigest != "" && !strings.EqualFold(headerDigest, expectedDigest) {
		return errors.New("hub asset sha256 header mismatch")
	}
	dir := filepath.Dir(k.bin)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(dir, "install-hub-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	archive := filepath.Join(stage, "archive")
	f, err := os.Create(archive)
	if err != nil {
		return err
	}
	h := sha256.New()
	err = copyBinary(io.MultiWriter(f, h), r)
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	if !strings.EqualFold(fmt.Sprintf("%x", h.Sum(nil)), expectedDigest) {
		return errors.New("hub asset sha256 mismatch")
	}
	bin := filepath.Join(stage, k.driver.BinaryName())
	f, err = os.OpenFile(bin, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return err
	}
	zipped := v.KernelType == "xray" || strings.HasSuffix(strings.ToLower(v.HubAssetURL), ".zip")
	err = extractBinary(ctx, archive, zipped, k.driver.BinaryName(), f)
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	return k.installBinary(ctx, bin, s.Observe)
}

func (k *managed) installBinary(ctx context.Context, bin string, observe time.Duration) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	ver, err := k.driver.Version(ctx, bin)
	if err != nil {
		return err
	}
	k.opMu.Lock()
	defer k.opMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err = os.Stat(k.config())
	hasCfg := err == nil
	var candidate string
	stage := filepath.Dir(bin)
	oldConfig := filepath.Join(stage, "old-config.json")
	if hasCfg {
		candidate, err = k.stageStatsMigration(ver)
		if err != nil {
			return err
		}
		validate := k.config()
		if candidate != "" {
			defer os.Remove(candidate)
			validate = candidate
			if err := os.Link(k.config(), oldConfig); err != nil {
				return err
			}
		}
		if err := k.driver.Validate(ctx, bin, validate); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	backup := filepath.Join(stage, "old")
	_, err = os.Stat(k.bin)
	had := err == nil
	if had {
		if err := os.Link(k.bin, backup); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	k.stop()
	var binaryChanged, configChanged bool
	defer func() {
		if err == nil {
			return
		}
		k.stop()
		var restoreErr error
		if binaryChanged {
			if had {
				restoreErr = os.Rename(backup, k.bin)
			} else {
				restoreErr = os.Remove(k.bin)
			}
		}
		if configChanged {
			restoreErr = errors.Join(restoreErr, os.Rename(oldConfig, k.config()))
		}
		if restoreErr == nil && had && hasCfg {
			restoreErr = k.start()
		}
		err = errors.Join(err, restoreErr)
	}()
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = os.Rename(bin, k.bin); err != nil {
		return err
	}
	binaryChanged = true
	if candidate != "" {
		if err = os.Rename(candidate, k.config()); err != nil {
			return err
		}
		configChanged = true
	}
	if hasCfg {
		if err = k.launch(ctx, observe); err != nil {
			return err
		}
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if k.state.Version != ver {
		k.state.ConfigHash = ""
	}
	k.state.Version = ver
	k.state.Installed = true
	k.state.LastError = ""
	return nil
}
