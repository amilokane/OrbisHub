package deploy

import (
	"os"
	"strings"
	"testing"
)

func TestInstallerMatchesQuickstart(t *testing.T) {
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(string(data), "\r\n", "\n")
	}
	_, script, found := strings.Cut(read("install.sh"), "docker-compose.quickstart.yml\" <<'EOF'\n")
	compose, _, end := strings.Cut(script, "\nEOF\n")
	if !found || !end || compose != strings.TrimSuffix(read("docker-compose.quickstart.yml"), "\n") {
		t.Fatal("install.sh and docker-compose.quickstart.yml must contain the same Compose configuration")
	}
}
