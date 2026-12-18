package hub_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/orbishub/orbishub/internal/crypto"
	"github.com/orbishub/orbishub/internal/kernel/spec"
	"github.com/orbishub/orbishub/internal/model"
)

func TestFleetBlueprintFailureIsLocalToNode(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	var good, bad model.Node
	f.request("POST", "/api/nodes", `{"name":"good","host":"good.test"}`, 201, &good)
	f.request("POST", "/api/nodes", `{"name":"bad","host":"bad.test"}`, 201, &bad)
	trigger := fmt.Sprintf(`CREATE TRIGGER fail_blueprint BEFORE INSERT ON inbounds WHEN NEW.node_id=%d AND NEW.protocol='vless' BEGIN SELECT RAISE(ABORT,'second write'); END`, bad.ID)
	if _, err := f.store.DB.Exec(trigger); err != nil {
		t.Fatal(err)
	}
	var response struct {
		Results []struct {
			NodeID  int64           `json:"node_id"`
			Created []model.Inbound `json:"created"`
			Error   string          `json:"error"`
		} `json:"results"`
	}
	f.request("POST", "/api/fleet/blueprints/apply", fmt.Sprintf(`{"blueprint_id":"residential_exit","node_ids":[%d,%d]}`, good.ID, bad.ID), 200, &response)
	if len(response.Results) != 2 {
		t.Fatal(response)
	}
	for _, row := range response.Results {
		want := 2
		if row.NodeID == bad.ID {
			want = 0
		}
		saved, err := f.store.ListInboundsByNode(row.NodeID)
		if err != nil || len(saved) != want || len(row.Created) != want || (row.Error != "") != (want == 0) {
			t.Fatalf("node %d committed %d rows, expected %d: %v %s", row.NodeID, len(saved), want, err, row.Error)
		}
	}
	if _, err := f.store.DB.Exec("DROP TRIGGER fail_blueprint"); err != nil {
		t.Fatal(err)
	}
	f.request("POST", fmt.Sprintf("/api/nodes/%d/blueprints/apply", bad.ID), `{"blueprint_id":"residential_exit"}`, 201, nil)
	saved, err := f.store.ListInboundsByNode(bad.ID)
	if err != nil || len(saved) != 2 || saved[0].Port == saved[1].Port {
		t.Fatal("retry failed", err)
	}
}

func TestInboundBlueprintsAndPortAllocation(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	var bps []map[string]any
	f.request("GET", "/api/blueprints", "", 200, &bps)
	if len(bps) < 4 {
		t.Fatalf("expected at least 4 blueprints, got %d", len(bps))
	}

	var node model.Node
	f.request("POST", "/api/nodes", `{"name":"Tokyo","host":"tokyo.example.com"}`, 201, &node)

	// Create a valid manual certificate matching node host to verify auto-matching too.
	certPEM, keyPEM, err := crypto.SelfSigned("tokyo.example.com", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	certBody, _ := json.Marshal(map[string]string{
		"name":     "tokyo-cert",
		"domain":   "tokyo.example.com",
		"provider": "manual",
		"cert_pem": string(certPEM),
		"key_pem":  string(keyPEM),
	})
	var cert model.Certificate
	f.request("POST", "/api/certificates", string(certBody), 201, &cert)

	// Apply reality_hy2 blueprint with port hopping.
	var applied struct {
		NodeID  int64           `json:"node_id"`
		SNI     string          `json:"reality_sni"`
		Created []model.Inbound `json:"created"`
	}
	f.request("POST", fmt.Sprintf("/api/nodes/%d/blueprints/apply", node.ID),
		`{"blueprint_id":"reality_hy2","reality_sni":"www.sony.jp","hy2_hop_ports":"20000-20999","hy2_obfs":true}`, 201, &applied)
	if len(applied.Created) != 2 || applied.SNI != "www.sony.jp" {
		t.Fatalf("unexpected blueprint apply result: %+v", applied)
	}
	// TCP 443 (VLESS Reality) and UDP 443 (Hysteria2) can coexist cleanly!
	if applied.Created[0].Port != 443 || applied.Created[1].Port != 443 {
		t.Fatalf("expected TCP 443 + UDP 443 coexistence, got %d and %d", applied.Created[0].Port, applied.Created[1].Port)
	}
	var hy2Cfg spec.InboundConfig
	_ = json.Unmarshal([]byte(applied.Created[1].ConfigJSON), &hy2Cfg)
	if hy2Cfg.Hy2HopPorts != "20000-20999" || hy2Cfg.Hy2ObfsPass == "" {
		t.Fatalf("unexpected hy2 config: %+v", hy2Cfg)
	}

	// An overlapping range rejects the entire plan before creating its TCP entry.
	f.request("POST", fmt.Sprintf("/api/nodes/%d/blueprints/apply", node.ID),
		`{"blueprint_id":"reality_hy2","name_prefix":"another","hy2_hop_ports":"20999-21100"}`, 400, nil)
	if saved, err := f.store.ListInboundsByNode(node.ID); err != nil || len(saved) != 2 {
		t.Fatalf("invalid blueprint changed inbounds: count=%d err=%v", len(saved), err)
	}

	// Applying residential_exit next must automatically avoid already-used TCP 443.
	var second struct {
		Created []model.Inbound `json:"created"`
	}
	f.request("POST", fmt.Sprintf("/api/nodes/%d/blueprints/apply", node.ID),
		`{"blueprint_id":"residential_exit"}`, 201, &second)
	if len(second.Created) != 2 {
		t.Fatalf("expected 2 inbounds, got %+v", second.Created)
	}
	if second.Created[1].Port == 443 {
		t.Fatalf("expected second Reality inbound to avoid occupied TCP 443, got %d", second.Created[1].Port)
	}

	// Fleet sync on offline node should report skipped cleanly.
	var fleetResp struct {
		Results []struct {
			NodeID int64  `json:"node_id"`
			Status string `json:"status"`
		} `json:"results"`
	}
	f.request("POST", "/api/fleet/kernels/sync", fmt.Sprintf(`{"node_ids":[%d]}`, node.ID), 200, &fleetResp)
	if len(fleetResp.Results) != 1 || fleetResp.Results[0].Status != "skipped" {
		t.Fatalf("unexpected fleet sync result: %+v", fleetResp)
	}

	// Fleet unlock probe on offline node should report skipped, and invalid via rejected.
	f.request("POST", "/api/fleet/unlock-probe", `{"via":"invalid"}`, 400, nil)
	f.request("POST", "/api/fleet/unlock-probe", fmt.Sprintf(`{"node_ids":[%d],"via":"direct"}`, node.ID), 200, &fleetResp)
	if len(fleetResp.Results) != 1 || fleetResp.Results[0].Status != "skipped" {
		t.Fatalf("unexpected fleet unlock probe result: %+v", fleetResp)
	}
}
