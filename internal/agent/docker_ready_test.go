package agent

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/orbishub/orbishub/deploy"
	"github.com/orbishub/orbishub/internal/protocol"
)

func TestDockerReadyTimestamp(t *testing.T) {
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh is required to run the Docker readiness helper")
	}
	if info, err := os.Stat("/run/orbishub-agent"); err == nil && info.IsDir() {
		t.Skip("avoid updating a live Agent's connected marker")
	}
	dir := t.TempDir()
	identity := protocol.IdentityConfirmPayload{NodeID: 123, EnrollmentID: 456, SessionID: uuid.NewString()}
	if !writeAgentReadyMarkers(dir, false, uuid.NewString(), identity) {
		t.Fatal("could not write Agent ready marker")
	}
	marker, err := os.ReadFile(filepath.Join(dir, "agent-ready.json"))
	if err != nil {
		t.Fatal(err)
	}
	var ready struct {
		ReadyAt int64 `json:"ready_at"`
	}
	if err := json.Unmarshal(marker, &ready); err != nil || ready.ReadyAt <= 0 {
		t.Fatalf("invalid ready marker: %s (%v)", marker, err)
	}
	start := strings.Index(deploy.DockerInstallScript, "wait_container_ready()")
	if start < 0 {
		t.Fatal("missing Docker readiness helper")
	}
	helper, _, _ := strings.Cut(deploy.DockerInstallScript[start:], "\n\n")
	helper = strings.ReplaceAll(helper, "/agent-data/agent-ready.json", "agent-ready.json")
	script := helper + "\nstart_ts=$1\nsleep() { exit 1; }\nwait_container_ready\n"
	for _, offset := range []int64{2, 3} {
		cmd := exec.CommandContext(t.Context(), shell, "-c", script, "sh", strconv.FormatInt(ready.ReadyAt+offset, 10))
		cmd.Dir = dir
		output, err := cmd.CombinedOutput()
		if (err == nil) != (offset == 2) {
			t.Fatalf("ready marker offset %d: %v, output %s, marker %s", offset, err, output, marker)
		}
	}
}
