package db

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestStoreSmartRecordConcurrentWrites(t *testing.T) {
	database, err := New(filepath.Join(t.TempDir(), "nested", "diskmon.db"))
	if err != nil {
		t.Fatalf("new db: %v", err)
	}
	defer database.Close()

	const keep = 5
	disks := []string{"/dev/sda", "/dev/sdb", "/dev/sdc", "/dev/sdd"}
	const writesPerDisk = 40

	var wg sync.WaitGroup
	errCh := make(chan error, len(disks)*writesPerDisk)
	for _, disk := range disks {
		disk := disk
		for i := 0; i < writesPerDisk; i++ {
			i := i
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := database.StoreSmartRecord(disk, fmt.Sprintf(`{"disk":%q,"seq":%d}`, disk, i), keep); err != nil {
					errCh <- err
				}
			}()
		}
	}
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("store smart record: %v", err)
	}

	for _, disk := range disks {
		records, err := database.GetSmartRecords(disk, 100)
		if err != nil {
			t.Fatalf("get smart records for %s: %v", disk, err)
		}
		if len(records) > keep+20 {
			t.Fatalf("expected at most %d records for %s, got %d", keep+20, disk, len(records))
		}
	}
}

func TestGetLatestSmartRecordsAndAlertEvents(t *testing.T) {
	database, err := New(filepath.Join(t.TempDir(), "diskmon.db"))
	if err != nil {
		t.Fatalf("new db: %v", err)
	}
	defer database.Close()

	for i := 1; i <= 3; i++ {
		if err := database.InsertSmartRecord("/dev/sda", fmt.Sprintf(`{"seq":%d}`, i)); err != nil {
			t.Fatalf("insert sda #%d: %v", i, err)
		}
	}
	if err := database.InsertSmartRecord("/dev/sdb", `{"seq":99}`); err != nil {
		t.Fatalf("insert sdb: %v", err)
	}

	latest, err := database.GetLatestSmartRecord("/dev/sda")
	if err != nil || latest == nil {
		t.Fatalf("get latest sda: %v", err)
	}
	if latest.RawJSON != `{"seq":3}` {
		t.Fatalf("expected latest raw seq=3, got %s", latest.RawJSON)
	}

	batch, err := database.GetLatestSmartRecords([]string{"/dev/sda", "/dev/sdb", "/dev/sdc", "/dev/sda"})
	if err != nil {
		t.Fatalf("batch latest failed: %v", err)
	}
	if len(batch) != 2 {
		t.Fatalf("expected 2 disks in batch result, got %d", len(batch))
	}
	if batch["/dev/sda"].RawJSON != `{"seq":3}` || batch["/dev/sdb"].RawJSON != `{"seq":99}` {
		t.Fatalf("unexpected batch contents: %+v", batch)
	}

	recent, err := database.GetRecentSmartRecordsByDisk([]string{"/dev/sda"}, 2)
	if err != nil || len(recent["/dev/sda"]) != 2 {
		t.Fatalf("expected 2 recent records for sda, got %v err=%v", len(recent["/dev/sda"]), err)
	}

	if err := database.InsertAlertEvent(AlertEvent{
		Disk:      "/dev/sda",
		Rule:      "temperature",
		Severity:  "warning",
		Status:    "ALERT",
		Message:   "Temp high",
		CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("insert alert event: %v", err)
	}
	events, err := database.GetAlertEvents("/dev/sda", 10)
	if err != nil || len(events) != 1 || events[0].Rule != "temperature" {
		t.Fatalf("unexpected alert events: %+v err=%v", events, err)
	}
}
