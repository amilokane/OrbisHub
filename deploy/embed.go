package deploy

import (
	_ "embed"
	"strings"
)

//go:embed install-agent.sh
var agentScript string

//go:embed update-node.sh
var updateScript string

//go:embed install-agent-docker.sh
var DockerInstallScript string

// Serve one self-contained installer, including when piped to bash.
var AgentInstallScript = strings.NewReplacer(
	"bundled=false # INSTALLER_MODE", "bundled=true",
	"# INSERT_TUNING_INSTALLER", TuningInstallScript,
	"# INSERT_NODE_UPDATER", updateScript,
).Replace(agentScript)

//go:embed install-tuning.sh
var TuningInstallScript string
