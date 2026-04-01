package db

import (
	"database/sql"
	"log"
	"time"

	_ "modernc.org/sqlite"
)

type DB struct {
	conn *sql.DB
}

type SmartRecord struct {
	ID          int64
	Disk        string
	CollectedAt time.Time
	RawJSON     string
}

// SmartRecordMeta is a lightweight version of SmartRecord that omits raw_json.
// Use it wherever only the record identity and timestamp are needed.
type SmartRecordMeta struct {
	ID          int64
	Disk        string
	CollectedAt time.Time
}

func New(path string) (*DB, error) {
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	d := &DB{conn: conn}
	if err := d.migrate(); err != nil {
		conn.Close()
		return nil, err
	}
	return d, nil
}

func (d *DB) migrate() error {
	_, err := d.conn.Exec(`
		CREATE TABLE IF NOT EXISTS smart_records (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			disk TEXT NOT NULL,
			collected_at DATETIME NOT NULL,
			raw_json TEXT NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_smart_records_disk ON smart_records(disk);
		CREATE INDEX IF NOT EXISTS idx_smart_records_collected_at ON smart_records(collected_at);
	`)
	return err
}

func (d *DB) InsertSmartRecord(disk, rawJSON string) error {
	_, err := d.conn.Exec(
		`INSERT INTO smart_records (disk, collected_at, raw_json) VALUES (?, ?, ?)`,
		disk, time.Now().UTC().Format(time.RFC3339), rawJSON,
	)
	return err
}

func (d *DB) GetLatestSmartRecord(disk string) (*SmartRecord, error) {
	row := d.conn.QueryRow(
		`SELECT id, disk, collected_at, raw_json FROM smart_records WHERE disk = ? ORDER BY collected_at DESC LIMIT 1`,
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
	r.CollectedAt, err = time.Parse(time.RFC3339, collectedAt)
	if err != nil {
		log.Printf("db: failed to parse collected_at %q: %v", collectedAt, err)
	}
	return r, nil
}

func (d *DB) GetSmartRecords(disk string, limit int) ([]*SmartRecord, error) {
	rows, err := d.conn.Query(
		`SELECT id, disk, collected_at, raw_json FROM smart_records WHERE disk = ? ORDER BY collected_at DESC LIMIT ?`,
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
		r.CollectedAt, err = time.Parse(time.RFC3339, collectedAt)
		if err != nil {
			log.Printf("db: failed to parse collected_at %q: %v", collectedAt, err)
		}
		records = append(records, r)
	}
	return records, rows.Err()
}

// GetSmartRecordsMeta returns id and collected_at for the newest `limit`
// records of a disk, without loading the (potentially large) raw_json column.
func (d *DB) GetSmartRecordsMeta(disk string, limit int) ([]*SmartRecordMeta, error) {
	rows, err := d.conn.Query(
		`SELECT id, disk, collected_at FROM smart_records WHERE disk = ? ORDER BY collected_at DESC LIMIT ?`,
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
		r.CollectedAt, err = time.Parse(time.RFC3339, collectedAt)
		if err != nil {
			log.Printf("db: failed to parse collected_at %q: %v", collectedAt, err)
		}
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
	r.CollectedAt, err = time.Parse(time.RFC3339, collectedAt)
	if err != nil {
		log.Printf("db: failed to parse collected_at %q: %v", collectedAt, err)
	}
	return r, nil
}

func (d *DB) Close() error {
	return d.conn.Close()
}

func (d *DB) Ping() error {
	return d.conn.Ping()
}

// PruneOldRecords deletes records for a disk beyond the newest `keep` records.
// To avoid deleting one row per insert, pruning is amortised: it only runs
// when the record count exceeds keep + batch (batch = max(20, keep/10)), and
// then deletes all excess in a single statement.
// The COUNT and DELETE run inside the same transaction to avoid a race between
// concurrent writers.
func (d *DB) PruneOldRecords(disk string, keep int) error {
	batch := keep / 10
	if batch < 20 {
		batch = 20
	}

	tx, err := d.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck

	var count int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM smart_records WHERE disk = ?`, disk).Scan(&count); err != nil {
		return err
	}
	if count <= keep+batch {
		return nil
	}
	_, err = tx.Exec(`
		DELETE FROM smart_records
		WHERE disk = ? AND id NOT IN (
			SELECT id FROM smart_records WHERE disk = ? ORDER BY collected_at DESC LIMIT ?
		)`, disk, disk, keep)
	if err != nil {
		return err
	}
	return tx.Commit()
}
