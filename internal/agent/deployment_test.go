package agent

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func deploymentScript(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "deploy", name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(raw), "\r\n", "\n")
}

func TestManagedSystemdShutdown(t *testing.T) {
	script := deploymentScript(t, "install-agent.sh")
	_, unit, ok := strings.Cut(script, `cat > "$unit" <<UNIT`)
	if !ok {
		t.Fatal("missing systemd unit")
	}
	unit, _, _ = strings.Cut(unit, "\nUNIT\n")
	for _, required := range []string{"KillMode=mixed", "TimeoutStopSec=30s", "RuntimeDirectory=orbishub-agent", "ExecStart=$managed agent"} {
		if !strings.Contains(unit, "\n"+required+"\n") {
			t.Fatal("missing", required)
		}
	}
	if strings.Contains(script, "service_target=") || !strings.Contains(script, `rm -f -- "$unit" "$conf" "$target" "$symlink"`) {
		t.Fatal("legacy path must be uninstall-only")
	}
}

func TestManagedRollbackChecksRestoration(t *testing.T) {
	shell, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("requires bash")
	}
	script := deploymentScript(t, "update-node.sh")
	_, functions, found := strings.Cut(script, "release=unknown\n")
	functions, _, end := strings.Cut(functions, "# Serialize with install-agent.sh")
	if !found || !end {
		t.Fatal("missing rollback functions")
	}
	functions = strings.ReplaceAll(functions, `[[ -S /run/orbishub-host/control.sock ]]`, `[[ $scenario != socket ]]`)
	setup := `
set -euo pipefail
scenario=$1
backup=backup
helper=./helper
agent=./agent
ready=./ready
result=result
request=request
release=v2.0.0
stage=
mkdir backup
touch backup/pending
echo 1.0.0 > ready
echo old > backup/helper
printf '#!/bin/sh\necho 1.0.0\n' > backup/agent
if [[ $scenario == missing ]]; then rm backup/agent; fi
sleep() { :; }
systemctl() {
  if [[ $scenario == host && $* == 'restart orbishub-host.service' ]]; then return 1; fi
  if [[ $scenario == agent && $* == 'restart orbishub-agent.service' ]]; then return 1; fi
  if [[ $scenario == inactive && $* == 'is-active --quiet orbishub-agent.service' ]]; then return 1; fi
  if [[ $* == 'restart orbishub-agent.service' && $scenario != stale ]]; then echo 1.0.0 > ready; fi
  return 0
}
`
	for _, scenario := range []string{"success", "missing", "host", "agent", "inactive", "socket", "stale"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			command := exec.CommandContext(t.Context(), shell, "-c", setup+functions+"\ntrap finish EXIT\nexit 7\n", "bash", scenario)
			command.Dir = dir
			output, err := command.CombinedOutput()
			if err == nil || command.ProcessState.ExitCode() != 7 {
				t.Fatalf("%v: %s", err, output)
			}
			result, err := os.ReadFile(filepath.Join(dir, "result"))
			if err != nil {
				t.Fatal(err, string(output))
			}
			_, markerErr := os.Stat(filepath.Join(dir, "backup", "pending"))
			if scenario == "success" {
				if string(result) != "rolled_back v2.0.0\n" || !errors.Is(markerErr, os.ErrNotExist) {
					t.Fatal(string(result), markerErr, string(output))
				}
			} else if string(result) != "rollback_failed v2.0.0\n" || markerErr != nil {
				t.Fatal(string(result), markerErr, string(output))
			}
		})
	}
}
