package hub_test

import (
	"fmt"
	"github.com/orbishub/orbishub/internal/model"
	"testing"
)

func TestHostForecast(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	var node model.Node
	f.request("POST", "/api/nodes", `{"name":"forecast","enabled":true,"traffic_limit":1000}`, 201, &node)
	var fc model.TrafficForecast
	f.request("GET", fmt.Sprintf("/api/forecast?scope=node&id=%d", node.ID), "", 200, &fc)
	if fc.SufficientSamples || fc.DepletionRisk != "insufficient_samples" {
		t.Fatalf("expected insufficient_samples for brand-new node, got %+v", fc)
	}
}
