package smart

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/db"
)

type fakeConfigReader struct {
	mu        sync.RWMutex
	disks     []config.DiskEntry
	interval  int
	retention int
	alerts    config.AlertConfig
}

func (f *fakeConfigReader) GetDiskEntries() []config.DiskEntry {
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := make([]config.DiskEntry, len(f.disks))
	copy(out, f.disks)
	return out
}

func (f *fakeConfigReader) GetInterval() int {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.interval
}

func (f *fakeConfigReader) GetRetentionCount() int {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.retention
}

func (f *fakeConfigReader) GetAlerts() config.AlertConfig {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return config.NormalizeAlertConfig(f.alerts)
}

type memSmartStore struct {
	mu      sync.Mutex
	records map[string][]string
	alerts  []db.AlertEvent
}

func (m *memSmartStore) StoreSmartRecord(disk, rawJSON string, _ int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.records == nil {
		m.records = make(map[string][]string)
	}
	m.records[disk] = append(m.records[disk], rawJSON)
	return nil
}

func (m *memSmartStore) InsertAlertEvent(ev db.AlertEvent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.alerts = append(m.alerts, ev)
	return nil
}

func (m *memSmartStore) count(disk string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.records[disk])
}

type fakeRunner struct {
	fn func(ctx context.Context, entry config.DiskEntry) ([]byte, error)
}

func (f fakeRunner) Run(ctx context.Context, entry config.DiskEntry) ([]byte, error) {
	return f.fn(ctx, entry)
}

type spyNotifier struct {
	mu        sync.Mutex
	failed    []string
	recovered []string
	alerts    []string
}

func (s *spyNotifier) NotifyFailed(disk string) {
	s.mu.Lock()
	s.failed = append(s.failed, disk)
	s.mu.Unlock()
}

func (s *spyNotifier) NotifyRecovered(disk string) {
	s.mu.Lock()
	s.recovered = append(s.recovered, disk)
	s.mu.Unlock()
}

func (s *spyNotifier) NotifyAlert(disk, status, title, _ string) {
	s.mu.Lock()
	s.alerts = append(s.alerts, disk+":"+status+":"+title)
	s.mu.Unlock()
}

type fakeScanRunner struct {
	out []byte
	err error
}

func (f fakeScanRunner) Scan(_ context.Context) ([]byte, error) {
	return f.out, f.err
}

func TestParseSummary_ATA_NVMe_SCSI_Fallbacks(t *testing.T) {
	ataRaw := []byte(`{
		"model_name": "ST4000VN008",
		"serial_number": "ZDH12345",
		"device": {"protocol": "ATA"},
		"user_capacity": {"bytes": 4000787030016},
		"smart_status": {"passed": true},
		"ata_smart_attributes": {
			"table": [
				{"id": 5, "raw": {"value": 3}},
				{"id": 9, "raw": {"value": 12345}},
				{"id": 194, "raw": {"value": 37}}
			]
		}
	}`)
	s, err := ParseSummary(ataRaw)
	if err != nil {
		t.Fatalf("ParseSummary ATA failed: %v", err)
	}
	if s.Model != "ST4000VN008" || s.Capacity != "4 TB" || s.Temperature != "37°C" || s.Health != HealthGood {
		t.Fatalf("unexpected ATA summary: %+v", s)
	}
	if s.PowerOnHours == nil || *s.PowerOnHours != 12345 {
		t.Fatalf("expected fallback power_on_hours=12345, got %v", s.PowerOnHours)
	}
	if s.ReallocatedSectors == nil || *s.ReallocatedSectors != 3 {
		t.Fatalf("expected reallocated=3, got %v", s.ReallocatedSectors)
	}

	scsiRaw := []byte(`{
		"scsi_model_name": "SEAGATE ST4000NM0023",
		"scsi_grown_defect_list": 2,
		"scsi_temperature": {"current": 34},
		"smart_status": {"passed": true}
	}`)
	sc, err := ParseSummary(scsiRaw)
	if err != nil {
		t.Fatalf("ParseSummary SCSI failed: %v", err)
	}
	if sc.Model != "SEAGATE ST4000NM0023" || sc.Temperature != "34°C" || sc.SCSIGrownDefects == nil || *sc.SCSIGrownDefects != 2 {
		t.Fatalf("unexpected SCSI summary: %+v", sc)
	}
}

func TestCollector_ExitStatusOpenErrorNotStoredAndStandbySkipped(t *testing.T) {
	cfg := &fakeConfigReader{
		disks: []config.DiskEntry{
			{Path: "/dev/sda", PowerMode: "standby"},
			{Path: "/dev/sdb"},
		},
		interval:  3600,
		retention: 100,
		alerts:    config.DefaultAlertConfig(),
	}
	store := &memSmartStore{}
	runner := fakeRunner{fn: func(_ context.Context, entry config.DiskEntry) ([]byte, error) {
		if entry.Path == "/dev/sda" {
			return []byte(`{"smartctl":{"exit_status":2,"messages":[{"string":"Device is in STANDBY mode, exit(2)"}]}}`), nil
		}
		return []byte(`{"smartctl":{"exit_status":2,"messages":[{"string":"Smartctl open device: /dev/sdb failed: Permission denied"}]}}`), nil
	}}

	c := NewCollector(cfg, store, nil, WithCommandRunner(runner))
	c.collect()

	if store.count("/dev/sda") != 0 || store.count("/dev/sdb") != 0 {
		t.Fatalf("expected neither standby nor open-error stub to be stored in DB")
	}
	states := c.GetDiskStates()
	if !states["/dev/sda"].Standby {
		t.Fatalf("expected /dev/sda marked Standby")
	}
	if states["/dev/sdb"].ConsecutiveErrors != 1 {
		t.Fatalf("expected /dev/sdb ConsecutiveErrors=1, got %+v", states["/dev/sdb"])
	}
}

