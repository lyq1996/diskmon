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

type fakeSyncDispatcher struct {
	summary notify.DispatchSummary
	done    chan notify.Message
}

func (f *fakeSyncDispatcher) DispatchAsync(_ context.Context, msg notify.Message) {
	if f.done != nil {
		f.done <- msg
	}
}

func (f *fakeSyncDispatcher) DispatchSync(_ context.Context, msg notify.Message) notify.DispatchSummary {
	if f.done != nil {
		f.done <- msg
	}
	return f.summary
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
		disks: []config.DiskEntry{{Path: "/dev/sda", Label: "Bay 1"}},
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
		if !strings.Contains(msg.Body, "Bay 1") {
			t.Fatalf("expected label in report body, got %s", msg.Body)
		}
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			if s.GetStatus().LastStatus == ReportStatusSent {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		status := s.GetStatus()
		if status.LastStatus != ReportStatusSent {
			t.Fatalf("expected last status sent, got %s", status.LastStatus)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timeout waiting for dispatched report")
	}
}

func TestSchedulerSyncDispatcher_AccurateStatusMapping(t *testing.T) {
	cfg := &fakeConfigReader{
		report: config.SmartReportConfig{
			Enabled:        true,
			Mode:           config.SmartReportModeCron,
			CronExpr:       "0 9 * * *",
			Interval:       3600,
			IncludeHealthy: true,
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

	t.Run("skipped when no active channels", func(t *testing.T) {
		disp := &fakeSyncDispatcher{summary: notify.DispatchSummary{ActiveSenders: 0}, done: make(chan notify.Message, 1)}
		s := NewScheduler(cfg, store, disp)
		s.sendReport("manual", cfg.report)
		st := s.GetStatus()
		if st.LastStatus != ReportStatusSkipped {
			t.Fatalf("expected skipped, got %s", st.LastStatus)
		}
	})

	t.Run("failed when all channels fail", func(t *testing.T) {
		disp := &fakeSyncDispatcher{
			summary: notify.DispatchSummary{ActiveSenders: 1, Failed: 1, Errors: []string{"hook: 500"}},
			done:    make(chan notify.Message, 1),
		}
		s := NewScheduler(cfg, store, disp)
		s.sendReport("manual", cfg.report)
		st := s.GetStatus()
		if st.LastStatus != ReportStatusFailed || !strings.Contains(st.LastError, "hook: 500") {
			t.Fatalf("expected failed status with error, got %+v", st)
		}
	})

	t.Run("cron sets next run timestamp", func(t *testing.T) {
		disp := &fakeSyncDispatcher{summary: notify.DispatchSummary{ActiveSenders: 1, Succeeded: 1}}
		s := NewScheduler(cfg, store, disp)
		s.Start()
		defer s.Stop()
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			if !s.GetStatus().NextRunAt.IsZero() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("expected NextRunAt to be populated for active cron schedule")
	})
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

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if s.GetStatus().LastStatus == ReportStatusFailed {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("expected failed status, got %s", s.GetStatus().LastStatus)
}

func TestSchedulerReconfigureAndStop_NoDoubleClosePanic(t *testing.T) {
	cfg := &fakeConfigReader{
		report: config.SmartReportConfig{
			Enabled:        true,
			Mode:           config.SmartReportModeInterval,
			Interval:       3600,
			IncludeHealthy: true,
		},
		disks: []config.DiskEntry{{Path: "/dev/sda"}},
	}
	s := NewScheduler(cfg, &fakeSmartStore{records: map[string]*db.SmartRecord{}}, &fakeDispatcher{ch: make(chan notify.Message, 2)})
	s.Start()
	s.Reconfigure()
	time.Sleep(50 * time.Millisecond)
	s.Stop()
}

func TestValidateCronExpr_RejectsTooFrequentSchedules(t *testing.T) {
	if err := ValidateCronExpr("@every 1s"); err == nil {
		t.Fatalf("expected @every 1s to be rejected")
	}
	if err := ValidateCronExpr("* * * * *"); err == nil {
		t.Fatalf("expected every-minute cron to be rejected")
	}
	if err := ValidateCronExpr("0 9 * * *"); err != nil {
		t.Fatalf("expected daily cron to pass, got %v", err)
	}
}
