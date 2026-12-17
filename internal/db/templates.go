package db

import (
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

const templateCols = `id,name,format,content,is_default,created_at,updated_at`

func scanTemplate(r scanner) (t model.SubTemplate, e error) {
	e = r.Scan(&t.ID, &t.Name, &t.Format, &t.Content, &t.IsDefault, &t.CreatedAt, &t.UpdatedAt)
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
func (s *Store) SaveTemplate(t model.SubTemplate) (model.SubTemplate, error) {
	tx, e := s.DB.Begin()
	if e != nil {
		return t, e
	}
	defer tx.Rollback()
	if t.IsDefault {
		_, e = tx.Exec(`UPDATE sub_templates SET is_default=0 WHERE format=? AND is_default=1`, t.Format)
		if e != nil {
			return t, e
		}
	}
	now := time.Now().UTC()
	if t.ID == 0 {
		r, e := tx.Exec(`INSERT INTO sub_templates(name,format,content,is_default,created_at,updated_at) VALUES(?,?,?,?,?,?)`, t.Name, t.Format, t.Content, t.IsDefault, now, now)
		if e != nil {
			return t, e
		}
		t.ID, e = r.LastInsertId()
		if e != nil {
			return t, e
		}
		t.CreatedAt = now
	} else {
		e = tx.QueryRow(`UPDATE sub_templates SET name=?,format=?,content=?,is_default=?,updated_at=? WHERE id=? RETURNING created_at`, t.Name, t.Format, t.Content, t.IsDefault, now, t.ID).Scan(&t.CreatedAt)
		if e != nil {
			return t, e
		}
	}
	t.UpdatedAt = now
	return t, tx.Commit()
}
func (s *Store) DeleteTemplate(id int64) error {
	return affected(s.DB.Exec(`DELETE FROM sub_templates WHERE id=?`, id))
}