func TestCollector_TempAndCounterIncreaseAlerts(t *testing.T) {
	alertsCfg := config.DefaultAlertConfig()
	alertsCfg.TempWarnC = 45
	alertsCfg.TempCritC = 55
	alertsCfg.AlertOnAttrIncrease = true

	cfg := &fakeConfigReader{
		disks:     []config.DiskEntry{{Path: "/dev/bus/0", Type: "megaraid,0", Label: "Bay 1"}},
		interval:  3600,
		retention: 50,
		alerts:    alertsCfg,
	}
	store := &memSmartStore{}
	notifier := &spyNotifier{}
	var step int32

	runner := fakeRunner{fn: func(_ context.Context, _ config.DiskEntry) ([]byte, error) {
		n := atomic.AddInt32(&step, 1)
		if n == 1 {
			return []byte(`{"temperature":{"current":38},"smart_status":{"passed":true},"ata_smart_attributes":{"table":[{"id":5,"raw":{"value":1}}]}}`), nil
		}
		return []byte(`{"temperature":{"current":58},"smart_status":{"passed":true},"ata_smart_attributes":{"table":[{"id":5,"raw":{"value":4}}]}}`), nil
	}}

	c := NewCollector(cfg, store, notifier, WithCommandRunner(runner), WithNotifyCooldown(time.Hour))
	c.collect()
	c.collect()

	if store.count("/dev/bus/0::megaraid,0") != 2 {
		t.Fatalf("expected composite RAID key stored twice, got %d", store.count("/dev/bus/0::megaraid,0"))
	}
	if len(notifier.alerts) < 2 {
		t.Fatalf("expected temperature and counter increase alerts, got %+v", notifier.alerts)
	}
	if len(store.alerts) < 2 {
		t.Fatalf("expected alert events persisted, got %d", len(store.alerts))
	}
}

func TestCollector_AlertCooldownAndRecovery(t *testing.T) {
	cfg := &fakeConfigReader{
		disks:     []config.DiskEntry{{Path: "/dev/sda"}},
		interval:  3600,
		retention: 50,
		alerts:    config.DefaultAlertConfig(),
	}
	store := &memSmartStore{}
	notifier := &spyNotifier{}
	var failMode atomic.Bool
	failMode.Store(true)

	runner := fakeRunner{fn: func(_ context.Context, _ config.DiskEntry) ([]byte, error) {
		if failMode.Load() {
			return []byte(`{"smart_status":{"passed":false}}`), nil
		}
		return []byte(`{"smart_status":{"passed":true}}`), nil
	}}

	c := NewCollector(cfg, store, notifier, WithCommandRunner(runner), WithNotifyCooldown(time.Hour))

	c.collect()
	c.collect()
	if len(notifier.failed) != 1 {
		t.Fatalf("expected 1 failed alert due to cooldown, got %d", len(notifier.failed))
	}

	failMode.Store(false)
	c.collect()
	if len(notifier.recovered) != 1 {
		t.Fatalf("expected 1 recovered alert, got %d", len(notifier.recovered))
	}

	failMode.Store(true)
	c.collect()
	if len(notifier.failed) != 2 {
		t.Fatalf("expected 2nd failed alert after recovery, got %d", len(notifier.failed))
	}
}

func TestScanner_ParsesDevices(t *testing.T) {
	raw := []byte(`{"devices":[{"name":"/dev/sda","type":"sat","protocol":"ATA","info_name":"/dev/sda [SAT]"}]}`)
	scanner := NewScanner(fakeScanRunner{out: raw}, func(devPath string) string {
		if devPath == "/dev/sda" {
			return "/dev/disk/by-id/ata-TEST"
		}
		return ""
	})
	found, err := scanner.Scan(context.Background())
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	if len(found) != 1 || found[0].ByIDPath != "/dev/disk/by-id/ata-TEST" || found[0].Type != "sat" {
		t.Fatalf("unexpected scan results: %+v", found)
	}
}

func TestValidateSelfTestMode(t *testing.T) {
	if m, err := ValidateSelfTestMode("SHORT"); err != nil || m != "short" {
		t.Fatalf("expected short, got %q err=%v", m, err)
	}
	if _, err := ValidateSelfTestMode("invalid"); err == nil {
		t.Fatalf("expected error for invalid mode")
	}
	if _, err := ValidateSelfTestMode(""); err == nil {
		t.Fatalf("expected error for empty mode")
	}
	_ = errors.New("unused check")
}
