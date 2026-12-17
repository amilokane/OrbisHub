package agent

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	p "github.com/orbishub/orbishub/internal/protocol"
	_ "modernc.org/sqlite"
)

// Each committed row is retained until the Hub confirms the matching stream and sequence.
type trafficOutbox struct {
	db     *sql.DB
	stream string
}

const (
	maxOutboxBatches     = 20000
	maxTrafficBatchBytes = 512 << 10
)

func openOutbox(dir string) (*trafficOutbox, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "traffic.db")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = file.Close(); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS batches(sequence INTEGER PRIMARY KEY AUTOINCREMENT,entries BLOB NOT NULL);
 CREATE TABLE IF NOT EXISTS stream(id INTEGER PRIMARY KEY CHECK(id=1),uuid TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS overflow(id INTEGER PRIMARY KEY CHECK(id=1),batches INTEGER NOT NULL,
 upload INTEGER NOT NULL,download INTEGER NOT NULL,updated_at INTEGER NOT NULL);`)
	box := &trafficOutbox{db: db}
	if err == nil {
		_, err = db.Exec("INSERT OR IGNORE INTO stream VALUES(1,?)", uuid.NewString())
	}
	if err == nil {
		err = db.QueryRow("SELECT uuid FROM stream WHERE id=1").Scan(&box.stream)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return box, nil
}

func (box *trafficOutbox) collect(s *MultiKernelSupervisor) error {
	var err error
	for _, k := range s.kernels {
		err = errors.Join(err, box.store(&k.collector))
	}
	return err
}
func (box *trafficOutbox) store(c *TrafficCollector) error {
	c.mu.Lock()
	pending := c.pending
	if len(pending) > 0 {
		c.pending = nil
	}
	c.mu.Unlock()
	if len(pending) == 0 {
		return nil
	}
	if err := box.storePending(pending); err != nil {
		c.mu.Lock()
		for k, v := range pending {
			c.addAt(k.collectedAt, k.key, v.Upload, v.Download)
		}
		c.mu.Unlock()
		return err
	}
	return nil
}
func (box *trafficOutbox) storePending(pending map[sampleKey]count) error {
	tx, err := box.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var queued int
	if err := tx.QueryRow("SELECT COUNT(*) FROM batches").Scan(&queued); err != nil {
		return err
	}
	var lostBatches, lostUpload, lostDownload int64
	// Reserve room for the envelope and keep every report within the WS frame limit.
	var buf bytes.Buffer
	var batchCount int
	var batchUpload, batchDownload int64
	flush := func() error {
		if batchCount == 0 {
			return nil
		}
		buf.WriteByte(']')
		raw := append([]byte(nil), buf.Bytes()...)
		up, down := batchUpload, batchDownload
		buf.Reset()
		batchCount, batchUpload, batchDownload = 0, 0, 0
		if queued >= maxOutboxBatches {
			// Only the oldest sequence can be in flight. Pack the unsent
			// tail with complete samples, retaining per-user timestamps for
			// quota resets and keeping the batch within its wire-size bound.
			result, err := tx.Exec(`UPDATE batches
				SET entries=CAST(substr(entries,1,length(entries)-1) || ',' || substr(?1,2) AS BLOB)
				WHERE sequence=(SELECT MAX(sequence) FROM batches)
				AND sequence>(SELECT MIN(sequence) FROM batches)
				AND length(entries)+length(?1)-1<=?2`, raw, maxTrafficBatchBytes)
			if err != nil {
				return err
			}
			packed, err := result.RowsAffected()
			if err != nil || packed == 1 {
				return err
			}
			lostBatches++
			lostUpload += up
			lostDownload += down
			return nil
		}
		_, err = tx.Exec("INSERT INTO batches(entries) VALUES(?)", raw)
		queued++
		return err
	}
	for k, v := range pending {
		entry := p.TrafficReportPayload{
			InboundTag: k.tag, UserID: k.userID, UserIdentifier: k.user,
			CollectedAt: k.collectedAt, Upload: v.Upload, Download: v.Download,
		}
		encoded, err := json.Marshal(entry)
		if err != nil {
			return err
		}
		extra := len(encoded) + 1 // ',' or '[' plus closing ']'
		if batchCount > 0 && buf.Len()+extra > maxTrafficBatchBytes {
			if err = flush(); err != nil {
				return err
			}
		}
		if batchCount == 0 {
			buf.WriteByte('[')
		} else {
			buf.WriteByte(',')
		}
		buf.Write(encoded)
		batchCount++
		batchUpload += v.Upload
		batchDownload += v.Download
	}
	if err = flush(); err != nil {
		return err
	}
	if lostBatches > 0 {
		// Keep previously queued (possibly in-flight) sequences immutable. A
		// full outbox records the new loss durably before releasing its samples.
		if _, err = tx.Exec(`INSERT INTO overflow VALUES(1,?,?,?,?)
			ON CONFLICT(id) DO UPDATE SET batches=batches+excluded.batches,upload=upload+excluded.upload,
			download=download+excluded.download,updated_at=excluded.updated_at`,
			lostBatches, lostUpload, lostDownload, time.Now().Unix()); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if lostBatches > 0 {
		log.Printf("traffic outbox full: %d new batches could not be queued (%d upload bytes, %d download bytes); cumulative loss recorded in traffic.db overflow", lostBatches, lostUpload, lostDownload)
	}
	return nil
}
func (box *trafficOutbox) next() (*p.Envelope, error) {
	var seq int64
	var raw json.RawMessage
	err := box.db.QueryRow("SELECT sequence,entries FROM batches ORDER BY sequence LIMIT 1").Scan(&seq, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	id := fmt.Sprintf("%s/%d", box.stream, seq)
	env, err := p.NewEnvelope(p.TrafficBatch, id, struct {
		Stream   string          `json:"stream"`
		Sequence int64           `json:"sequence"`
		Entries  json.RawMessage `json:"entries"`
	}{box.stream, seq, raw})
	return &env, err
}
func (box *trafficOutbox) acknowledge(id string) error {
	var seq int64
	if _, err := fmt.Sscanf(id, box.stream+"/%d", &seq); err != nil || id != fmt.Sprintf("%s/%d", box.stream, seq) {
		return nil
	}
	_, err := box.db.Exec("DELETE FROM batches WHERE sequence=(SELECT MIN(sequence) FROM batches) AND sequence=?", seq)
	return err
}
func (box *trafficOutbox) run(ctx context.Context, s *MultiKernelSupervisor, interval time.Duration) {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
		case <-ctx.Done():
			return
		}
		if err := box.collect(s); err != nil {
			log.Printf("persist traffic counters: %v", err)
		}
	}
}
