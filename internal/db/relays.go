package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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

// Each entry can have only one active detour. An entry can have multiple exit
// edges (primary + backup inbound exits). Detect any directed cycle via 3-color DFS.
type detourGraph map[int64][]int64

func (g detourGraph) add(entry int64, exits ...int64) error {
	if _, exists := g[entry]; exists {
		return fmt.Errorf("%w: inbound %d already has an enabled server detour", ErrDetourGraph, entry)
	}
	var targets []int64
	for _, ex := range exits {
		if ex > 0 {
			targets = append(targets, ex)
		}
	}
	g[entry] = targets
	return nil
}

func (g detourGraph) validate() error {
	// 0 = unvisited, 1 = visiting (on current recursion stack), 2 = done
	state := make(map[int64]uint8, len(g))
	var dfs func(id int64) error
	dfs = func(id int64) error {
		state[id] = 1
		for _, next := range g[id] {
			switch state[next] {
			case 1:
				return fmt.Errorf("%w: cycle through inbound %d", ErrDetourGraph, next)
			case 0:
				if _, ok := g[next]; ok {
					if err := dfs(next); err != nil {
						return err
					}
				}
			}
		}
		state[id] = 2
		return nil
	}
	for start := range g {
		if state[start] == 0 {
			if err := dfs(start); err != nil {
				return err
			}
		}
	}
	return nil
}

func parseRelayBackupInboundIDs(extraRaw string) []int64 {
	if extraRaw == "" || extraRaw == "{}" {
		return nil
	}
	var ex relayExtra
	if json.Unmarshal([]byte(extraRaw), &ex) != nil || len(ex.BackupExits) == 0 {
		return nil
	}
	var ids []int64
	for _, b := range ex.BackupExits {
		if b.ExitType == "inbound" && b.ExitInboundID != nil && *b.ExitInboundID > 0 {
			ids = append(ids, *b.ExitInboundID)
		}
	}
	return ids
}

