package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"

	"github.com/orbishub/orbishub/internal/model"
)

func (s *Store) deleteAndPruneUserPolicies(query string, id int64) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := affected(tx.Exec(query, id)); err != nil {
		return err
	}
	if err := pruneUserPolicies(context.Background(), tx); err != nil {
		return err
	}
	return tx.Commit()
}

func policyTargetIDs(ctx context.Context, tx *sql.Tx, query string) (map[int64]bool, error) {
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make(map[int64]bool)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids[id] = true
	}
	return ids, rows.Err()
}

// Run after all cascades or restored rows are in place in the same transaction.
func pruneUserPolicies(ctx context.Context, tx *sql.Tx) error {
	nodes, err := policyTargetIDs(ctx, tx, "SELECT id FROM nodes")
	if err != nil {
		return err
	}
	inbounds, err := policyTargetIDs(ctx, tx, "SELECT id FROM inbounds")
	if err != nil {
		return err
	}
	extSubs, err := policyTargetIDs(ctx, tx, "SELECT id FROM external_subscriptions")
	if err != nil {
		return err
	}
	missingNode := func(id int64) bool { return !nodes[id] }
	missingInbound := func(id int64) bool { return !inbounds[id] }
	missingExtSub := func(id int64) bool { return !extSubs[id] }
	pruneTable := func(table string) error {
		rows, err := tx.QueryContext(ctx, "SELECT id,policy_json FROM "+table)
		if err != nil {
			return err
		}
		defer rows.Close()
		updates := make(map[int64]string)
		for rows.Next() {
			var id int64
			var raw []byte
			var p model.AccessPolicy
			if err := rows.Scan(&id, &raw); err != nil {
				return err
			}
			if err := json.Unmarshal(raw, &p); err != nil {
				return err
			}
			nodeCount, inboundCount := len(p.NodeIDs), len(p.InboundIDs)
			denied := len(p.DenyNodes) + len(p.DenyInbounds)
			extSubCount := len(p.ExternalSubIDs)
			p.NodeIDs = slices.DeleteFunc(p.NodeIDs, missingNode)
			p.InboundIDs = slices.DeleteFunc(p.InboundIDs, missingInbound)
			p.DenyNodes = slices.DeleteFunc(p.DenyNodes, missingNode)
			p.DenyInbounds = slices.DeleteFunc(p.DenyInbounds, missingInbound)
			p.ExternalSubIDs = slices.DeleteFunc(p.ExternalSubIDs, missingExtSub)
			if nodeCount == len(p.NodeIDs) && inboundCount == len(p.InboundIDs) && denied == len(p.DenyNodes)+len(p.DenyInbounds) && extSubCount == len(p.ExternalSubIDs) {
				continue
			}
			if nodeCount > 0 && len(p.NodeIDs) == 0 {
				p.RequireNodeID = true
			}
			if inboundCount > 0 && len(p.InboundIDs) == 0 {
				p.RequireInboundID = true
			}
			raw, err := json.Marshal(p)
			if err != nil {
				return err
			}
			updates[id] = string(raw)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for id, policy := range updates {
			if _, err := tx.ExecContext(ctx, "UPDATE "+table+" SET policy_json=? WHERE id=?", policy, id); err != nil {
				return err
			}
		}
		return nil
	}
	if err := pruneTable("users"); err != nil {
		return err
	}
	return pruneTable("policy_groups")
}
