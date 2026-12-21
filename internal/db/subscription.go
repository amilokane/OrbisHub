package db

import (
	"encoding/json"
	"github.com/orbishub/orbishub/internal/model"
)

// Subscription exports need node configuration and identity, without kernel
// telemetry or inbound counts. ExportAll applies the remaining access policy.
func (s *Store) SubscriptionNodes() ([]model.Node, error) {
	rows, err := s.Reader().Query(`SELECT ` + nodeSelectColumns + `,0 FROM nodes
		WHERE json_extract(config,'$.enabled')
		  AND EXISTS(SELECT 1 FROM inbounds WHERE node_id=nodes.id AND enabled)
		  AND NOT EXISTS(
			SELECT 1 FROM maintenance_windows mw
			WHERE mw.node_id = nodes.id
			  AND mw.exclude_from_sub = 1
			  AND mw.status IN ('active','scheduled')
			  AND mw.starts_at <= unixepoch()
			  AND (mw.ends_at = 0 OR mw.ends_at > unixepoch())
		  )
		ORDER BY id`)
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
	return s.listInbounds(`WHERE enabled AND NOT EXISTS (
		SELECT 1 FROM inbound_publish_states ps
		WHERE ps.inbound_id = inbounds.id AND ps.publish_status <> 'published'
	)`)
}

func (s *Store) SubscriptionRelays() ([]model.Relay, error) {
	return s.listRelays("WHERE enabled AND mode IN ('client_chain','port_forward')")
}

func (s *Store) SubscriptionExternalNodes(p model.AccessPolicy) ([]model.ExternalNode, error) {
	return s.subscriptionExternalNodesForPolicies([]model.AccessPolicy{p}, 0)
}

func (s *Store) SubscriptionExternalNodesForUser(u model.User, now int64) ([]model.ExternalNode, error) {
	sources := model.UserEntitlementSources(u, u.Memberships, now)
	policies := make([]model.AccessPolicy, 0, len(sources))
	for _, src := range sources {
		if src.Usable {
			policies = append(policies, src.Policy)
		}
	}
	nodes, err := s.subscriptionExternalNodesForPolicies(policies, u.ID)
	if err != nil {
		return nil, err
	}
	out := nodes[:0]
	for _, n := range nodes {
		for _, src := range sources {
			if model.SourceAllowsExternal(u, src, n) {
				out = append(out, n)
				break
			}
		}
	}
	return out, nil
}

func (s *Store) subscriptionExternalNodesForPolicies(policies []model.AccessPolicy, owner int64) ([]model.ExternalNode, error) {
	allowAll := false
	subIDs := make([]int64, 0)
	nodeIDs := make([]int64, 0)
	seenSub := make(map[int64]bool)
	seenNode := make(map[int64]bool)
	for _, p := range policies {
		nodeIDs = append(nodeIDs, p.SharedExternalIDs...)
		switch p.ExternalMode {
		case "all":
			allowAll = true
		case "subscriptions":
			for _, id := range p.ExternalSubIDs {
				if !seenSub[id] {
					seenSub[id] = true
					subIDs = append(subIDs, id)
				}
			}
			for _, id := range p.ExternalNodeIDs {
				if !seenNode[id] {
					seenNode[id] = true
					nodeIDs = append(nodeIDs, id)
				}
			}
		case "nodes":
			for _, id := range p.ExternalNodeIDs {
				if !seenNode[id] {
					seenNode[id] = true
					nodeIDs = append(nodeIDs, id)
				}
			}
		}
	}
	if owner == 0 && !allowAll && len(subIDs) == 0 && len(nodeIDs) == 0 {
		return nil, nil
	}
	query := `SELECT ` + externalNodeCols + `,COALESCE((SELECT name FROM external_subscriptions WHERE id=external_nodes.subscription_id),'') FROM external_nodes WHERE enabled AND NOT hidden`
	var args []any
	if !allowAll {
		var cond string
		if len(subIDs) > 0 {
			raw, err := json.Marshal(subIDs)
			if err != nil {
				return nil, err
			}
			cond = "subscription_id IN (SELECT value FROM json_each(?))"
			args = append(args, string(raw))
		}
		if len(nodeIDs) > 0 {
			raw, err := json.Marshal(nodeIDs)
			if err != nil {
				return nil, err
			}
			if cond != "" {
				cond += " OR "
			}
			cond += "id IN (SELECT value FROM json_each(?))"
			args = append(args, string(raw))
		}
		if owner > 0 {
			if cond != "" {
				cond += " OR "
			}
			cond += "owner_id=?"
			args = append(args, owner)
		}
		query += " AND (" + cond + ")"
	}
	rows, err := s.Reader().Query(query+" ORDER BY favorite DESC,sort_order,id", args...)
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
