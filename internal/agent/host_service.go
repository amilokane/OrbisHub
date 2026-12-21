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
	"time"

	"github.com/orbishub/orbishub/internal/hostservice"
	p "github.com/orbishub/orbishub/internal/protocol"
)

var hostServices = []string{"orbishub-host", "orbishub-tuning", "nodahub-tuning"}

func legacyHostService() bool {
	for _, name := range hostServices[1:] {
		if _, err := os.Stat("/run/" + name + "/control.sock"); err == nil {
			return true
		}
		if _, err := os.Stat("/etc/systemd/system/" + name + ".service"); err == nil {
			return true
		}
	}
	return false
}

func handlePortHops(ctx context.Context, raw json.RawMessage) p.PortHopReply {
	var req p.PortHopRequest
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&req) != nil || d.Decode(new(any)) != io.EOF || req.Action != "status" && req.Action != "sync_port_hopping" {
		return p.PortHopReply{Error: "invalid port hopping request"}
	}
	return contactHost(ctx, hostservice.Request{PortHopRequest: req})
}

func requestHostUpgrade(ctx context.Context, release string) p.PortHopReply {
	return contactHost(ctx, hostservice.Request{PortHopRequest: p.PortHopRequest{Action: "upgrade"}, Release: release})
}

func contactHost(parent context.Context, req hostservice.Request) p.PortHopReply {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	var conn net.Conn
	var err error
	if runtime.GOOS == "linux" {
		for _, name := range hostServices {
			conn, err = (&net.Dialer{}).DialContext(ctx, "unix", "/run/"+name+"/control.sock")
			if !errors.Is(err, os.ErrNotExist) {
				break
			}
		}
	}
	if conn == nil {
		if req.Action == "status" && errors.Is(err, os.ErrNotExist) && !hostServiceExpected() {
			return p.PortHopReply{OK: true, Status: p.PortHopStatus{Unmanaged: true}}
		}
		return p.PortHopReply{Error: "host service unavailable"}
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return p.PortHopReply{Error: "cannot set host request deadline"}
	}
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return p.PortHopReply{Error: "cannot contact host service"}
	}
	var reply p.PortHopReply
	if err := json.NewDecoder(io.LimitReader(conn, 64<<10)).Decode(&reply); err != nil {
		return p.PortHopReply{Error: "invalid or incomplete host service response"}
	}
	return reply
}

func inContainer() bool {
	_, err := os.Stat("/.dockerenv")
	return err == nil || os.Getenv("ORBISHUB_CONTAINER") == "1"
}

func hostServiceExpected() bool {
	if os.Getenv("ORBISHUB_HOST_GID") != "" || os.Getenv("ORBISHUB_TUNING_GID") != "" {
		return true
	}
	for _, name := range hostServices {
		if _, err := os.Stat("/etc/systemd/system/" + name + ".service"); !errors.Is(err, os.ErrNotExist) {
			return true
		}
	}
	return false
}

// A helper is optional. If it owns persisted rules, wait for the empty
// snapshot to commit before confirming a node stop.
func clearHostPortHops(ctx context.Context) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	status := contactHost(ctx, hostservice.Request{PortHopRequest: p.PortHopRequest{Action: "status"}})
	if !status.OK {
		return errors.New("cannot confirm port hopping status")
	}
	if status.Status.Unmanaged {
		return nil
	}
	if status.Status.HelperVersion == "" {
		return errors.New("waiting for host service to clear port hopping rules")
	}
	if len(status.Status.PortHops) == 0 {
		return nil
	}
	reply := contactHost(ctx, hostservice.Request{PortHopRequest: p.PortHopRequest{Action: "sync_port_hopping"}})
	if !reply.OK || reply.Status.HelperVersion == "" || len(reply.Status.PortHops) > 0 {
		return errors.New("clear port hopping: " + reply.Error)
	}
	return nil
}
