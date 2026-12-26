package db

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/lyq1996/diskmon/internal/logx"
	_ "modernc.org/sqlite"
)

const maxAlertHistoryRows = 500

type DB struct {
	conn    *sql.DB
	writeMu sync.Mutex
}

type SmartRecord struct {
	ID          int64
	Disk        string
	CollectedAt time.Time
	RawJSON     string
}

type SmartRecordMeta struct {
	ID          int64
	Disk        string
	CollectedAt time.Time
}

type AlertEvent struct {
	ID        int64     `json:"id"`
	Disk      string    `json:"disk"`
	Rule      string    `json:"rule"`
	Severity  string    `json:"severity"`
	Status    string    `json:"status"`
	Message   string    `json:"message"`
	CreatedAt time.Time `json:"created_at"`
}

func buildSQLiteDSN(path string) (string, bool) {
	isMemory := path == ":memory:" || strings.Contains(strings.ToLower(path), "mode=memory")
	params := []string{
		"_pragma=busy_timeout(5000)",
		"_pragma=synchronous(NORMAL)",
		"_pragma=foreign_keys(ON)",
	}
	if !isMemory {
		params = append(params, "_pragma=journal_mode(WAL)")
	}
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + strings.Join(params, "&"), isMemory
}

func New(path string) (*DB, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, fmt.Errorf("database path is empty")
	}
	logx.Infof("db: open start path=%s", path)
	if err := ensureDBDir(path); err != nil {
		logx.Errorf("db: create dir failed path=%s err=%v", path, err)
		return nil, err
	}
	dsn, isMemory := buildSQLiteDSN(path)
	conn, err := sql.Open("sqlite", dsn)
	if err != nil {
		logx.Errorf("db: open failed path=%s err=%v", path, err)
		return nil, err
	}
	if isMemory {
		conn.SetMaxOpenConns(1)
	} else {
		conn.SetMaxOpenConns(4)
		conn.SetConnMaxIdleTime(5 * time.Minute)
	}
	if err := conn.Ping(); err != nil {
		_ = conn.Close()
		logx.Errorf("db: ping failed path=%s err=%v", path, err)
		return nil, err
	}

	d := &DB{conn: conn}
	if err := d.migrate(); err != nil {
		_ = conn.Close()
		logx.Errorf("db: migrate failed path=%s err=%v", path, err)
		return nil, err
	}
	logx.Infof("db: open done path=%s", path)
	return d, nil
}

func ensureDBDir(path string) error {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" || trimmed == ":memory:" || strings.HasPrefix(trimmed, "file:") {
		return nil
	}
	dir := filepath.Dir(trimmed)
	if dir == "" || dir == "." {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create database directory %s: %w", dir, err)
	}
	return nil
}

func (d *DB) migrate() error {
	logx.Debugf("db: migrate start")
	_, err := d.conn.Exec(`
		CREATE TABLE IF NOT EXISTS smart_records (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			disk TEXT NOT NULL,
			collected_at DATETIME NOT NULL,
			raw_json TEXT NOT NULL
		);
		DROP INDEX IF EXISTS idx_smart_records_disk;
		DROP INDEX IF EXISTS idx_smart_records_collected_at;
		CREATE INDEX IF NOT EXISTS idx_smart_records_disk_collected_at ON smart_records(disk, collected_at DESC, id DESC);
		CREATE TABLE IF NOT EXISTS alert_events (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			disk TEXT NOT NULL,
			rule TEXT NOT NULL,
			severity TEXT NOT NULL,
			status TEXT NOT NULL,
			message TEXT NOT NULL,
			created_at DATETIME NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_alert_events_created_at ON alert_events(created_at DESC, id DESC);
		CREATE INDEX IF NOT EXISTS idx_alert_events_disk_created_at ON alert_events(disk, created_at DESC, id DESC);
	`)
	if err != nil {
		logx.Errorf("db: migrate failed err=%v", err)
		return err
	}
	logx.Debugf("db: migrate done")
	return nil
}

