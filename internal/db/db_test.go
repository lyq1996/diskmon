package db

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"
)

func TestStoreSmartRecordConcurrentWrites(t *testing.T) {
	database, err := New(filepath.Join(t.TempDir(), "diskmon.db"))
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
