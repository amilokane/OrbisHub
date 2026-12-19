package hub_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
)

func TestRestoreRejectsInvalidExternalCredentials(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	var original model.ExternalNode
	f.request("POST", "/api/external-nodes", `{"raw_uri":"trojan://password@original.example:443#exit"}`, 201, &original)
	for _, tc := range []struct {
		name, config, uri string
		enabled           int64
	}{
		{"missing password", "{}", "", 1},
		{"disabled without password", "{}", "", 0},
		{"incompatible legacy URI", "{}", "vless://uuid@remote.example:443", 1},
		{"wrong field type", `{"password":true}`, "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			backup, err := f.store.ExportBackup(ctx)
			if err != nil {
				t.Fatal(err)
			}
			row := backup.Data.ExternalNodes[0]
			row["enabled"], row["config_json"], row["raw_uri"] = tc.enabled, tc.config, tc.uri
			if err := f.store.RestoreBackup(ctx, backup); !errors.Is(err, db.ErrInvalidBackup) {
				t.Fatalf("invalid external node returned %v", err)
			}
			body, err := json.Marshal(backup)
			if err != nil {
				t.Fatal(err)
			}
			var response struct{ Error string }
			testFixture := *f
			testFixture.t = t
			testFixture.request("POST", "/api/backup/restore", string(body), 400, &response)
			if !strings.Contains(response.Error, fmt.Sprintf("external_nodes row %d", original.ID)) {
				t.Fatalf("response did not identify the external node row: %s", response.Error)
			}
			after, err := f.store.GetExternalNode(original.ID)
			if err != nil || !reflect.DeepEqual(original, after) {
				t.Fatalf("rejected restore changed the live external node, err=%v", err)
			}
		})
	}
	// v5 records could carry the credentials only in the original share URI.
	legacy, err := f.store.ExportBackup(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	legacy.FormatRevision = 0
	legacy.SchemaVersion = 5
	legacy.Data.Sequences, legacy.Data.NodeRoutes = nil, nil
	delete(legacy.Counts, "node_routes")
	legacy.Data.ExternalNodes[0]["config_json"] = "{}"
	data, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	f.request("POST", "/api/backup/restore", string(data), 200, nil)
}