func (d *DB) InsertSmartRecord(disk, rawJSON string) error {
	logx.Debugf("db: InsertSmartRecord start disk=%s bytes=%d", disk, len(rawJSON))
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	tx, err := d.conn.Begin()
	if err != nil {
		logx.Errorf("db: InsertSmartRecord begin tx failed disk=%s err=%v", disk, err)
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := insertSmartRecordTx(tx, disk, rawJSON); err != nil {
		logx.Errorf("db: InsertSmartRecord insert failed disk=%s err=%v", disk, err)
		return err
	}
	if err := tx.Commit(); err != nil {
		logx.Errorf("db: InsertSmartRecord commit failed disk=%s err=%v", disk, err)
		return err
	}
	logx.Debugf("db: InsertSmartRecord done disk=%s", disk)
	return nil
}

func (d *DB) GetLatestSmartRecord(disk string) (*SmartRecord, error) {
	row := d.conn.QueryRow(
		`SELECT id, disk, collected_at, raw_json FROM smart_records WHERE disk = ? ORDER BY collected_at DESC, id DESC LIMIT 1`,
		disk,
	)
	r := &SmartRecord{}
	var collectedAt string
	err := row.Scan(&r.ID, &r.Disk, &collectedAt, &r.RawJSON)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.CollectedAt = parseCollectedAt(collectedAt)
	return r, nil
}

func (d *DB) GetLatestSmartRecords(disks []string) (map[string]*SmartRecord, error) {
	grouped, err := d.GetRecentSmartRecordsByDisk(disks, 1)
	if err != nil {
		return nil, err
	}
	result := make(map[string]*SmartRecord, len(grouped))
	for disk, recs := range grouped {
		if len(recs) > 0 {
			result[disk] = recs[0]
		}
	}
	return result, nil
}

func (d *DB) GetRecentSmartRecordsByDisk(disks []string, perDisk int) (map[string][]*SmartRecord, error) {
	result := make(map[string][]*SmartRecord, len(disks))
	if perDisk <= 0 {
		return result, nil
	}
	unique := make([]string, 0, len(disks))
	seen := make(map[string]struct{}, len(disks))
	for _, disk := range disks {
		if disk == "" {
			continue
		}
		if _, ok := seen[disk]; ok {
			continue
		}
		seen[disk] = struct{}{}
		unique = append(unique, disk)
	}
	if len(unique) == 0 {
		return result, nil
	}

	placeholders := make([]string, len(unique))
	args := make([]interface{}, 0, len(unique)+1)
	for i, disk := range unique {
		placeholders[i] = "?"
		args = append(args, disk)
	}
	args = append(args, perDisk)

	query := fmt.Sprintf(`
		WITH ranked AS (
			SELECT id, disk,
				ROW_NUMBER() OVER (PARTITION BY disk ORDER BY collected_at DESC, id DESC) AS rn
			FROM smart_records
			WHERE disk IN (%s)
		)
		SELECT s.id, s.disk, s.collected_at, s.raw_json
		FROM ranked r
		JOIN smart_records s ON s.id = r.id
		WHERE r.rn <= ?
		ORDER BY r.disk ASC, r.rn ASC
	`, strings.Join(placeholders, ","))

	rows, err := d.conn.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		r := &SmartRecord{}
		var collectedAt string
		if err := rows.Scan(&r.ID, &r.Disk, &collectedAt, &r.RawJSON); err != nil {
			return nil, err
		}
		r.CollectedAt = parseCollectedAt(collectedAt)
		result[r.Disk] = append(result[r.Disk], r)
	}
	return result, rows.Err()
}

