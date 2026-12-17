package db

import (
	"encoding/json"

	"github.com/orbishub/orbishub/internal/model"
)

const routeSchema = `
CREATE TABLE node_routes (
    node_id INTEGER PRIMARY KEY REFERENCES nodes(id) ON DELETE CASCADE,
    result_json TEXT NOT NULL,
    checked_at INTEGER NOT NULL
);
`

func (s *Store) GetNodeRoute(nodeID int64) (model.NodeRoute, error) {
	var route model.NodeRoute
	var raw []byte
	err := s.Reader().QueryRow(`SELECT result_json FROM node_routes WHERE node_id=?`, nodeID).Scan(&raw)
	if err == nil {
		err = json.Unmarshal(raw, &route)
	}
	return route, err
}

func (s *Store) SaveNodeRoute(nodeID int64, route model.NodeRoute) error {
	if route.Points == nil {
		route.Points = []model.RoutePoint{}
	}
	raw, err := json.Marshal(route)
	if err != nil {
		return err
	}
	_, err = s.DB.Exec(`INSERT INTO node_routes(node_id, result_json, checked_at) VALUES(?,?,?)
		ON CONFLICT(node_id) DO UPDATE SET result_json=excluded.result_json, checked_at=excluded.checked_at`,
		nodeID, string(raw), route.CheckedAt)
	return err
}

func (s *Store) ListNodeRoutes() (map[int64]model.NodeRoute, error) {
	rows, err := s.Reader().Query(`SELECT node_id, result_json FROM node_routes`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	routes := make(map[int64]model.NodeRoute)
	for rows.Next() {
		var id int64
		var raw []byte
		var route model.NodeRoute
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &route); err != nil {
			return nil, err
		}
		routes[id] = route
	}
	return routes, rows.Err()
}
