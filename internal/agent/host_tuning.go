package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"runtime"
	"syscall"
	"time"

	"github.com/google/uuid"
	p "github.com/orbishub/orbishub/internal/protocol"
	"github.com/orbishub/orbishub/internal/tuning"
)

const (
	tuningSocket       = "/run/orbishub-tuning/control.sock"
	legacyTuningSocket = "/run/nodahub-tuning/control.sock"
)

// The helper owns its rollback timer independently of the Agent. Only a
// subsequent confirm from the Hub can commit a provisional change.
func handleHostTuning(parent context.Context, raw json.RawMessage, socket string) p.TuningReply {
	var req p.TuningRequest
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&req) != nil || d.Decode(new(any)) != io.EOF {
		return p.TuningReply{Error: "invalid tuning request"}
	}
	switch req.Action {
	case "status", "sync_port_hopping":
	case "preview":
		if req.Options == nil || !req.Options.Valid() {
			return p.TuningReply{Error: "invalid tuning options"}
		}
	case "upgrade":
		if req.Release == "" {
			return p.TuningReply{Error: "missing release"}
		}
	case "apply_plan":
		if _, err := uuid.Parse(req.PlanID); err != nil {
			return p.TuningReply{Error: "invalid plan ID"}
		}
		fallthrough
	case "archive", "apply", "rollback", "confirm", "cancel":
		if _, err := uuid.Parse(req.OperationID); err != nil {
			return p.TuningReply{Error: "invalid tuning operation ID"}
		}
	default:
		return p.TuningReply{Error: "unknown tuning action"}
	}
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	var conn net.Conn
	var dialErr error
	if runtime.GOOS == "linux" {
		conn, dialErr = (&net.Dialer{}).DialContext(ctx, "unix", socket)
		if conn == nil && socket == tuningSocket && errors.Is(dialErr, os.ErrNotExist) {
			conn, dialErr = (&net.Dialer{}).DialContext(ctx, "unix", legacyTuningSocket)
		}
	}
	if conn == nil {
		if req.Action == "status" {
			status := tuning.Inspect(ctx)
			status.Writable = false
			status.Docker = inContainer()
			switch {
			case errors.Is(dialErr, os.ErrPermission):
				status.Diagnostic = "socket_denied"
			case errors.Is(dialErr, syscall.ECONNREFUSED):
				status.Diagnostic = "socket_refused"
			case errors.Is(dialErr, os.ErrNotExist):
				status.Diagnostic = "socket_missing"
			case dialErr != nil:
				status.Diagnostic = "socket_unavailable"
			}
			return p.TuningReply{OK: true, Status: status}
		}
		return p.TuningReply{Error: "Linux host tuning helper unavailable"}
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return p.TuningReply{Error: "cannot set tuning deadline"}
	}
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return p.TuningReply{Error: "cannot contact tuning helper"}
	}
	var reply p.TuningReply
	if err := json.NewDecoder(io.LimitReader(conn, 64<<10)).Decode(&reply); err != nil {
		return p.TuningReply{Error: "invalid or incomplete tuning helper response"}
	}
	reply.Status.Docker = inContainer()
	return reply
}

func inContainer() bool {
	_, err := os.Stat("/.dockerenv")
	return err == nil || os.Getenv("ORBISHUB_CONTAINER") == "1"
}

// A helper is optional. If it owns persisted rules, wait for the empty
// snapshot to commit before confirming a node stop.
func clearHostPortHops(ctx context.Context) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	if _, err := os.Stat(tuningSocket); errors.Is(err, os.ErrNotExist) {
		if _, err := os.Stat(legacyTuningSocket); errors.Is(err, os.ErrNotExist) {
			for _, unit := range []string{"/etc/systemd/system/orbishub-tuning.service", "/etc/systemd/system/nodahub-tuning.service"} {
				if _, err := os.Stat(unit); err == nil {
					return errors.New("waiting for the host tuning helper to clear port hopping rules")
				}
			}
			return nil
		}
	}
	status := handleHostTuning(ctx, []byte(`{"action":"status"}`), tuningSocket)
	if !status.OK || status.Status.HelperVersion == "" {
		return errors.New("cannot confirm port hopping status")
	}
	if len(status.Status.PortHops) == 0 {
		return nil
	}
	reply := handleHostTuning(ctx, []byte(`{"action":"sync_port_hopping","port_hops":[]}`), tuningSocket)
	if !reply.OK {
		return errors.New("clear port hopping: " + reply.Error)
	}
	return nil
}
