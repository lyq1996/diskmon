package logx

import (
	"path/filepath"
	"sync"
	"testing"
)

func TestInitSetLevelTailAndConcurrentLogging(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "nested", "diskmon.log")
	if err := Init("debug", logPath); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				Debugf("worker=%d iter=%d", id, j)
				Infof("worker=%d iter=%d", id, j)
			}
		}(i)
	}
	if err := SetLevel("warn"); err != nil {
		t.Fatalf("SetLevel failed: %v", err)
	}
	if err := Init("info", filepath.Join(t.TempDir(), "reinit.log")); err != nil {
		t.Fatalf("re-Init failed: %v", err)
	}
	wg.Wait()

	lines, err := ReadTailLines(logPath, 5)
	if err != nil {
		t.Fatalf("ReadTailLines failed: %v", err)
	}
	if len(lines) == 0 || len(lines) > 5 {
		t.Fatalf("unexpected tail line count: %d", len(lines))
	}
}

func TestInitInvalidLevel(t *testing.T) {
	if err := Init("not-a-level", filepath.Join(t.TempDir(), "x.log")); err == nil {
		t.Fatalf("expected error for invalid log level")
	}
}
