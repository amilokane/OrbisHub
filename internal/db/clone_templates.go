package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

func migrateSchemaV15(tx *sql.Tx) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS host_templates (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL UNIQUE,
			description TEXT NOT NULL DEFAULT '',
			source_node_id INTEGER NOT NULL DEFAULT 0,
			routing_json TEXT NOT NULL DEFAULT '',
			inbounds_json TEXT NOT NULL DEFAULT '[]',
			latency_targets_json TEXT NOT NULL DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS clone_idempotency_keys (
			key TEXT PRIMARY KEY,
			source_node_id INTEGER NOT NULL,
			target_node_id INTEGER NOT NULL,
			result_json TEXT NOT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ListHostTemplates() ([]model.HostTemplate, error) {
	rows, err := s.Reader().Query(`SELECT id,name,description,source_node_id,schema_version,revision,profile_json,routing_json,inbounds_json,latency_targets_json,created_at,updated_at
		FROM host_templates ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.HostTemplate{}
	for rows.Next() {
		var ht model.HostTemplate
		if err := rows.Scan(&ht.ID, &ht.Name, &ht.Description, &ht.SourceNodeID, &ht.SchemaVersion, &ht.Revision, &ht.ProfileJSON, &ht.RoutingJSON, &ht.InboundsJSON, &ht.LatencyTargetsJSON, &ht.CreatedAt, &ht.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, ht)
	}
	return out, rows.Err()
}

func (s *Store) CreateHostTemplate(ht model.HostTemplate) (model.HostTemplate, error) {
	if ht.InboundsJSON == "" {
		ht.InboundsJSON = "[]"
	}
	if ht.ProfileJSON == "" {
		ht.ProfileJSON = "{}"
	}
	if ht.SchemaVersion <= 0 {
		ht.SchemaVersion = 2
	}
	res, err := s.DB.Exec(`INSERT INTO host_templates(name,description,source_node_id,schema_version,revision,profile_json,routing_json,inbounds_json,latency_targets_json)
		VALUES(?,?,?,?,?,?,?,?,?)`, ht.Name, ht.Description, ht.SourceNodeID, ht.SchemaVersion, ht.Revision, ht.ProfileJSON, ht.RoutingJSON, ht.InboundsJSON, ht.LatencyTargetsJSON)
	if err != nil {
		return ht, err
	}
	id, _ := res.LastInsertId()
	return s.GetHostTemplate(id)
}

func (s *Store) GetHostTemplate(id int64) (model.HostTemplate, error) {
	var ht model.HostTemplate
	err := s.Reader().QueryRow(`SELECT id,name,description,source_node_id,schema_version,revision,profile_json,routing_json,inbounds_json,latency_targets_json,created_at,updated_at
		FROM host_templates WHERE id = ?`, id).Scan(&ht.ID, &ht.Name, &ht.Description, &ht.SourceNodeID, &ht.SchemaVersion, &ht.Revision, &ht.ProfileJSON, &ht.RoutingJSON, &ht.InboundsJSON, &ht.LatencyTargetsJSON, &ht.CreatedAt, &ht.UpdatedAt)
	return ht, err
}

func (s *Store) DeleteHostTemplate(id int64) error {
	_, err := s.DB.Exec(`DELETE FROM host_templates WHERE id = ?`, id)
	return err
}

func buildNodeClonePreview(tx *sql.Tx, sourceID int64, req model.HostCloneRequest) (model.HostClonePreview, []model.Inbound, model.Node, model.Node, error) {
	prev := model.HostClonePreview{
		SourceNodeID: sourceID,
		TargetNodeID: req.TargetNodeID,
		Valid:        true,
		Items:        []model.HostClonePreviewItem{},
	}
	if sourceID == req.TargetNodeID {
		return prev, nil, model.Node{}, model.Node{}, fmt.Errorf("source and target host must be different")
	}
	src, err := scanNode(tx.QueryRow(`SELECT `+columns+` FROM nodes WHERE id=?`, sourceID))
	if err != nil {
		return prev, nil, model.Node{}, model.Node{}, err
	}
	dst, err := scanNode(tx.QueryRow(`SELECT `+columns+` FROM nodes WHERE id=?`, req.TargetNodeID))
	if err != nil {
		return prev, nil, src, model.Node{}, err
	}
	srcInbounds, err := queryInbounds(tx, "WHERE node_id=?", sourceID)
	if err != nil {
		return prev, nil, src, dst, err
	}
	dstInbounds, err := queryInbounds(tx, "WHERE node_id=?", req.TargetNodeID)
	if err != nil {
		return prev, nil, src, dst, err
	}
	usedPorts := map[int]string{}
	for _, inb := range dstInbounds {
		usedPorts[inb.Port] = inb.Name
	}

	var toCreate []model.Inbound
	if req.IncludeInbounds {
		for _, inb := range srcInbounds {
			if existingName, clash := usedPorts[inb.Port]; clash {
				if req.ConflictMode == "skip" {
					prev.Items = append(prev.Items, model.HostClonePreviewItem{
						Kind: "inbound", Name: inb.Name, Port: inb.Port, Action: "skip",
						Reason: fmt.Sprintf("port %d already used by %s", inb.Port, existingName),
					})
					continue
				}
				msg := fmt.Sprintf("port %d conflict on target host (already used by %s)", inb.Port, existingName)
				prev.Valid = false
				prev.Conflicts = append(prev.Conflicts, msg)
				prev.Items = append(prev.Items, model.HostClonePreviewItem{
					Kind: "inbound", Name: inb.Name, Port: inb.Port, Action: "conflict", Reason: msg,
				})
				continue
			}
			prev.Items = append(prev.Items, model.HostClonePreviewItem{
				Kind: "inbound", Name: inb.Name, Port: inb.Port, Action: "create",
			})
			cp := inb
			cp.ID = 0
			cp.NodeID = dst.ID
			toCreate = append(toCreate, cp)
		}
	}
	if req.IncludeRouting && src.Routing != nil {
		prev.Items = append(prev.Items, model.HostClonePreviewItem{
			Kind: "routing", Name: "Node Routing", Action: "overwrite",
		})
	}
	if req.IncludeLatencyTargets && src.LatencyTargets != nil {
		prev.Items = append(prev.Items, model.HostClonePreviewItem{
			Kind: "latency", Name: "Latency Targets", Action: "overwrite",
		})
	}
	return prev, toCreate, src, dst, nil
}

func (s *Store) PreviewClone(sourceID int64, req model.HostCloneRequest) (model.HostClonePreview, error) {
	tx, err := s.Reader().Begin()
	if err != nil {
		return model.HostClonePreview{}, err
	}
	defer tx.Rollback()
	prev, _, _, _, err := buildNodeClonePreview(tx, sourceID, req)
	return prev, err
}
func (s *Store) CloneNode(sourceID int64, req model.HostCloneRequest, key string) (json.RawMessage, bool, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	req.IdempotencyKey = ""
	fingerprint, err := json.Marshal(req)
	if err != nil {
		return nil, false, err
	}
	if key != "" {
		var src, dst int64
		var saved, raw string
		err = tx.QueryRow("SELECT source_node_id,target_node_id,fingerprint,result_json FROM clone_idempotency_keys WHERE key=?", key).Scan(&src, &dst, &saved, &raw)
		if err == nil {
			if src != sourceID || dst != req.TargetNodeID || saved != string(fingerprint) {
				return nil, false, ErrIdempotencyConflict
			}
			return json.RawMessage(raw), false, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, false, err
		}
	}
	prev, planned, src, dst, err := buildNodeClonePreview(tx, sourceID, req)
	if err != nil {
		return nil, false, err
	}
	if !prev.Valid {
		raw, _ := json.Marshal(map[string]any{"error": "clone preflight detected conflicts", "preview": prev})
		return raw, false, ErrCloneConflict
	}
	createdInbounds, err := createInboundsTx(tx, planned)
	if err != nil {
		return nil, false, err
	}
	nowUnix := time.Now().Unix()
	for _, ci := range createdInbounds {
		if !ci.Enabled {
			continue
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO inbound_publish_states(inbound_id,node_id,kernel_type,publish_status,isolated,updated_at) VALUES(?,?,?,'pending',0,?)`,
			ci.ID, ci.NodeID, ci.KernelType, nowUnix); err != nil {
			return nil, false, err
		}
	}
	if req.IncludeRouting && src.Routing != nil {
		if err = setNodeRouting(tx, dst.ID, src.Routing); err != nil {
			return nil, false, err
		}
	}
	if req.IncludeLatencyTargets && src.LatencyTargets != nil {
		if _, err = tx.Exec(`UPDATE nodes SET config=json_set(config,'$.latency_targets',json_extract((SELECT config FROM nodes WHERE id=?),'$.latency_targets')),updated_at=CURRENT_TIMESTAMP WHERE id=?`, sourceID, dst.ID); err != nil {
			return nil, false, err
		}
		if _, err = tx.Exec("DELETE FROM node_latency_latest WHERE node_id=?", dst.ID); err != nil {
			return nil, false, err
		}
		if _, err = tx.Exec("DELETE FROM node_routes WHERE node_id=?", dst.ID); err != nil {
			return nil, false, err
		}
	}
	raw, err := json.Marshal(map[string]any{"source_node_id": sourceID, "target_node_id": dst.ID, "created_inbounds": len(planned), "preview": prev})
	if err != nil {
		return nil, false, err
	}
	if key != "" {
		if _, err = tx.Exec("INSERT INTO clone_idempotency_keys(key,source_node_id,target_node_id,fingerprint,result_json) VALUES(?,?,?,?,?)", key, sourceID, dst.ID, string(fingerprint), string(raw)); err != nil {
			return nil, false, err
		}
	}
	return raw, true, tx.Commit()
}

var ErrCloneConflict = errors.New("clone preflight detected conflicts")