func (d *DB) GetSmartRecords(disk string, limit int) ([]*SmartRecord, error) {
	if limit <= 0 {
		return []*SmartRecord{}, nil
	}
	rows, err := d.conn.Query(
		`SELECT id, disk, collected_at, raw_json FROM smart_records WHERE disk = ? ORDER BY collected_at DESC, id DESC LIMIT ?`,
		disk, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var records []*SmartRecord
	for rows.Next() {
		r := &SmartRecord{}
		var collectedAt string
		if err := rows.Scan(&r.ID, &r.Disk, &collectedAt, &r.RawJSON); err != nil {
			return nil, err
		}
		r.CollectedAt = parseCollectedAt(collectedAt)
		records = append(records, r)
	}
	return records, rows.Err()
}

func (d *DB) GetSmartRecordsMeta(disk string, limit int) ([]*SmartRecordMeta, error) {
	if limit <= 0 {
		return []*SmartRecordMeta{}, nil
	}
	rows, err := d.conn.Query(
		`SELECT id, disk, collected_at FROM smart_records WHERE disk = ? ORDER BY collected_at DESC, id DESC LIMIT ?`,
		disk, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var records []*SmartRecordMeta
	for rows.Next() {
		r := &SmartRecordMeta{}
		var collectedAt string
		if err := rows.Scan(&r.ID, &r.Disk, &collectedAt); err != nil {
			return nil, err
		}
		r.CollectedAt = parseCollectedAt(collectedAt)
		records = append(records, r)
	}
	return records, rows.Err()
}

func (d *DB) GetSmartRecordByID(id int64) (*SmartRecord, error) {
	row := d.conn.QueryRow(
		`SELECT id, disk, collected_at, raw_json FROM smart_records WHERE id = ?`,
		id,
	)
	r := &SmartRecord{}
	var collectedAt string
	err := row.Scan(&r.ID, &r.Disk, &collectedAt, &r.RawJSON)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.CollectedAt = parseCollectedAt(collectedAt)
	return r, nil
}

func (d *DB) InsertAlertEvent(ev AlertEvent) error {
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	tx, err := d.conn.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	ts := ev.CreatedAt
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	_, err = tx.Exec(
		`INSERT INTO alert_events (disk, rule, severity, status, message, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		ev.Disk, ev.Rule, ev.Severity, ev.Status, ev.Message, ts.UTC().Format(time.RFC3339),
	)
	if err != nil {
		return err
	}
	var count int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM alert_events`).Scan(&count); err != nil {
		return err
	}
	if count > maxAlertHistoryRows+50 {
		if _, err := tx.Exec(`
			DELETE FROM alert_events
			WHERE id NOT IN (
				SELECT id FROM alert_events ORDER BY created_at DESC, id DESC LIMIT ?
			)
		`, maxAlertHistoryRows); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (d *DB) GetAlertEvents(disk string, limit int) ([]*AlertEvent, error) {
	if limit <= 0 {
		limit = 50
	}
	disk = strings.TrimSpace(disk)
	var rows *sql.Rows
	var err error
	if disk != "" {
		rows, err = d.conn.Query(
			`SELECT id, disk, rule, severity, status, message, created_at FROM alert_events WHERE disk = ? ORDER BY created_at DESC, id DESC LIMIT ?`,
			disk, limit,
		)
	} else {
		rows, err = d.conn.Query(
			`SELECT id, disk, rule, severity, status, message, created_at FROM alert_events ORDER BY created_at DESC, id DESC LIMIT ?`,
			limit,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	events := make([]*AlertEvent, 0)
	for rows.Next() {
		ev := &AlertEvent{}
		var createdAt string
		if err := rows.Scan(&ev.ID, &ev.Disk, &ev.Rule, &ev.Severity, &ev.Status, &ev.Message, &createdAt); err != nil {
			return nil, err
		}
		ev.CreatedAt = parseCollectedAt(createdAt)
		events = append(events, ev)
	}
	return events, rows.Err()
}

func (d *DB) Close() error {
	logx.Infof("db: close")
	return d.conn.Close()
}

func (d *DB) Ping() error {
	return d.conn.Ping()
}

func (d *DB) PruneOldRecords(disk string, keep int) error {
	logx.Debugf("db: PruneOldRecords start disk=%s keep=%d", disk, keep)
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	tx, err := d.conn.Begin()
	if err != nil {
		logx.Errorf("db: PruneOldRecords begin tx failed disk=%s keep=%d err=%v", disk, keep, err)
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := pruneOldRecordsTx(tx, disk, keep); err != nil {
		logx.Errorf("db: PruneOldRecords prune failed disk=%s keep=%d err=%v", disk, keep, err)
		return err
	}
	if err := tx.Commit(); err != nil {
		logx.Errorf("db: PruneOldRecords commit failed disk=%s keep=%d err=%v", disk, keep, err)
		return err
	}
	logx.Debugf("db: PruneOldRecords done disk=%s keep=%d", disk, keep)
	return nil
}

func (d *DB) StoreSmartRecord(disk, rawJSON string, keep int) error {
	logx.Debugf("db: StoreSmartRecord start disk=%s bytes=%d keep=%d", disk, len(rawJSON), keep)
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	tx, err := d.conn.Begin()
	if err != nil {
		logx.Errorf("db: StoreSmartRecord begin tx failed disk=%s err=%v", disk, err)
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := insertSmartRecordTx(tx, disk, rawJSON); err != nil {
		logx.Errorf("db: StoreSmartRecord insert failed disk=%s err=%v", disk, err)
		return err
	}
	if err := pruneOldRecordsTx(tx, disk, keep); err != nil {
		logx.Errorf("db: StoreSmartRecord prune failed disk=%s keep=%d err=%v", disk, keep, err)
		return err
	}
	if err := tx.Commit(); err != nil {
		logx.Errorf("db: StoreSmartRecord commit failed disk=%s keep=%d err=%v", disk, keep, err)
		return err
	}
	logx.Debugf("db: StoreSmartRecord done disk=%s keep=%d", disk, keep)
	return nil
}

func insertSmartRecordTx(tx *sql.Tx, disk, rawJSON string) error {
	_, err := tx.Exec(
		`INSERT INTO smart_records (disk, collected_at, raw_json) VALUES (?, ?, ?)`,
		disk, time.Now().UTC().Format(time.RFC3339), rawJSON,
	)
	return err
}

func pruneOldRecordsTx(tx *sql.Tx, disk string, keep int) error {
	if keep <= 0 {
		return nil
	}
	batch := keep / 10
	if batch < 20 {
		batch = 20
	}

	var count int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM smart_records WHERE disk = ?`, disk).Scan(&count); err != nil {
		logx.Errorf("db: pruneOldRecords count failed disk=%s err=%v", disk, err)
		return err
	}
	if count <= keep+batch {
		logx.Debugf("db: pruneOldRecords skip disk=%s count=%d keep=%d batch=%d", disk, count, keep, batch)
		return nil
	}
	_, err := tx.Exec(`
		DELETE FROM smart_records
		WHERE disk = ? AND id NOT IN (
			SELECT id FROM smart_records WHERE disk = ? ORDER BY collected_at DESC, id DESC LIMIT ?
		)`, disk, disk, keep)
	if err != nil {
		logx.Errorf("db: pruneOldRecords delete failed disk=%s keep=%d err=%v", disk, keep, err)
		return err
	}
	logx.Infof("db: pruneOldRecords deleted old records disk=%s count=%d keep=%d", disk, count, keep)
	return nil
}

func parseCollectedAt(raw string) time.Time {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		logx.Warnf("db: failed to parse collected_at value=%q err=%v", raw, err)
	}
	return t
}
