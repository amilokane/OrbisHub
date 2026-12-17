//go:build linux

package tuning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	p "github.com/orbishub/orbishub/internal/protocol"
	"golang.org/x/sys/unix"
)

const runtimeDirectorySync = true
const runDir = "/run/orbishub-tuning"
const dataDir = "/var/lib/orbishub-tuning"

// Serve is started by the optional privileged systemd service. The socket's
// group comes from the service's Group= setting, not from a network request.
func Serve(ctx context.Context, args []string) error {
	uninstall := len(args) == 1 && args[0] == "--restore-on-uninstall"
	if len(args) != 0 && !uninstall {
		return errors.New("usage: orbishub tuning-helper [--restore-on-uninstall]")
	}
	if os.Geteuid() != 0 {
		return errors.New("tuning helper requires the host system service")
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
		return fmt.Errorf("another tuning helper is active: %w", err)
	}
	e, err := openEngine(linuxHost{}, filepath.Join(dataDir, "state.json"))
	if err != nil {
		return err
	}
	restorePortHopBackend(ctx, e.state)
	if uninstall {
		if err := e.watchdog(ctx, true); err != nil {
			return err
		}
		for len(e.state.Installed) > 0 {
			if err := e.begin(ctx, p.TuningRequest{Action: "rollback", OperationID: fmt.Sprintf("uninstall-%d", time.Now().UnixNano())}); err != nil {
				return err
			}
		}
		if len(e.state.PortHops) > 0 {
			if err := e.syncPortHops(ctx, nil); err != nil {
				return err
			}
		}
		return nil
	}
	bootID, err := readText("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return err
	}
	if err = e.boot(ctx, bootID); err != nil {
		// External drift during pending recovery (e.g. an administrator replaced
		// the root qdisc) would otherwise crash-loop the helper forever and block
		// status/port-hopping queries. Stay online so status remains observable.
		if e.state.Pending != nil && e.state.Current != nil && strings.HasPrefix(e.state.Current.Message, "Recovery pending:") {
			log.Printf("tuning startup recovery deferred due to host drift: %v", err)
		} else {
			// systemd retries after devices and routes become available. Only
			// accept new operations once startup recovery and replay have finished.
			return fmt.Errorf("tuning startup recovery: %w", err)
		}
	}
	path := filepath.Join(runDir, "control.sock")
	if stat, err := os.Lstat(path); err == nil {
		if stat.Mode()&os.ModeSocket == 0 {
			return errors.New("tuning socket path already occupied")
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
	defer func() {
		stop()
		wg.Wait()
		if err := e.watchdog(context.Background(), true); err != nil {
			log.Printf("tuning shutdown recovery: %v", err)
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stopCtx.Done():
				l.Close()
				return
			case <-ticker.C:
				if err := e.watchdog(stopCtx, false); err != nil {
					log.Printf("tuning recovery: %v", err)
				}
			}
		}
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
				var req p.TuningRequest
				dec := json.NewDecoder(io.LimitReader(conn, 16384))
				dec.DisallowUnknownFields()
				if err := dec.Decode(&req); err != nil {
					_ = json.NewEncoder(conn).Encode(p.TuningReply{Error: "invalid tuning request"})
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
