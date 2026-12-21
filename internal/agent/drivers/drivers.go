package drivers

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

type KernelDriver interface {
	BinaryName() string
	Version(context.Context, string) (string, error)
	Validate(context.Context, string, string) error
	RunArgs(string) []string
	DownloadSpec(version, os, arch string) (string, error)
}
type Native struct{ Kind string }

var Singbox = Native{"singbox"}
var Xray = Native{"xray"}

func (d Native) BinaryName() string {
	n := "xray"
	if d.Kind == "singbox" {
		n = "sing-box"
	}
	if runtime.GOOS == "windows" {
		n += ".exe"
	}
	return n
}
func (d Native) Version(ctx context.Context, bin string) (string, error) {
	b, e := exec.CommandContext(ctx, bin, "version").Output()
	if e != nil {
		return "", e
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
	return strings.TrimSpace(line), nil
}
func (d Native) Validate(ctx context.Context, bin, cfg string) error {
	args := []string{"check", "-c", cfg}
	if d.Kind == "xray" {
		args = []string{"run", "-test", "-config", cfg}
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cfgDir := filepath.Dir(cfg)
	cmd.Dir = cfgDir
	if d.Kind == "xray" {
		// Xray resolves relative certificate paths via XRAY_LOCATION_CERT (falling back
		// to executable dir, NOT cmd.Dir). Point cert location at cfgDir while keeping
		// geoip/geosite assets in the binary directory (R8).
		cmd.Env = append(os.Environ(),
			"XRAY_LOCATION_CERT="+cfgDir,
			"XRAY_LOCATION_ASSET="+filepath.Dir(bin),
		)
	}
	b, e := cmd.CombinedOutput()
	if e != nil {
		return fmt.Errorf("preflight: %w: %.4096s", e, b)
	}
	return nil
}
func (d Native) RunArgs(cfg string) []string {
	if d.Kind == "xray" {
		return []string{"run", "-config", cfg}
	}
	return []string{"run", "-c", cfg}
}

var versionRE = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+(?:[-.][A-Za-z0-9.-]+)?$`)

func (d Native) DownloadSpec(v, os, arch string) (string, error) {
	if !versionRE.MatchString(v) {
		return "", errors.New("invalid release version")
	}
	v = strings.TrimPrefix(v, "v")
	repo := "SagerNet/sing-box"
	ext := ".tar.gz"
	if os == "windows" {
		ext = ".zip"
	}
	asset := fmt.Sprintf("sing-box-%s-%s-%s%s", v, os, arch, ext)
	if d.Kind == "xray" {
		repo = "XTLS/Xray-core"
		a := map[string]string{"amd64": "64", "arm64": "arm64-v8a", "386": "32"}[arch]
		if a == "" {
			return "", errors.New("unsupported architecture")
		}
		if os == "darwin" {
			os = "macos"
		}
		asset = "Xray-" + os + "-" + a + ".zip"
	}
	return "https://github.com/" + repo + "/releases/download/v" + v + "/" + asset, nil
}
