package db

import (
	"encoding/json"
	"github.com/orbishub/orbishub/internal/model"
)

// Subscription exports need node configuration and identity, without kernel
// telemetry or inbound counts. ExportAll applies the remaining access policy.
func (s *Store) SubscriptionNodes() ([]model.Node, error) {
	rows, err := s.Reader().Query(`SELECT ` + nodeColumns + `,0 FROM nodes WHERE json_extract(config,'$.enabled') AND EXISTS(SELECT 1 FROM inbounds WHERE node_id=nodes.id AND enabled) ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var nodes []model.Node
	for rows.Next() {
		n, err := scanNode(rows)
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, n)
	}
	return nodes, rows.Err()
}

func (s *Store) SubscriptionInbounds() ([]model.Inbound, error) {
	return s.listInbounds("WHERE enabled")
}

func (s *Store) SubscriptionRelays() ([]model.Relay, error) {
	return s.listRelays("WHERE enabled AND mode IN ('client_chain','port_forward')")
}

func (s *Store) SubscriptionExternalNodes(p model.AccessPolicy) ([]model.ExternalNode, error) {
	query := `SELECT ` + externalNodeCols + `,COALESCE((SELECT name FROM external_subscriptions WHERE id=external_nodes.subscription_id),'') FROM external_nodes WHERE enabled`
	var args []any
	switch p.ExternalMode {
	case "all":
	case "subscriptions":
		if len(p.ExternalSubIDs) == 0 {
			return nil, nil
		}
		ids, err := json.Marshal(p.ExternalSubIDs)
		if err != nil {
			return nil, err
		}
		query += " AND subscription_id IN (SELECT value FROM json_each(?))"
		args = append(args, string(ids))
	default:
		return nil, nil
	}
	rows, err := s.Reader().Query(query+" ORDER BY sort_order,id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var nodes []model.ExternalNode
	for rows.Next() {
		n, err := scanExternalNodeFields(rows, true)
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, n)
	}
	return nodes, rows.Err()
}
