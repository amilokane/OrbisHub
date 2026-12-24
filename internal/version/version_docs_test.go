package version

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestReadmeVersionMatchesSourceOfTruth(t *testing.T) {
	baseVersion := strings.SplitN(Version, "+", 2)[0]
	if baseVersion == "" {
		t.Fatal("Version must not be empty")
	}
	readmePath := filepath.Join("..", "..", "README.md")
	raw, err := os.ReadFile(readmePath)
	if err != nil {
		t.Fatalf("read README.md: %v", err)
	}
	text := string(raw)

	wantBadge := "version-" + baseVersion + "-"
	if !strings.Contains(text, wantBadge) {
		t.Fatalf("README.md version badge does not match Version (%s); expected substring %q", baseVersion, wantBadge)
	}

	re := regexp.MustCompile(`--version\s+v([0-9]+\.[0-9]+\.[0-9]+)`)
	matches := re.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		t.Fatal("README.md missing --version example")
	}
	for _, m := range matches {
		if m[1] != baseVersion {
			t.Fatalf("README.md --version example v%s drifts from version.Version %s", m[1], baseVersion)
		}
	}

	// Verify deploy/install.sh and CI release workflow use matching release asset names.
	installRaw, err := os.ReadFile(filepath.Join("..", "..", "deploy", "install.sh"))
	if err != nil {
		t.Fatalf("read deploy/install.sh: %v", err)
	}
	ciRaw, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatalf("read .github/workflows/ci.yml: %v", err)
	}
	if !strings.Contains(string(installRaw), `orbishub-linux-$arch`) || !strings.Contains(string(ciRaw), `orbishub-linux-${ARCH}`) {
		t.Fatal("install.sh and ci.yml release asset names diverged")
	}
}
