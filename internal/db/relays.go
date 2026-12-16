package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

const relayCols = `id,name,mode,entry_inbound_id,exit_type,exit_inbound_id,exit_external_id,tags,enabled,sort_order,remark,created_at,updated_at,extra_json`

type relayExtra struct {
	ListenPort       int                  `json:"listen_port,omitempty"`
	BackupExits      []model.RelayExitRef `json:"backup_exits,omitempty"`
	FailoverStrategy string               `json:"failover_strategy,omitempty"`
}

func encodeRelayExtra(r model.Relay) string {
	if r.ListenPort == 0 && len(r.BackupExits) == 0 && r.FailoverStrategy == "" {
		return "{}"
	}
	b, err := json.Marshal(relayExtra{
		ListenPort:       r.ListenPort,
		BackupExits:      r.BackupExits,
		FailoverStrategy: r.FailoverStrategy,
	})
	if err != nil {
		return "{}"
	}
	return string(b)
}

// Detach an enabled server detour before the normal FK cascade. A missing
// exit is a persistent reject rule, including when its entire node is deleted.
const preserveDetours = `
CREATE TRIGGER IF NOT EXISTS preserve_inbound_detour BEFORE DELETE ON inbounds BEGIN
	UPDATE relays SET exit_inbound_id=NULL WHERE mode='server_detour' AND enabled AND exit_inbound_id=OLD.id;
END;
CREATE TRIGGER IF NOT EXISTS preserve_external_detour BEFORE DELETE ON external_nodes BEGIN
	UPDATE relays SET exit_external_id=NULL WHERE mode='server_detour' AND enabled AND exit_external_id=OLD.id;
END;`

var ErrDetourGraph = errors.New("invalid server detour graph")

// Zero is a terminal edge (external or missing exit). Each entry can have
// only one active detour. Walk each path once, including disconnected paths.
type detourGraph map[int64]int64

func (g detourGraph) add(entry, exit int64) error {
	if _, exists := g[entry]; exists {
		return fmt.Errorf("%w: inbound %d already has an enabled server detour", ErrDetourGraph, entry)
	}
	g[entry] = exit
	return nil
}

func (g detourGraph) validate() error {
	// A mark records the traversal that first visited the entry.
	visited := make(map[int64]int64, len(g))
	for start := range g {
		for id := start; id != 0; id = g[id] {
			if mark := visited[id]; mark != 0 {
				if mark == start {
					return fmt.Errorf("%w: cycle through inbound %d", ErrDetourGraph, id)
				}
				break
			}
			visited[id] = start
		}
	}
	return nil
}

