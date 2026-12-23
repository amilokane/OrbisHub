package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/sub"
)

const templateCols = `id,name,format,content,is_default,created_at,updated_at,revision,rules_json`

func scanTemplate(r scanner) (t model.SubTemplate, e error) {
	e = r.Scan(&t.ID, &t.Name, &t.Format, &t.Content, &t.IsDefault, &t.CreatedAt, &t.UpdatedAt, &t.Revision, &t.RulesJSON)
	return
}
func (s *Store) GetTemplate(id int64) (model.SubTemplate, error) {
	return scanTemplate(s.Reader().QueryRow(`SELECT `+templateCols+` FROM sub_templates WHERE id=?`, id))
}
func (s *Store) DefaultTemplate(f string) (model.SubTemplate, error) {
	return scanTemplate(s.Reader().QueryRow(`SELECT `+templateCols+` FROM sub_templates WHERE format=? AND is_default=1`, f))
}
func (s *Store) ListTemplates() ([]model.SubTemplate, error) {
	r, e := s.Reader().Query(`SELECT ` + templateCols + ` FROM sub_templates ORDER BY id`)
	if e != nil {
		return nil, e
	}
	defer r.Close()
	out := []model.SubTemplate{}
	for r.Next() {
		t, e := scanTemplate(r)
		if e != nil {
			return nil, e
		}
		out = append(out, t)
	}
	return out, r.Err()
}

// TemplateUsageCounts counts user and policy-group assignments by template ID.
func (s *Store) TemplateUsageCounts() (map[int64]int, error) {
	rows, err := s.Reader().Query(`SELECT policy_json FROM users UNION ALL SELECT policy_json FROM policy_groups`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	counts := make(map[int64]int)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var policy model.AccessPolicy
		if err := json.Unmarshal([]byte(raw), &policy); err != nil {
			return nil, err
		}
		for _, id := range policy.TemplateIDs {
			if id > 0 {
				counts[id]++
			}
		}
	}
	return counts, rows.Err()
}

func (s *Store) SaveTemplate(t model.SubTemplate) (model.SubTemplate, error) {
	return s.SaveTemplateRevision(t, nil, "", "api", "template saved: "+t.Name)
}
func (s *Store) SaveTemplateRevision(t model.SubTemplate, expected *int64, actor, source, summary string) (model.SubTemplate, error) {
	if err := sub.ValidateTemplate(t.Format, t.Content); err != nil {
		return t, err
	}
	if _, err := sub.ParseVisualRules(t.RulesJSON); err != nil {
		return t, err
	}
	tx, e := s.DB.Begin()
	if e != nil {
		return t, e
	}
	defer tx.Rollback()
	if t.IsDefault {
		_, e = tx.Exec(`UPDATE sub_templates SET is_default=0,revision=revision+1 WHERE format=? AND is_default=1 AND id<>?`, t.Format, t.ID)
		if e != nil {
			return t, e
		}
	}
	now := time.Now().UTC()
	if t.ID == 0 {
		r, e := tx.Exec(`INSERT INTO sub_templates(name,format,content,is_default,created_at,updated_at,rules_json) VALUES(?,?,?,?,?,?,?)`, t.Name, t.Format, t.Content, t.IsDefault, now, now, t.RulesJSON)
		if e != nil {
			return t, e
		}
		t.ID, e = r.LastInsertId()
		if e != nil {
			return t, e
		}
		t.CreatedAt = now
		t.Revision = 1
	} else {
		e = tx.QueryRow(`UPDATE sub_templates SET name=?,format=?,content=?,is_default=?,updated_at=?,rules_json=?,revision=revision+1 WHERE id=? AND (? IS NULL OR revision=?) RETURNING created_at,revision`, t.Name, t.Format, t.Content, t.IsDefault, now, t.RulesJSON, t.ID, expected, expected).Scan(&t.CreatedAt, &t.Revision)
		if errors.Is(e, sql.ErrNoRows) && expected != nil {
			return t, ErrRevisionConflict
		}
		if e != nil {
			return t, e
		}
	}
	t.UpdatedAt = now
	if _, err := recordRevisionTx(tx, "sub_template", t.ID, actor, source, summary, t); err != nil {
		return t, err
	}
	return t, tx.Commit()
}
func (s *Store) DeleteTemplate(id int64) error {
	return affected(s.DB.Exec(`DELETE FROM sub_templates WHERE id=?`, id))
}
