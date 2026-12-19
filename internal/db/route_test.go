package db

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/orbishub/orbishub/internal/model"
)

func TestNodeRouteStorage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "routes.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	node, err := s.CreateNode(model.Node{Name: "edge"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetNodeRoute(node.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing route: %v", err)
	}
	route := model.NodeRoute{CheckedAt: 123, Points: []model.RoutePoint{{
		Name: "ct", Route: "电信 CN2 GIA", Family: "IPv4", Reached: true,
		Hops: []model.RouteHop{{TTL: 1, IP: "59.43.1.2", RttMs: 2.5, Net: "CN2"}},
		IPv6: &model.RoutePoint{Name: "ct", Family: "IPv6", Error: "timeout"},
	}}}
	if err := s.SaveNodeRoute(node.ID, model.NodeRoute{}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveNodeRoute(node.ID, route); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.GetNodeRoute(node.ID)
	if err != nil || !reflect.DeepEqual(got, route) {
		t.Fatalf("reopened route = %+v, err = %v", got, err)
	}
	routes, err := s.ListNodeRoutes()
	if err != nil || !reflect.DeepEqual(routes, map[int64]model.NodeRoute{node.ID: route}) {
		t.Fatalf("list routes = %+v, err = %v", routes, err)
	}
	var checkedAt int64
	if err := s.DB.QueryRow(`SELECT checked_at FROM node_routes WHERE node_id=?`, node.ID).Scan(&checkedAt); err != nil || checkedAt != route.CheckedAt {
		t.Fatalf("checked_at = %d, err = %v", checkedAt, err)
	}
	if err := s.SetNodeLatencyTargets(node.ID, &model.NodeLatencyTargets{Points: []string{}}, &model.NodeLatency{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetNodeRoute(node.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("route after clearing targets: %v", err)
	}
	if err := s.SaveNodeRoute(node.ID, route); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteNode(node.ID); err != nil {
		t.Fatal(err)
	}
	routes, err = s.ListNodeRoutes()
	if err != nil || len(routes) != 0 {
		t.Fatalf("after node deletion: %+v, %v", routes, err)
	}
}

func TestRouteBackupCompatibility(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "nodes.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	node, err := s.CreateNode(model.Node{Name: "edge"})
	if err != nil {
		t.Fatal(err)
	}
	route := model.NodeRoute{CheckedAt: 123, Points: []model.RoutePoint{{Name: "cu", Route: "联通 4837"}}}
	if err := s.SaveNodeRoute(node.ID, route); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	b, err := s.ExportBackup(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Data.NodeRoutes) != 1 || b.Counts["node_routes"] != 1 {
		t.Fatalf("exported routes = %v, counts = %v", b.Data.NodeRoutes, b.Counts)
	}
	if err := s.SetNodeLatencyTargets(node.ID, nil, &model.NodeLatency{}); err != nil {
		t.Fatal(err)
	}
	if err := s.RestoreBackup(ctx, b); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetNodeRoute(node.ID)
	if err != nil || !reflect.DeepEqual(got, route) {
		t.Fatalf("restored route = %+v, err = %v", got, err)
	}
	b.FormatRevision = 0
	b.SchemaVersion = 6
	if err := s.RestoreBackup(ctx, b); err != nil {
		t.Fatalf("restore v6 backup: %v", err)
	}
	b.Data.NodeRoutes[0]["result_json"] = "broken"
	if err := s.RestoreBackup(ctx, b); !errors.Is(err, ErrInvalidBackup) {
		t.Fatalf("malformed route: %v", err)
	}
	b.FormatRevision = 0
	b.SchemaVersion = 5
	b.Data.NodeRoutes = nil
	delete(b.Counts, "node_routes")
	if err := s.RestoreBackup(ctx, b); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetNodeRoute(node.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("route after restoring v5 backup: %v", err)
	}
}
