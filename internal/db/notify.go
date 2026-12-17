package db

import "github.com/orbishub/orbishub/internal/model"

func (s *Store) AddNotificationLog(n model.NotificationLog) error {
	_, err := s.DB.Exec(`INSERT INTO notification_logs(event_type,target_key,title,message,status,error,created_at)
		VALUES(?,?,?,?,?,?,?)`, n.EventType, n.TargetKey, n.Title, n.Message, n.Status, n.Error, n.CreatedAt)
	return err
}

func (s *Store) RecentlyNotified(event, target string, since int64) (bool, error) {
	var exists bool
	err := s.Reader().QueryRow(`SELECT EXISTS(SELECT 1 FROM notification_logs WHERE
		event_type=? AND target_key=? AND created_at>=? AND status='sent')`, event, target, since).Scan(&exists)
	return exists, err
}

func (s *Store) NotificationLogs(limit int) ([]model.NotificationLog, error) {
	rows, err := s.Reader().Query(`SELECT id,event_type,target_key,title,message,status,error,created_at
		FROM notification_logs ORDER BY created_at DESC,id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	logs := []model.NotificationLog{}
	for rows.Next() {
		var n model.NotificationLog
		if err := rows.Scan(&n.ID, &n.EventType, &n.TargetKey, &n.Title, &n.Message, &n.Status, &n.Error, &n.CreatedAt); err != nil {
			return nil, err
		}
		logs = append(logs, n)
	}
	return logs, rows.Err()
}