func validateStoredDetours(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT entry_inbound_id,COALESCE(exit_inbound_id,0),extra_json FROM relays WHERE enabled AND mode='server_detour'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	graph := detourGraph{}
	for rows.Next() {
		var entry, exit int64
		var extraRaw string
		if err := rows.Scan(&entry, &exit, &extraRaw); err != nil {
			return err
		}
		exits := make([]int64, 0, 1)
		if exit > 0 {
			exits = append(exits, exit)
		}
		exits = append(exits, parseRelayBackupInboundIDs(extraRaw)...)
		if err := graph.add(entry, exits...); err != nil {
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
	rows, err := s.Reader().Query(`SELECT `+relayCols+` FROM relays `+filter+` ORDER BY sort_order,id`, args...)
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

func relayInboundExitIDs(r model.Relay) []int64 {
	var ids []int64
	if r.ExitType == "inbound" && r.ExitInboundID != nil && *r.ExitInboundID > 0 {
		ids = append(ids, *r.ExitInboundID)
	}
	for _, b := range r.BackupExits {
		if b.ExitType == "inbound" && b.ExitInboundID != nil && *b.ExitInboundID > 0 {
			ids = append(ids, *b.ExitInboundID)
		}
	}
	return ids
}

func relayExternalExitIDs(r model.Relay) []int64 {
	var ids []int64
	if r.ExitType == "external" && r.ExitExternalID != nil && *r.ExitExternalID > 0 {
		ids = append(ids, *r.ExitExternalID)
	}
	for _, b := range r.BackupExits {
		if b.ExitType == "external" && b.ExitExternalID != nil && *b.ExitExternalID > 0 {
			ids = append(ids, *b.ExitExternalID)
		}
	}
	return ids
}

func (s *Store) inboundsByIDSet(ids map[int64]bool) ([]model.Inbound, error) {
	if len(ids) == 0 {
		return []model.Inbound{}, nil
	}
	idList := make([]int64, 0, len(ids))
	for id := range ids {
		if id > 0 {
			idList = append(idList, id)
		}
	}
	if len(idList) == 0 {
		return []model.Inbound{}, nil
	}
	slices.Sort(idList)
	seen := make(map[int64]model.Inbound, len(idList))
	const chunkSize = 400
	for start := 0; start < len(idList); start += chunkSize {
		end := min(start+chunkSize, len(idList))
		chunk := idList[start:end]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		marks := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		ins, err := s.listInbounds(`WHERE id IN (`+marks+`)`, args...)
		if err != nil {
			return nil, err
		}
		for _, in := range ins {
			seen[in.ID] = in
		}
	}
	out := make([]model.Inbound, 0, len(seen))
	for _, id := range idList {
		if in, ok := seen[id]; ok {
			out = append(out, in)
		}
	}
	return out, nil
}

// RelaySourceHosts returns configured source hosts for the entire destination
// node. Its source policy applies across both kernels on that node.
func (s *Store) RelaySourceHosts(destination int64) ([]string, error) {
	destRows, err := s.Reader().Query(`SELECT id FROM inbounds WHERE enabled AND node_id=?`, destination)
	if err != nil {
		return nil, err
	}
	destIDs := map[int64]bool{}
	for destRows.Next() {
		var id int64
		if err := destRows.Scan(&id); err != nil {
			destRows.Close()
			return nil, err
		}
		destIDs[id] = true
	}
	if err := destRows.Err(); err != nil {
		destRows.Close()
		return nil, err
	}
	destRows.Close()

	entryInboundIDs := map[int64]bool{}
	if len(destIDs) > 0 {
		relays, err := s.listRelays(`WHERE enabled`)
		if err != nil {
			return nil, err
		}
		for _, r := range relays {
			for _, exID := range relayInboundExitIDs(r) {
				if destIDs[exID] {
					entryInboundIDs[r.EntryInboundID] = true
					break
				}
			}
		}
	}

	var args []any
	cond := `json_extract(n.config,'$.node_role')='relay'`
	if len(entryInboundIDs) > 0 {
		idList := make([]int64, 0, len(entryInboundIDs))
		for id := range entryInboundIDs {
			idList = append(idList, id)
		}
		slices.Sort(idList)
		marks := strings.TrimSuffix(strings.Repeat("?,", len(idList)), ",")
		for _, id := range idList {
			args = append(args, id)
		}
		cond += ` OR n.id IN (SELECT node_id FROM inbounds WHERE enabled AND id IN (` + marks + `))`
	}
	rows, err := s.Reader().Query(`SELECT DISTINCT json_extract(n.config,'$.host') AS host
		FROM nodes n WHERE json_extract(n.config,'$.enabled') AND (`+cond+`)
		AND json_extract(n.config,'$.host') IS NOT NULL ORDER BY host`, args...)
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
	relays, err := s.listRelays(`WHERE enabled`)
	if err != nil {
		return nil, err
	}
	entryNodes := map[int64]int64{}
	if rows, err := s.Reader().Query(`SELECT id, node_id FROM inbounds`); err == nil {
		for rows.Next() {
			var iid, nid int64
			if rows.Scan(&iid, &nid) == nil {
				entryNodes[iid] = nid
			}
		}
		rows.Close()
	}
	destNodes := map[int64]bool{}
	for _, r := range relays {
		exits := relayInboundExitIDs(r)
		if len(exits) == 0 {
			continue
		}
		entryMatched := (nodeID > 0 && entryNodes[r.EntryInboundID] == nodeID) || (inboundID > 0 && r.EntryInboundID == inboundID)
		for _, exID := range exits {
			if entryMatched || (inboundID > 0 && exID == inboundID) {
				if dn := entryNodes[exID]; dn > 0 {
					destNodes[dn] = true
				}
			}
		}
	}
	if len(destNodes) == 0 {
		return []model.Inbound{}, nil
	}
	nodeList := make([]int64, 0, len(destNodes))
	for nid := range destNodes {
		nodeList = append(nodeList, nid)
	}
	slices.Sort(nodeList)
	args := make([]any, len(nodeList))
	for i, nid := range nodeList {
		args[i] = nid
	}
	marks := strings.TrimSuffix(strings.Repeat("?,", len(nodeList)), ",")
	return s.listInbounds(`WHERE enabled AND node_id IN (`+sourceFilteredNodes+`) AND node_id IN (`+marks+`)`, args...)
}

// Forced certificate deletion disables each inbound using that certificate.
// Revoke source grants derived from those entries or exits at the same time.
func (s *Store) CertificateSourceDependents(certID int64) ([]model.Inbound, error) {
	relays, err := s.listRelays(`WHERE enabled`)
	if err != nil {
		return nil, err
	}
	type inMeta struct {
		nodeID  int64
		certID  int64
		enabled bool
	}
	meta := map[int64]inMeta{}
	rows, err := s.Reader().Query(`SELECT id, node_id, COALESCE(cert_id,0), enabled FROM inbounds`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var m inMeta
		if err := rows.Scan(&id, &m.nodeID, &m.certID, &m.enabled); err != nil {
			rows.Close()
			return nil, err
		}
		meta[id] = m
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	destNodes := map[int64]bool{}
	entries := map[int64]bool{}
	for _, r := range relays {
		em, ok := meta[r.EntryInboundID]
		if !ok || !em.enabled {
			continue
		}
		for _, exID := range relayInboundExitIDs(r) {
			dm, dok := meta[exID]
			if !dok || !dm.enabled {
				continue
			}
			if dm.certID == certID && (r.Mode == "server_detour" || r.Mode == "port_forward") {
				entries[r.EntryInboundID] = true
			}
			if em.certID == certID || dm.certID == certID {
				destNodes[dm.nodeID] = true
			}
		}
	}
	if len(destNodes) > 0 {
		filtered, err := s.SourceFilteredInbounds()
		if err != nil {
			return nil, err
		}
		for _, in := range filtered {
			if destNodes[in.NodeID] {
				entries[in.ID] = true
			}
		}
	}
	return s.inboundsByIDSet(entries)
}

func (s *Store) DetoursUsingNodeExits(nodeID int64, kernelType string) ([]model.Relay, error) {
	exitRows, err := s.Reader().Query(`SELECT id FROM inbounds WHERE enabled AND node_id=? AND kernel_type=?`, nodeID, kernelType)
	if err != nil {
		return nil, err
	}
	exitSet := map[int64]bool{}
	for exitRows.Next() {
		var id int64
		if err := exitRows.Scan(&id); err != nil {
			exitRows.Close()
			return nil, err
		}
		exitSet[id] = true
	}
	if err := exitRows.Err(); err != nil {
		exitRows.Close()
		return nil, err
	}
	exitRows.Close()
	if len(exitSet) == 0 {
		return []model.Relay{}, nil
	}
	relays, err := s.listRelays(`WHERE enabled AND mode='server_detour' AND entry_inbound_id IN
		(SELECT i.id FROM inbounds i JOIN nodes n ON i.node_id=n.id WHERE i.enabled AND json_extract(n.config,'$.enabled'))`)
	if err != nil {
		return nil, err
	}
	out := make([]model.Relay, 0)
	for _, r := range relays {
		for _, exID := range relayInboundExitIDs(r) {
			if exitSet[exID] {
				out = append(out, r)
				break
			}
		}
	}
	return out, nil
}

func (s *Store) ListNodeDetours(nodeID int64, kernelType string) ([]model.Relay, error) {
	return s.listRelays(`WHERE mode='server_detour' AND enabled AND entry_inbound_id IN
		(SELECT id FROM inbounds WHERE enabled AND node_id=? AND kernel_type=?)`, nodeID, kernelType)
}

func (s *Store) EntryPortForwards(id int64) ([]model.Relay, error) {
	return s.listRelays(`WHERE mode='port_forward' AND enabled AND entry_inbound_id=?`, id)
}

func (s *Store) ListNodePortForwards(nodeID int64, kernelType string) ([]model.Relay, error) {
	return s.listRelays(`WHERE mode='port_forward' AND enabled AND entry_inbound_id IN
		(SELECT id FROM inbounds WHERE enabled AND node_id=? AND kernel_type=?)`, nodeID, kernelType)
}

func (s *Store) activeRuntimeRelays() ([]model.Relay, error) {
	return s.listRelays(`WHERE enabled AND mode IN ('server_detour','port_forward')`)
}

func (s *Store) DetourEntriesForExternal(id int64) ([]model.Inbound, error) {
	return s.DetourEntriesForExternals([]int64{id})
}

func (s *Store) DetourEntriesForExternals(ids []int64) ([]model.Inbound, error) {
	if len(ids) == 0 {
		return []model.Inbound{}, nil
	}
	want := make(map[int64]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	relays, err := s.activeRuntimeRelays()
	if err != nil {
		return nil, err
	}
	entryIDs := map[int64]bool{}
	for _, r := range relays {
		for _, extID := range relayExternalExitIDs(r) {
			if want[extID] {
				entryIDs[r.EntryInboundID] = true
				break
			}
		}
	}
	return s.inboundsByIDSet(entryIDs)
}

func (s *Store) DetourEntriesForAllExternals() ([]model.Inbound, error) {
	relays, err := s.activeRuntimeRelays()
	if err != nil {
		return nil, err
	}
	entryIDs := map[int64]bool{}
	for _, r := range relays {
		if len(relayExternalExitIDs(r)) > 0 {
			entryIDs[r.EntryInboundID] = true
		}
	}
	return s.inboundsByIDSet(entryIDs)
}

func (s *Store) DetourEntriesForSubscription(subID int64) ([]model.Inbound, error) {
	rows, err := s.Reader().Query(`SELECT id FROM external_nodes WHERE subscription_id=?`, subID)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	return s.DetourEntriesForExternals(ids)
}

func (s *Store) DetourEntriesForInbound(id int64) ([]model.Inbound, error) {
	relays, err := s.activeRuntimeRelays()
	if err != nil {
		return nil, err
	}
	entryIDs := map[int64]bool{}
	for _, r := range relays {
		if slices.Contains(relayInboundExitIDs(r), id) {
			entryIDs[r.EntryInboundID] = true
		}
	}
	return s.inboundsByIDSet(entryIDs)
}

func (s *Store) DetourEntriesForNode(id int64) ([]model.Inbound, error) {
	rows, err := s.Reader().Query(`SELECT id FROM inbounds WHERE node_id=?`, id)
	if err != nil {
		return nil, err
	}
	nodeInbounds := map[int64]bool{}
	for rows.Next() {
		var iid int64
		if err := rows.Scan(&iid); err != nil {
			rows.Close()
			return nil, err
		}
		nodeInbounds[iid] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if len(nodeInbounds) == 0 {
		return []model.Inbound{}, nil
	}
	relays, err := s.activeRuntimeRelays()
	if err != nil {
		return nil, err
	}
	entryIDs := map[int64]bool{}
	for _, r := range relays {
		for _, exID := range relayInboundExitIDs(r) {
			if nodeInbounds[exID] {
				entryIDs[r.EntryInboundID] = true
				break
			}
		}
	}
	return s.inboundsByIDSet(entryIDs)
}

func (s *Store) DetourExitsForEntry(id int64) ([]model.Inbound, error) {
	relays, err := s.listRelays(`WHERE enabled AND mode='server_detour' AND entry_inbound_id=?`, id)
	if err != nil {
		return nil, err
	}
	exitIDs := map[int64]bool{}
	for _, r := range relays {
		for _, exID := range relayInboundExitIDs(r) {
			exitIDs[exID] = true
		}
	}
	return s.inboundsByIDSet(exitIDs)
}

func (s *Store) DetourExitsForNode(id int64) ([]model.Inbound, error) {
	relays, err := s.listRelays(`WHERE enabled AND mode='server_detour' AND entry_inbound_id IN (SELECT id FROM inbounds WHERE node_id=?)`, id)
	if err != nil {
		return nil, err
	}
	exitIDs := map[int64]bool{}
	for _, r := range relays {
		for _, exID := range relayInboundExitIDs(r) {
			exitIDs[exID] = true
		}
	}
	return s.inboundsByIDSet(exitIDs)
}

func (s *Store) GetRelay(id int64) (model.Relay, error) {
	return scanRelay(s.Reader().QueryRow(`SELECT `+relayCols+` FROM relays WHERE id=?`, id))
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
	var resetGrants bool
	if create {
		r, err = scanRelay(tx.QueryRow(`INSERT INTO relays
		(name,mode,entry_inbound_id,exit_type,exit_inbound_id,exit_external_id,tags,enabled,sort_order,remark,extra_json,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?) RETURNING `+relayCols,
			r.Name, r.Mode, r.EntryInboundID, r.ExitType, r.ExitInboundID, r.ExitExternalID,
			encodeTags(r.Tags), r.Enabled, r.SortOrder, r.Remark, encodeRelayExtra(r), now, now))
	} else {
		prev, readErr := scanRelay(tx.QueryRow(`SELECT `+relayCols+` FROM relays WHERE id=?`, r.ID))
		if readErr != nil {
			return r, readErr
		}
		if prev.Enabled && prev.Mode == "server_detour" && prev.ExitExternalID != nil {
			resetGrants = !r.Enabled || r.Mode != prev.Mode || r.EntryInboundID != prev.EntryInboundID || !slices.Equal(relayExternalExitIDs(r), relayExternalExitIDs(prev))
		}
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
	if resetGrants {
		if err := prunePolicies(context.Background(), tx, nil, r.ID); err != nil {
			return r, err
		}
	}
	return r, tx.Commit()
}

func (s *Store) DeleteRelay(id int64) error {
	return s.deleteAndPruneUserPolicies(`DELETE FROM relays WHERE id=?`, id)
}
