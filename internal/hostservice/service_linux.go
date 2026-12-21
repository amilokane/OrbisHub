//go:build linux

package hostservice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	p "github.com/orbishub/orbishub/internal/protocol"
	"golang.org/x/sys/unix"
)

const runtimeDirectorySync = true

// Serve is started by the optional privileged systemd service. The socket's
// group comes from the service's Group= setting, not from a network request.
func Serve(ctx context.Context, args []string, legacy bool) error {
	runDir, dataDir := "/run/orbishub-host", "/var/lib/orbishub-host"
	if legacy {
		// v1.6.8's update-node.sh replaces the binary before the service unit.
		// Use its existing paths until the administrator reruns the installer.
		runDir, dataDir = "/run/orbishub-tuning", "/var/lib/orbishub-tuning"
	}
	xtablesLockEnv = "XTABLES_LOCKFILE=" + filepath.Join(runDir, "xtables.lock")
	uninstall := len(args) == 1 && args[0] == "--clear-rules"
	migrate := len(args) == 1 && args[0] == "--migrate"
	if len(args) > 0 && !uninstall && !migrate {
		return errors.New("usage: orbishub host-helper [--migrate|--clear-rules]")
	}
	if os.Geteuid() != 0 {
		return errors.New("host helper requires the host system service")
	}
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return err
	}
	if err := os.MkdirAll(runDir, 0750); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(dataDir, "lock"), os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("another host helper is active: %w", err)
	}
	e, err := openEngine(linuxHost{}, filepath.Join(dataDir, "state.json"))
	if err != nil {
		return err
	}
	if migrate {
		return nil
	}
	restorePortHopBackend(ctx, e.state)
	if uninstall {
		if len(e.state.PortHops) == 0 {
			return nil
		}
		return e.syncPortHops(ctx, nil)
	}
	if err := e.restore(ctx); err != nil {
		return fmt.Errorf("restore port hopping: %w", err)
	}
	path := filepath.Join(runDir, "control.sock")
	if stat, err := os.Lstat(path); err == nil {
		if stat.Mode()&os.ModeSocket == 0 {
			return errors.New("host socket path already occupied")
		}
		if err = os.Remove(path); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return err
	}
	defer l.Close()
	if err = os.Chmod(path, 0660); err != nil {
		return err
	}
	var wg sync.WaitGroup
	stopCtx, stop := context.WithCancel(ctx)
	closeListener := context.AfterFunc(stopCtx, func() { l.Close() })
	defer func() {
		closeListener()
		stop()
		wg.Wait()
	}()
	// Limit request readers. No privileged input is accepted over TCP.
	slots := make(chan struct{}, 4)
	for {
		conn, err := l.AcceptUnix()
		if err != nil {
			if stopCtx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case slots <- struct{}{}:
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-slots; conn.Close() }()
				conn.SetDeadline(time.Now().Add(15 * time.Second))
				var req Request
				dec := json.NewDecoder(io.LimitReader(conn, 16384))
				dec.DisallowUnknownFields()
				if err := dec.Decode(&req); err != nil {
					_ = json.NewEncoder(conn).Encode(p.PortHopReply{Error: "invalid host request"})
					return
				}
				requestCtx, cancel := context.WithTimeout(stopCtx, 11*time.Second)
				defer cancel()
				_ = json.NewEncoder(conn).Encode(e.run(requestCtx, req))
			}()
		default:
			conn.Close()
		}
	}
}
