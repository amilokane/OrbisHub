package db

import (
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

const inCols = `id,node_id,kernel_type,name,protocol,listen,port,share_host,share_port,cert_id,config_json,enabled,sort_order,created_at,updated_at`

func inboundScanTargets(i *model.Inbound) []any {
	return []any{&i.ID, &i.NodeID, &i.KernelType, &i.Name, &i.Protocol, &i.Listen, &i.Port,
		&i.ShareHost, &i.SharePort, &i.CertID, &i.ConfigJSON, &i.Enabled, &i.SortOrder, &i.CreatedAt, &i.UpdatedAt}
}
func (s *Store) listInbounds(filter string, args ...any) ([]model.Inbound, error) {
	return queryInbounds(s.Reader(), filter, args...)
}
func queryInbounds(q interface {
	Query(string, ...any) (*sql.Rows, error)
}, filter string, args ...any) ([]model.Inbound, error) {
	// Read the revision and the config in one SQLite snapshot. A concurrent
	// edit must never attach its new revision to an older rendered config.
	rows, e := q.Query(`SELECT `+inCols+`, COALESCE(ps.publish_status,''), COALESCE(ps.isolated,0),
		COALESCE(ps.deployment_id,0), COALESCE(ps.last_error,''), COALESCE(ps.desired_revision,1)
		FROM inbounds LEFT JOIN (
			SELECT inbound_id,publish_status,isolated,deployment_id,last_error,desired_revision FROM inbound_publish_states
		) ps ON ps.inbound_id=inbounds.id `+filter+` ORDER BY sort_order,id`, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []model.Inbound{}
	for rows.Next() {
		var v model.Inbound
		targets := append(inboundScanTargets(&v), &v.PublishStatus, &v.Isolated, &v.DeploymentID, &v.DeployError, &v.DesiredRevision)
		if e := rows.Scan(targets...); e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}
	// A scoped external exit requires a dedicated grant, including when used as a backup.
	restricted, err := q.Query(`SELECT r.entry_inbound_id,r.id,COALESCE(e.subscription_id,0),
		MAX(e.enabled AND e.scope='shared' AND e.owner_id>0)=0
		FROM relays r JOIN external_nodes e ON e.id=r.exit_external_id OR e.id IN (
			SELECT json_extract(value,'$.exit_external_id') FROM json_each(r.extra_json,'$.backup_exits'))
		WHERE r.enabled AND r.mode='server_detour' AND e.scope<>'' GROUP BY r.id`)
	if err != nil {
		return nil, err
	}
	defer restricted.Close()
	type restriction struct {
		relay, source int64
		unavailable   bool
	}
	byID := map[int64]restriction{}
	for restricted.Next() {
		var id int64
		var v restriction
		if err := restricted.Scan(&id, &v.relay, &v.source, &v.unavailable); err != nil {
			return nil, err
		}
		byID[id] = v
	}
	for i := range out {
		v := byID[out[i].ID]
		out[i].RestrictedRelayID = v.relay
		out[i].RestrictedSourceID = v.source
		out[i].RestrictedUnavailable = v.unavailable
	}
	if err := restricted.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
func (s *Store) ListAllInbounds() ([]model.Inbound, error) { return s.listInbounds("") }
func (s *Store) ListInboundsByNode(id int64) ([]model.Inbound, error) {
	return s.listInbounds("WHERE node_id=?", id)
}
func (s *Store) GetInbound(id int64) (model.Inbound, error) {
	rows, err := s.listInbounds("WHERE id=?", id)
	if err != nil {
		return model.Inbound{}, err
	}
	if len(rows) == 0 {
		return model.Inbound{}, sql.ErrNoRows
	}
	return rows[0], nil
}
func (s *Store) CreateInbound(i model.Inbound) (model.Inbound, error) {
	result, err := s.CreateInbounds([]model.Inbound{i})
	if err != nil {
		return i, err
	}
	return result[0], nil
}

// CreateInboundWithPendingPublishState commits an inbound and its initial
// publication gate in one transaction.
func (s *Store) CreateInboundWithPendingPublishState(i model.Inbound) (model.Inbound, error) {
	created, err := s.CreateInboundsWithPendingPublishState([]model.Inbound{i})
	if err != nil {
		return i, err
	}
	return created[0], nil
}

// CreateInbounds commits the planned inbounds for one node together.
func (s *Store) CreateInbounds(planned []model.Inbound) ([]model.Inbound, error) {
	if len(planned) == 0 {
		return []model.Inbound{}, nil
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	created, err := createInboundsTx(tx, planned)
	if err != nil {
		return nil, err
	}
	return created, tx.Commit()
}

// CreateInboundsWithPendingPublishState commits planned inbounds and pending
// publication states together so an interrupted follow-up deployment cannot
// expose an inbound before its runtime configuration is confirmed.
func (s *Store) CreateInboundsWithPendingPublishState(planned []model.Inbound) ([]model.Inbound, error) {
	if len(planned) == 0 {
		return []model.Inbound{}, nil
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	created, err := createInboundsTx(tx, planned)
	if err != nil {
		return nil, err
	}
	for _, inbound := range created {
		if !inbound.Enabled {
			continue
		}
		if err := upsertInboundPublishState(tx, model.InboundPublishState{
			InboundID: inbound.ID, NodeID: inbound.NodeID, KernelType: inbound.KernelType,
			PublishStatus: model.PublishStatusPending,
		}); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return created, nil
}
func createInboundsTx(tx *sql.Tx, planned []model.Inbound) ([]model.Inbound, error) {
	created := make([]model.Inbound, 0, len(planned))
	now := time.Now().UTC()
	for _, i := range planned {
		row := tx.QueryRow(`INSERT INTO inbounds(node_id,kernel_type,name,protocol,listen,port,share_host,share_port,cert_id,config_json,enabled,sort_order,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?) RETURNING `+inCols, i.NodeID, i.KernelType, i.Name, i.Protocol, i.Listen, i.Port, i.ShareHost, i.SharePort, i.CertID, i.ConfigJSON, i.Enabled, i.SortOrder, now, now)
		var item model.Inbound
		if err := row.Scan(inboundScanTargets(&item)...); err != nil {
			return nil, err
		}
		created = append(created, item)
	}

	return created, nil
}
func (s *Store) UpdateInbound(i model.Inbound) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var oldCertID sql.NullInt64
	_ = tx.QueryRow(`SELECT cert_id FROM inbounds WHERE id=? AND node_id=?`, i.ID, i.NodeID).Scan(&oldCertID)
	if err := updateInbound(tx, i); err != nil {
		return err
	}
	nowUnix := time.Now().Unix()
	if _, err := tx.Exec(`UPDATE inbound_publish_states
		SET desired_revision=desired_revision+1, expected_hash='', updated_at=?
		WHERE inbound_id=?`, nowUnix, i.ID); err != nil {
		return err
	}
	if oldCertID.Valid && oldCertID.Int64 > 0 {
		if err := recomputeCertificateSyncStateTx(tx, oldCertID.Int64, nowUnix); err != nil {
			return err
		}
	}
	if i.CertID != nil && *i.CertID > 0 && (!oldCertID.Valid || oldCertID.Int64 != *i.CertID) {
		if err := recomputeCertificateSyncStateTx(tx, *i.CertID, nowUnix); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// UpdateInboundWithPendingPublishState commits the inbound edit and pending
// publication state together, bumping desired_revision so stale in-flight
// acknowledgements cannot mark this newer edit as published.
func (s *Store) UpdateInboundWithPendingPublishState(i model.Inbound, certFingerprint string) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var oldCertID sql.NullInt64
	_ = tx.QueryRow(`SELECT cert_id FROM inbounds WHERE id=? AND node_id=?`, i.ID, i.NodeID).Scan(&oldCertID)
	if err := updateInbound(tx, i); err != nil {
		return err
	}
	nowUnix := time.Now().Unix()
	if err := bumpInboundPublishStatePendingTx(tx, model.InboundPublishState{
		InboundID: i.ID, NodeID: i.NodeID, KernelType: i.KernelType,
		PublishStatus: model.PublishStatusPending, UpdatedAt: nowUnix,
	}); err != nil {
		return err
	}
	if oldCertID.Valid && oldCertID.Int64 > 0 && (i.CertID == nil || *i.CertID != oldCertID.Int64) {
		if err := recomputeCertificateSyncStateTx(tx, oldCertID.Int64, nowUnix); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func updateInbound(q interface {
	Exec(string, ...any) (sql.Result, error)
}, i model.Inbound) error {
	now := nextUpdatedAt(i.UpdatedAt)
	return affected(q.Exec(`UPDATE inbounds SET kernel_type=?,name=?,protocol=?,listen=?,port=?,share_host=?,share_port=?,cert_id=?,config_json=?,enabled=?,sort_order=?,updated_at=? WHERE id=? AND node_id=?`, i.KernelType, i.Name, i.Protocol, i.Listen, i.Port, i.ShareHost, i.SharePort, i.CertID, i.ConfigJSON, i.Enabled, i.SortOrder, now, i.ID, i.NodeID))
}
func (s *Store) DeleteInbound(id int64) error {
	var certID sql.NullInt64
	_ = s.Reader().QueryRow(`SELECT cert_id FROM inbounds WHERE id=?`, id).Scan(&certID)
	if err := s.deleteAndPruneUserPolicies("DELETE FROM inbounds WHERE id=?", id); err != nil {
		return err
	}
	if certID.Valid && certID.Int64 > 0 {
		_ = s.RecomputeCertificateSyncState(certID.Int64)
	}
	return nil
}
func (s *Store) ListCertificatesByIDs(ids []int64) ([]model.Certificate, error) {
	unique := make([]int64, 0, len(ids))
	seen := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		unique = append(unique, id)
	}
	if len(unique) == 0 {
		return []model.Certificate{}, nil
	}
	byID := make(map[int64]model.Certificate, len(unique))
	const chunkSize = 400
	for start := 0; start < len(unique); start += chunkSize {
		end := min(start+chunkSize, len(unique))
		chunk := unique[start:end]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		marks := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		rows, e := s.Reader().Query(certSelect+`WHERE id IN (`+marks+`)`, args...)
		if e != nil {
			return nil, e
		}
		for rows.Next() {
			c, e := scanCert(rows)
			if e != nil {
				rows.Close()
				return nil, e
			}
			byID[c.ID] = c
		}
		if e := rows.Err(); e != nil {
			rows.Close()
			return nil, e
		}
		rows.Close()
	}
	out := make([]model.Certificate, 0, len(unique))
	for _, id := range unique {
		c, ok := byID[id]
		if !ok {
			return nil, sql.ErrNoRows
		}
		out = append(out, c)
	}
	return out, nil
}

// AuthorizedUsers returns read-only credential slices for enabled inbounds.
func (s *Store) AuthorizedUsers(n model.Node, ins []model.Inbound) (map[int64][]model.User, error) {
	out := make(map[int64][]model.User)
	if !slices.ContainsFunc(ins, func(in model.Inbound) bool { return in.Enabled }) {
		return out, nil
	}
	now := time.Now().Unix()
	rows, err := s.Reader().Query(`SELECT id,username,uuid,password,traffic_limit,traffic_used,expire_at,suspended_until,personal_access_disabled,policy_json FROM users WHERE enabled AND suspended_until<=? ORDER BY id`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var users []model.User
	for rows.Next() {
		var u model.User
		var policy []byte
		if err := rows.Scan(&u.ID, &u.Username, &u.UUID, &u.Password, &u.TrafficLimit, &u.TrafficUsed, &u.ExpireAt, &u.SuspendedUntil, &u.PersonalAccessDisabled, &policy); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(policy, &u.Policy); err != nil {
			return nil, err
		}
		u.Enabled = true
		users = append(users, u)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// The runtime grants must include the same per-node quotas as subscriptions.
	if err := s.attachMemberships(users); err != nil {
		return nil, err
	}
	// Pre-filter to users who have at least one active grant at `now`.
	activeUsers := make([]model.User, 0, len(users))
	activeSources := make([][]model.EntitlementSource, 0, len(users))
	for _, u := range users {
		sources := model.UserEntitlementSources(u, u.Memberships, now)
		if slices.ContainsFunc(sources, func(src model.EntitlementSource) bool { return src.Usable }) {
			activeSources = append(activeSources, sources)
			activeUsers = append(activeUsers, u)
		}
	}
	if len(activeUsers) == 0 {
		return out, nil
	}
	// Share the ordered user list until an inbound needs its own filtered copy.
	for _, in := range ins {
		if !in.Enabled {
			continue
		}
		allowed := activeUsers
		filtered := false
		for j := range activeUsers {
			if !model.SourcesAllowInbound(activeUsers[j], activeSources[j], n, in) {
				if !filtered {
					allowed = slices.Clone(activeUsers[:j])
					filtered = true
				}
				continue
			}
			if filtered {
				allowed = append(allowed, activeUsers[j])
			}
		}
		if len(allowed) > 0 {
			out[in.ID] = slices.Clip(allowed)
		}
	}
	return out, nil
}
