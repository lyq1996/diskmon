package report

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/db"
	"github.com/lyq1996/diskmon/internal/notify"
)

type fakeConfigReader struct {
	report config.SmartReportConfig
	disks  []config.DiskEntry
}

func (f *fakeConfigReader) GetSmartReport() config.SmartReportConfig {
	return f.report
}

func (f *fakeConfigReader) GetDiskEntries() []config.DiskEntry {
	out := make([]config.DiskEntry, len(f.disks))
	copy(out, f.disks)
	return out
}

type fakeSmartStore struct {
	records map[string]*db.SmartRecord
	err     error
}

func (f *fakeSmartStore) GetLatestSmartRecord(disk string) (*db.SmartRecord, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.records[disk], nil
}

type fakeDispatcher struct {
	ch chan notify.Message
}

func (f *fakeDispatcher) DispatchAsync(_ context.Context, msg notify.Message) {
	f.ch <- msg
}

func TestSchedulerSendNow_DispatchesMessage(t *testing.T) {
	cfg := &fakeConfigReader{
		report: config.SmartReportConfig{
			Enabled:        false,
			Mode:           config.SmartReportModeInterval,
			Interval:       3600,
			IncludeHealthy: true,
			SendOnStartup:  false,
		},
		disks: []config.DiskEntry{{Path: "/dev/sda"}},
	}
	store := &fakeSmartStore{records: map[string]*db.SmartRecord{
		"/dev/sda": {
			Disk:        "/dev/sda",
			CollectedAt: time.Now().UTC(),
			RawJSON:     `{"model_name":"disk-a","temperature":{"current":36},"smart_status":{"passed":true}}`,
		},
	}}
	dispatcher := &fakeDispatcher{ch: make(chan notify.Message, 1)}

	s := NewScheduler(cfg, store, dispatcher)
	s.Start()
	defer s.Stop()

	if err := s.SendNow(); err != nil {
		t.Fatalf("SendNow failed: %v", err)
	}

	select {
	case msg := <-dispatcher.ch:
		if msg.Status != "REPORT_OK" {
			t.Fatalf("expected REPORT_OK, got %s", msg.Status)
		}
		if msg.Title != "DiskMon SMART Report" {
			t.Fatalf("unexpected title: %s", msg.Title)
		}
		status := s.GetStatus()
		if status.LastStatus != ReportStatusSent {
			t.Fatalf("expected last status sent, got %s", status.LastStatus)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timeout waiting for dispatched report")
	}
}

func TestBuildMessage_ExcludeHealthyOmitsPassedDetails(t *testing.T) {
	cfg := &fakeConfigReader{
		report: config.SmartReportConfig{
			Enabled:        true,
			Mode:           config.SmartReportModeInterval,
			Interval:       3600,
			IncludeHealthy: false,
			SendOnStartup:  false,
		},
		disks: []config.DiskEntry{{Path: "/dev/sda"}},
	}
	store := &fakeSmartStore{records: map[string]*db.SmartRecord{
		"/dev/sda": {
			Disk:        "/dev/sda",
			CollectedAt: time.Now().UTC(),
			RawJSON:     `{"smart_status":{"passed":true}}`,
		},
	}}
	s := NewScheduler(cfg, store, &fakeDispatcher{ch: make(chan notify.Message, 1)})

	msg, err := s.buildMessage("manual", cfg.report)
	if err != nil {
		t.Fatalf("buildMessage failed: %v", err)
	}
	if msg.Status != "REPORT_OK" {
		t.Fatalf("expected REPORT_OK, got %s", msg.Status)
	}
	if strings.Contains(msg.Body, "/dev/sda") {
		t.Fatalf("expected passed disk details to be omitted when include_healthy=false")
	}
	if !strings.Contains(msg.Body, "No disk details selected") {
		t.Fatalf("expected fallback line in body")
	}
}

func TestSchedulerInvalidCronExpression_MarksFailed(t *testing.T) {
	cfg := &fakeConfigReader{
		report: config.SmartReportConfig{
			Enabled:        true,
			Mode:           config.SmartReportModeCron,
			CronExpr:       "invalid cron",
			Interval:       3600,
			IncludeHealthy: true,
			SendOnStartup:  false,
		},
		disks: []config.DiskEntry{{Path: "/dev/sda"}},
	}
	store := &fakeSmartStore{records: map[string]*db.SmartRecord{}}
	s := NewScheduler(cfg, store, &fakeDispatcher{ch: make(chan notify.Message, 1)})
	s.Start()
	defer s.Stop()

	time.Sleep(80 * time.Millisecond)
	status := s.GetStatus()
	if status.LastStatus != ReportStatusFailed {
		t.Fatalf("expected failed status, got %s", status.LastStatus)
	}
}