func validateStoredDetours(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT entry_inbound_id,COALESCE(exit_inbound_id,0) FROM relays WHERE enabled AND mode='server_detour'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	graph := detourGraph{}
	for rows.Next() {
		var entry, exit int64
		if err := rows.Scan(&entry, &exit); err != nil {
			return err
		}
		if err := graph.add(entry, exit); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return graph.validate()
}

func scanRelay(row interface{ Scan(...any) error }) (model.Relay, error) {
	var r model.Relay
	var tags, extraRaw string
	err := row.Scan(&r.ID, &r.Name, &r.Mode, &r.EntryInboundID, &r.ExitType, &r.ExitInboundID,
		&r.ExitExternalID, &tags, &r.Enabled, &r.SortOrder, &r.Remark, &r.CreatedAt, &r.UpdatedAt, &extraRaw)
	if err == nil {
		err = json.Unmarshal([]byte(tags), &r.Tags)
	}
	if err == nil && extraRaw != "" && extraRaw != "{}" {
		var ex relayExtra
		if json.Unmarshal([]byte(extraRaw), &ex) == nil {
			r.ListenPort = ex.ListenPort
			r.BackupExits = ex.BackupExits
			r.FailoverStrategy = ex.FailoverStrategy
		}
	}
	return r, err
}

func (s *Store) listRelays(filter string, args ...any) ([]model.Relay, error) {
	rows, err := s.DB.Query(`SELECT `+relayCols+` FROM relays `+filter+` ORDER BY sort_order,id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Relay{}
	for rows.Next() {
		r, err := scanRelay(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) ListRelays() ([]model.Relay, error) { return s.listRelays("") }

// RelaySourceHosts returns configured source hosts for the entire destination
// node. Its source policy applies across both kernels on that node.
func (s *Store) RelaySourceHosts(destination int64) ([]string, error) {
	rows, err := s.DB.Query(`SELECT DISTINCT json_extract(n.config,'$.host') AS host
		FROM nodes n WHERE json_extract(n.config,'$.enabled') AND
		(json_extract(n.config,'$.node_role')='relay' OR n.id IN (
			SELECT entry.node_id FROM relays r
			JOIN inbounds entry ON entry.id=r.entry_inbound_id
			JOIN inbounds dest ON dest.id=r.exit_inbound_id
			WHERE r.enabled AND r.exit_type='inbound' AND entry.enabled AND dest.enabled AND dest.node_id=?
		)) AND json_extract(n.config,'$.host') IS NOT NULL ORDER BY host`, destination)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var hosts []string
	for rows.Next() {
		var host string
		if err := rows.Scan(&host); err != nil {
			return nil, err
		}
		hosts = append(hosts, host)
	}
	return hosts, rows.Err()
}

const sourceFilteredNodes = `SELECT id FROM nodes WHERE json_extract(config,'$.routing.block_cn_inbound')
	OR json_extract(config,'$.routing.relay_whitelist_only')`

func (s *Store) SourceFilteredInbounds() ([]model.Inbound, error) {
	return s.listInbounds("WHERE enabled AND node_id IN (" + sourceFilteredNodes + ")")
}

// Find all affected kernels before an entry or exit is edited or cascaded away.
// The node-wide allowlist also applies to other inbounds on each destination.
func (s *Store) SourceDependents(nodeID, inboundID int64) ([]model.Inbound, error) {
	return s.listInbounds(`WHERE enabled AND node_id IN (`+sourceFilteredNodes+`) AND node_id IN (
		SELECT dest.node_id FROM relays r
		JOIN inbounds entry ON entry.id=r.entry_inbound_id
		JOIN inbounds dest ON dest.id=r.exit_inbound_id
		WHERE r.enabled AND r.exit_type='inbound' AND (entry.node_id=? OR entry.id=? OR dest.id=?))`,
		nodeID, inboundID, inboundID)
}

// Forced certificate deletion disables each inbound using that certificate.
// Revoke source grants derived from those entries or exits at the same time.
func (s *Store) CertificateSourceDependents(certID int64) ([]model.Inbound, error) {
	return s.listInbounds(`WHERE enabled AND node_id IN (`+sourceFilteredNodes+`) AND node_id IN (
		SELECT dest.node_id FROM relays r
		JOIN inbounds entry ON entry.id=r.entry_inbound_id
		JOIN inbounds dest ON dest.id=r.exit_inbound_id
		WHERE r.enabled AND r.exit_type='inbound' AND entry.enabled AND dest.enabled
		AND (entry.cert_id=? OR dest.cert_id=?))`, certID, certID)
}

func (s *Store) DetoursUsingNodeExits(nodeID int64, kernelType string) ([]model.Relay, error) {
	return s.listRelays(`WHERE enabled AND mode='server_detour' AND entry_inbound_id IN
		(SELECT i.id FROM inbounds i JOIN nodes n ON i.node_id=n.id WHERE i.enabled AND json_extract(n.config,'$.enabled'))
		AND exit_inbound_id IN
		(SELECT id FROM inbounds WHERE enabled AND node_id=? AND kernel_type=?)`, nodeID, kernelType)
}

func (s *Store) ListNodeDetours(nodeID int64, kernelType string) ([]model.Relay, error) {
	return s.listRelays(`WHERE mode='server_detour' AND enabled AND entry_inbound_id IN
		(SELECT id FROM inbounds WHERE enabled AND node_id=? AND kernel_type=?)`, nodeID, kernelType)
}

func (s *Store) ListNodePortForwards(nodeID int64, kernelType string) ([]model.Relay, error) {
	return s.listRelays(`WHERE mode='port_forward' AND enabled AND entry_inbound_id IN
		(SELECT id FROM inbounds WHERE node_id=? AND kernel_type=?)`, nodeID, kernelType)
}

func (s *Store) DetourEntriesForExternal(id int64) ([]model.Inbound, error) {
	return s.listInbounds(`WHERE id IN (SELECT entry_inbound_id FROM relays
		WHERE enabled AND mode='server_detour' AND exit_type='external' AND exit_external_id=?)`, id)
}

func (s *Store) DetourEntriesForExternals(ids []int64) ([]model.Inbound, error) {
	if len(ids) == 0 {
		return []model.Inbound{}, nil
	}
	seen := make(map[int64]model.Inbound)
	const chunkSize = 400
	for start := 0; start < len(ids); start += chunkSize {
		end := start + chunkSize
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[start:end]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		marks := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		ins, err := s.listInbounds(`WHERE id IN (SELECT entry_inbound_id FROM relays
			WHERE enabled AND mode='server_detour' AND exit_type='external' AND exit_external_id IN (`+marks+`))`, args...)
		if err != nil {
			return nil, err
		}
		for _, in := range ins {
			seen[in.ID] = in
		}
	}
	out := make([]model.Inbound, 0, len(seen))
	for _, in := range seen {
		out = append(out, in)
	}
	return out, nil
}

func (s *Store) DetourEntriesForAllExternals() ([]model.Inbound, error) {
	return s.listInbounds(`WHERE id IN (SELECT entry_inbound_id FROM relays
		WHERE enabled AND mode='server_detour' AND exit_type='external' AND exit_external_id IS NOT NULL)`)
}

func (s *Store) DetourEntriesForSubscription(subID int64) ([]model.Inbound, error) {
	return s.listInbounds(`WHERE id IN (SELECT entry_inbound_id FROM relays
		WHERE enabled AND mode='server_detour' AND exit_type='external' AND exit_external_id IN
		(SELECT id FROM external_nodes WHERE subscription_id=?))`, subID)
}

func (s *Store) DetourEntriesForInbound(id int64) ([]model.Inbound, error) {
	return s.listInbounds(`WHERE id IN (SELECT entry_inbound_id FROM relays
		WHERE enabled AND mode='server_detour' AND exit_inbound_id=?)`, id)
}

func (s *Store) DetourEntriesForNode(id int64) ([]model.Inbound, error) {
	return s.listInbounds(`WHERE id IN (SELECT entry_inbound_id FROM relays
		WHERE enabled AND mode='server_detour' AND exit_inbound_id IN
		(SELECT id FROM inbounds WHERE node_id=?))`, id)
}

func (s *Store) DetourExitsForEntry(id int64) ([]model.Inbound, error) {
	return s.listInbounds(`WHERE id IN (SELECT exit_inbound_id FROM relays WHERE
		enabled AND mode='server_detour' AND entry_inbound_id=?)`, id)
}

func (s *Store) DetourExitsForNode(id int64) ([]model.Inbound, error) {
	return s.listInbounds(`WHERE id IN (SELECT exit_inbound_id FROM relays WHERE
		enabled AND mode='server_detour' AND entry_inbound_id IN (SELECT id FROM inbounds WHERE node_id=?))`, id)
}

func (s *Store) GetRelay(id int64) (model.Relay, error) {
	return scanRelay(s.DB.QueryRow(`SELECT `+relayCols+` FROM relays WHERE id=?`, id))
}

func (s *Store) CreateRelay(r model.Relay) (model.Relay, error) {
	return s.saveRelay(r, true)
}

func (s *Store) UpdateRelay(r model.Relay) error {
	_, err := s.saveRelay(r, false)
	return err
}

func (s *Store) saveRelay(r model.Relay, create bool) (model.Relay, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return r, err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	if create {
		r, err = scanRelay(tx.QueryRow(`INSERT INTO relays
		(name,mode,entry_inbound_id,exit_type,exit_inbound_id,exit_external_id,tags,enabled,sort_order,remark,extra_json,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?) RETURNING `+relayCols,
			r.Name, r.Mode, r.EntryInboundID, r.ExitType, r.ExitInboundID, r.ExitExternalID,
			encodeTags(r.Tags), r.Enabled, r.SortOrder, r.Remark, encodeRelayExtra(r), now, now))
	} else {
		err = affected(tx.Exec(`UPDATE relays SET name=?,mode=?,entry_inbound_id=?,exit_type=?,exit_inbound_id=?,
		exit_external_id=?,tags=?,enabled=?,sort_order=?,remark=?,extra_json=?,updated_at=? WHERE id=?`,
			r.Name, r.Mode, r.EntryInboundID, r.ExitType, r.ExitInboundID, r.ExitExternalID,
			encodeTags(r.Tags), r.Enabled, r.SortOrder, r.Remark, encodeRelayExtra(r), now, r.ID))
	}
	if err != nil {
		return r, err
	}
	if r.Enabled && r.Mode == "server_detour" {
		if err := validateStoredDetours(tx); err != nil {
			return r, err
		}
	}
	return r, tx.Commit()
}

func (s *Store) DeleteRelay(id int64) error {
	return affected(s.DB.Exec(`DELETE FROM relays WHERE id=?`, id))
}
