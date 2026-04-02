package db

import (
	"database/sql"
	"sync"
	"time"

	"github.com/lyq1996/diskmon/internal/logx"
	_ "modernc.org/sqlite"
)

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

// SmartRecordMeta is a lightweight version of SmartRecord that omits raw_json.
// Use it wherever only the record identity and timestamp are needed.
type SmartRecordMeta struct {
	ID          int64
	Disk        string
	CollectedAt time.Time
}

func New(path string) (*DB, error) {
	logx.Infof("db: open start path=%s", path)
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		logx.Errorf("db: open failed path=%s err=%v", path, err)
		return nil, err
	}
	if _, err := conn.Exec(`PRAGMA journal_mode = WAL;`); err != nil {
		conn.Close()
		return nil, err
	}
	if _, err := conn.Exec(`PRAGMA synchronous = NORMAL;`); err != nil {
		conn.Close()
		return nil, err
	}
	if _, err := conn.Exec(`PRAGMA busy_timeout = 5000;`); err != nil {
		conn.Close()
		return nil, err
	}
	d := &DB{conn: conn}
	if err := d.migrate(); err != nil {
		conn.Close()
		logx.Errorf("db: migrate failed path=%s err=%v", path, err)
		return nil, err
	}
	logx.Infof("db: open done path=%s", path)
	return d, nil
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
		CREATE INDEX IF NOT EXISTS idx_smart_records_disk ON smart_records(disk);
		CREATE INDEX IF NOT EXISTS idx_smart_records_collected_at ON smart_records(collected_at);
	`)
	if err != nil {
		logx.Errorf("db: migrate failed err=%v", err)
		return err
	}
	logx.Debugf("db: migrate done")
	return err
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
	defer tx.Rollback() //nolint:errcheck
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
		logx.Warnf("db: failed to parse collected_at value=%q err=%v", collectedAt, err)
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
			logx.Warnf("db: failed to parse collected_at value=%q err=%v", collectedAt, err)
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
			logx.Warnf("db: failed to parse collected_at value=%q err=%v", collectedAt, err)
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
		logx.Warnf("db: failed to parse collected_at value=%q err=%v", collectedAt, err)
	}
	return r, nil
}

func (d *DB) Close() error {
	logx.Infof("db: close")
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
	logx.Debugf("db: PruneOldRecords start disk=%s keep=%d", disk, keep)
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	tx, err := d.conn.Begin()
	if err != nil {
		logx.Errorf("db: PruneOldRecords begin tx failed disk=%s keep=%d err=%v", disk, keep, err)
		return err
	}
	defer tx.Rollback() //nolint:errcheck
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

// StoreSmartRecord writes a SMART record and prunes old rows in a single
// serialized transaction. This is the hot path used by collectors so multiple
// disks can collect in parallel without racing sqlite writes.
func (d *DB) StoreSmartRecord(disk, rawJSON string, keep int) error {
	logx.Debugf("db: StoreSmartRecord start disk=%s bytes=%d keep=%d", disk, len(rawJSON), keep)
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	tx, err := d.conn.Begin()
	if err != nil {
		logx.Errorf("db: StoreSmartRecord begin tx failed disk=%s err=%v", disk, err)
		return err
	}
	defer tx.Rollback() //nolint:errcheck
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
			SELECT id FROM smart_records WHERE disk = ? ORDER BY collected_at DESC LIMIT ?
		)`, disk, disk, keep)
	if err != nil {
		logx.Errorf("db: pruneOldRecords delete failed disk=%s keep=%d err=%v", disk, keep, err)
		return err
	}
	logx.Infof("db: pruneOldRecords deleted old records disk=%s count=%d keep=%d", disk, count, keep)
	return nil
}
