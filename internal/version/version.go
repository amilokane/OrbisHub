package version

import (
	"os"
	"runtime/debug"
	"strings"
	"time"
)

// Release builds can override these via -ldflags -X.
var Version = "1.7.7"
var Commit string
var BuildTime string

func init() {
	var dirty bool
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				if Commit == "" {
					Commit = setting.Value
				}
			case "vcs.modified":
				dirty = setting.Value == "true"
			}
		}
		if Version == "" && info.Main.Version != "(devel)" {
			Version = info.Main.Version
		}
	}
	if Commit == "" {
		Commit = "unknown"
	}
	if BuildTime == "" {
		BuildTime = "unknown"
		if exe, err := os.Executable(); err == nil {
			if st, err := os.Stat(exe); err == nil {
				BuildTime = st.ModTime().UTC().Format(time.RFC3339)
			}
		}
	}
	if Version == "" {
		Version = "dev+" + Commit[:min(12, len(Commit))]
	}
	if dirty && !strings.Contains(Version, "dirty") {
		Version += "+dirty"
	}
}
