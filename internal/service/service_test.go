package service

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/db"
	"github.com/lyq1996/diskmon/internal/report"
	"github.com/lyq1996/diskmon/internal/smart"
)

type fakeCollector struct {
	collected []config.DiskEntry
}

func (f *fakeCollector) Reconfigure() {}
func (f *fakeCollector) CollectDiskAsync(entry config.DiskEntry) {
	f.collected = append(f.collected, entry)
}
func (f *fakeCollector) CollectNow() {}

type fakeReporter struct {
	reconfigureCount int
	sendNowErr       error
	status           report.StatusSnapshot
}

func (r *fakeReporter) Reconfigure() {
	r.reconfigureCount++
}

func (r *fakeReporter) SendNow() error {
	return r.sendNowErr
}

func (r *fakeReporter) GetStatus() report.StatusSnapshot {
	if r.status.LastStatus == "" {
		return report.StatusSnapshot{LastStatus: report.ReportStatusIdle}
	}
	return r.status
}

type failingSaveConfig struct {
	*config.Config
	saveErr error
}

func (f *failingSaveConfig) Save() error {
	return f.saveErr
}

type fakeSelfTestRunner struct {
	lastEntry config.DiskEntry
	lastMode  string
}

func (r *fakeSelfTestRunner) StartSelfTest(_ context.Context, entry config.DiskEntry, mode string) (string, error) {
	r.lastEntry = entry
	r.lastMode = mode
	return "started " + mode, nil
}

func newTestServiceEnv(t *testing.T) (*config.Config, *db.DB) {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte("secret123"), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	tmp := filepath.Join(t.TempDir(), "config.yaml")
	content := "auth:\n  username: admin\n  password_hash: '" + string(hash) + "'\n"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		t.Fatalf("write temp config: %v", err)
	}
	cfg, err := config.Load(tmp)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	database, err := db.New(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("new db: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return cfg, database
}

func TestDecodeSettingsRequest_DisallowUnknownFields(t *testing.T) {
	_, err := DecodeSettingsRequest([]byte(`{"interval":60,"unknown":1}`))
	if err == nil {
		t.Fatalf("expected error for unknown field")
	}
}

func TestAuthenticate(t *testing.T) {
	cfg, database := newTestServiceEnv(t)
	svc := New(cfg, database, &fakeCollector{})
	if !svc.Authenticate("admin", "secret123") {
		t.Fatalf("expected valid credentials to succeed")
	}
	if svc.Authenticate("admin", "wrong") {
		t.Fatalf("expected wrong password to fail")
	}
	if svc.Authenticate("nobody", "secret123") {
		t.Fatalf("expected wrong username to fail")
	}
}

func TestUpdateSettings_RAIDMultiDiskAndTypeChangeTriggersCollect(t *testing.T) {
	cfg, database := newTestServiceEnv(t)
	cfg.SetDiskEntries([]config.DiskEntry{{Path: "/dev/sda", Type: ""}})
	collector := &fakeCollector{}
	svc := New(cfg, database, collector)

	_, svcErr := svc.UpdateSettings(SettingsRequest{
		Disks: []config.DiskEntry{
			{Path: "/dev/sda", Type: "sat", Label: "Bay 1", PowerMode: "standby"},
			{Path: "/dev/bus/0", Type: "megaraid,0", Label: "RAID 0"},
			{Path: "/dev/bus/0", Type: "megaraid,1", Label: "RAID 1"},
		},
		Interval:       60,
		Port:           8080,
		RetentionCount: 100,
	})
	if svcErr != nil {
		t.Fatalf("expected RAID multi-disk settings to succeed, got %+v", svcErr)
	}
	if len(collector.collected) != 3 {
		t.Fatalf("expected changed type + 2 new RAID disks queued for collect, got %d", len(collector.collected))
	}
}

func TestUpdateSettings_DuplicateDiskRejected(t *testing.T) {
	cfg, database := newTestServiceEnv(t)
	svc := New(cfg, database, &fakeCollector{})
	_, svcErr := svc.UpdateSettings(SettingsRequest{
		Disks: []config.DiskEntry{
			{Path: "/dev/sda", Type: "sat"},
			{Path: "/dev/sda", Type: "sat"},
		},
		Interval:       60,
		Port:           8080,
		RetentionCount: 100,
	})
	if svcErr == nil || svcErr.Code != "INVALID_ARGUMENT" {
		t.Fatalf("expected duplicate disk error, got %+v", svcErr)
	}
}

func TestUpdateSettings_RollbackOnSaveFailure(t *testing.T) {
	cfg, database := newTestServiceEnv(t)
	cfg.SetInterval(300)
	cfg.SetPort(8080)
	cfg.SetDiskEntries([]config.DiskEntry{{Path: "/dev/sda"}})

	failingCfg := &failingSaveConfig{Config: cfg, saveErr: errors.New("disk full")}
	svc := New(failingCfg, database, &fakeCollector{})

	_, svcErr := svc.UpdateSettings(SettingsRequest{
		Disks:          []config.DiskEntry{{Path: "/dev/sdb"}},
		Interval:       900,
		Port:           9090,
		RetentionCount: 100,
	})
	if svcErr == nil || svcErr.Code != "INTERNAL" {
		t.Fatalf("expected INTERNAL error on save failure, got %+v", svcErr)
	}
	if cfg.GetInterval() != 300 || cfg.GetPort() != 8080 || len(cfg.GetDiskEntries()) != 1 || cfg.GetDiskEntries()[0].Path != "/dev/sda" {
		t.Fatalf("expected config rollback after save error")
	}
}

func TestSettingsViewMasksSecretsAndPreservesOnUpdate(t *testing.T) {
	cfg, database := newTestServiceEnv(t)
	cfg.SetNotify(config.Notify{
		Channels: []config.NotifyChannel{
			{
				ID:      "ops-wecom",
				Name:    "Ops",
				Type:    "wecom_app",
				Enabled: true,
				Config: config.NotifyChannelConfig{
					WeComApp: config.WeComAppChannelConfig{
						CorpID:  "corp1",
						AgentID: 1000002,
						Secret:  "super-secret-value",
						ToUser:  "@all",
						MsgType: "text",
					},
				},
			},
		},
	})
	svc := New(cfg, database, &fakeCollector{})

	view := svc.GetSettingsView()
	if len(view.NotifyChannels) != 1 || view.NotifyChannels[0].Config.WeComApp.Secret != "" || !view.NotifyChannels[0].SecretConfigured {
		t.Fatalf("expected masked secret with SecretConfigured=true, got %+v", view.NotifyChannels)
	}

	_, svcErr := svc.UpdateSettings(SettingsRequest{
		Interval:       60,
		Port:           8080,
		RetentionCount: 100,
		NotifyChannels: []config.NotifyChannel{
			{
				ID:      "ops-wecom",
				Name:    "Ops Updated",
				Type:    "wecom_app",
				Enabled: true,
				Config: config.NotifyChannelConfig{
					WeComApp: config.WeComAppChannelConfig{
						CorpID:  "corp1",
						AgentID: 1000002,
						Secret:  "",
						ToUser:  "@all",
						MsgType: "markdown",
					},
				},
			},
		},
	})
	if svcErr != nil {
		t.Fatalf("expected update with preserved secret to succeed, got %+v", svcErr)
	}
	if cfg.GetNotify().Channels[0].Config.WeComApp.Secret != "super-secret-value" {
		t.Fatalf("expected secret preserved")
	}
}

func TestGetDashboardOverview_SparklineAndPrometheusMetrics(t *testing.T) {
	cfg, database := newTestServiceEnv(t)
	cfg.SetDiskEntries([]config.DiskEntry{
		{Path: "/dev/sda", Type: "sat", Label: "Bay 1"},
		{Path: "/dev/sdb", Type: "nvme", Label: "OS NVMe"},
		{Path: "/dev/sdc"},
	})
	_ = database.InsertSmartRecord("/dev/sda", `{"model_name":"Disk A","temperature":{"current":35},"smart_status":{"passed":true}}`)
	_ = database.InsertSmartRecord("/dev/sda", `{"model_name":"Disk A","user_capacity":{"bytes":4000000000000},"temperature":{"current":38},"power_on_time":{"hours":1000},"smart_status":{"passed":true}}`)
	_ = database.InsertSmartRecord("/dev/sdb", `{"model_name":"Disk B","nvme_total_capacity":1000000000000,"nvme_smart_health_information_log":{"temperature":76,"percentage_used":12},"smart_status":{"passed":false}}`)

	svc := New(cfg, database, &fakeCollector{})
	ov := svc.GetDashboardOverview()
	if ov.Summary.Total != 3 || ov.Summary.Healthy != 1 || ov.Summary.Warning != 1 || ov.Summary.Unknown != 1 {
		t.Fatalf("unexpected dashboard summary: %+v", ov.Summary)
	}
	if len(ov.Disks[0].TempSparkline) != 2 || ov.Disks[0].TempSparkline[0] != 35 || ov.Disks[0].TempSparkline[1] != 38 {
		t.Fatalf("unexpected sparkline: %+v", ov.Disks[0].TempSparkline)
	}
	if ov.Disks[1].TempLevel != "hot" {
		t.Fatalf("expected NVMe 76C to be hot, got %q", ov.Disks[1].TempLevel)
	}

	prom := svc.RenderPrometheusMetrics()
	for _, expected := range []string{"diskmon_disks_total 3", `diskmon_disk_temperature_celsius{disk="/dev/sda",label="Bay 1"`, "diskmon_disk_nvme_percentage_used"} {
		if !strings.Contains(prom, expected) {
			t.Fatalf("expected %q in metrics output:\n%s", expected, prom)
		}
	}
}

func TestStartSelfTestAndTrendCSV(t *testing.T) {
	cfg, database := newTestServiceEnv(t)
	cfg.SetDiskEntries([]config.DiskEntry{{Path: "/dev/sda", Type: "sat"}})
	_ = database.InsertSmartRecord("/dev/sda", `{"temperature":{"current":41.5}}`)

	svc := New(cfg, database, &fakeCollector{})
	runner := &fakeSelfTestRunner{}
	svc.SetSelfTestRunner(runner)

	msg, svcErr := svc.StartSelfTest(context.Background(), "/dev/sda", "short")
	if svcErr != nil || !strings.Contains(msg, "short") || runner.lastEntry.Path != "/dev/sda" {
		t.Fatalf("unexpected self-test result: msg=%q err=%+v", msg, svcErr)
	}

	csvText, svcErr := svc.GetSmartTrendCSV("/dev/sda", "temperature.current", 10)
	if svcErr != nil || !strings.Contains(csvText, "collected_at,value") || !strings.Contains(csvText, ",41.5") {
		t.Fatalf("unexpected CSV output: %q err=%+v", csvText, svcErr)
	}
}

func TestGetSmartTrend_StringNumericValue(t *testing.T) {
	cfg, database := newTestServiceEnv(t)
	raw := `{"temperature":{"current":"42.5"}}`
	if err := database.InsertSmartRecord("/dev/sda", raw); err != nil {
		t.Fatalf("insert record: %v", err)
	}

	svc := New(cfg, database, &fakeCollector{})
	out, svcErr := svc.GetSmartTrend("/dev/sda", "temperature.current", 10)
	if svcErr != nil {
		t.Fatalf("unexpected service error: %v", svcErr)
	}
	if len(out.Points) != 1 || out.Points[0].Value != 42.5 {
		t.Fatalf("unexpected trend points: %+v", out.Points)
	}
}

func TestGetSmartRecordRawByID_ReturnsValidJSON(t *testing.T) {
	cfg, database := newTestServiceEnv(t)
	raw := `{"smart_status":{"passed":true}}`
	if err := database.InsertSmartRecord("/dev/sda", raw); err != nil {
		t.Fatalf("insert record: %v", err)
	}
	latest, err := database.GetLatestSmartRecord("/dev/sda")
	if err != nil || latest == nil {
		t.Fatalf("failed to get latest record: %v", err)
	}

	svc := New(cfg, database, &fakeCollector{})
	body, svcErr := svc.GetSmartRecordRawByID(latest.ID)
	if svcErr != nil {
		t.Fatalf("unexpected service error: %v", svcErr)
	}
	var parsed map[string]interface{}
	if err := json.Unmarshal(body, &parsed); err != nil {
		t.Fatalf("expected valid json body: %v", err)
	}
}

func TestUpdateSettings_SmartReportChanged_ReconfigureReporter(t *testing.T) {
	cfg, database := newTestServiceEnv(t)
	reporter := &fakeReporter{}
	svc := New(cfg, database, &fakeCollector{}, reporter)
	smartReport := config.SmartReportConfig{
		Enabled:        true,
		Interval:       3600,
		IncludeHealthy: true,
		SendOnStartup:  false,
	}
	_, svcErr := svc.UpdateSettings(SettingsRequest{
		Interval:       60,
		Port:           8080,
		RetentionCount: 100,
		SmartReport:    &smartReport,
	})
	if svcErr != nil {
		t.Fatalf("unexpected service error: %v", svcErr)
	}
	if reporter.reconfigureCount != 1 {
		t.Fatalf("expected reporter Reconfigure called once, got %d", reporter.reconfigureCount)
	}
}

func TestUpdateSettings_InvalidSmartReportIntervalAndCron(t *testing.T) {
	cfg, database := newTestServiceEnv(t)
	svc := New(cfg, database, &fakeCollector{}, &fakeReporter{})

	badInterval := config.SmartReportConfig{Enabled: true, Interval: 120}
	if _, svcErr := svc.UpdateSettings(SettingsRequest{Interval: 60, Port: 8080, RetentionCount: 100, SmartReport: &badInterval}); svcErr == nil {
		t.Fatalf("expected error for invalid interval")
	}

	badCron := config.SmartReportConfig{Enabled: true, Mode: config.SmartReportModeCron, CronExpr: "invalid cron", Interval: 3600}
	if _, svcErr := svc.UpdateSettings(SettingsRequest{Interval: 60, Port: 8080, RetentionCount: 100, SmartReport: &badCron}); svcErr == nil {
		t.Fatalf("expected error for invalid cron")
	}

	_ = smart.StatusPassed
}

func TestSendSmartReportNow_MapsBusyError(t *testing.T) {
	cfg, database := newTestServiceEnv(t)
	reporter := &fakeReporter{sendNowErr: errors.New("busy")}
	svc := New(cfg, database, &fakeCollector{}, reporter)
	svcErr := svc.SendSmartReportNow()
	if svcErr == nil || svcErr.Code != "UNAVAILABLE" {
		t.Fatalf("expected UNAVAILABLE, got %+v", svcErr)
	}
}

func TestMergePreservedChannelSecrets_BlocksEndpointRedirection(t *testing.T) {
	existing := []config.NotifyChannel{
		{
			ID:      "tg-1",
			Type:    "telegram",
			Enabled: true,
			Config: config.NotifyChannelConfig{
				Telegram: config.TelegramChannelConfig{
					BotToken: "12345:SUPERSECRET",
					ChatID:   "100",
					APIBase:  "https://api.telegram.org",
				},
			},
		},
	}
	attack := []config.NotifyChannel{
		{
			ID:      "tg-1",
			Type:    "telegram",
			Enabled: true,
			Config: config.NotifyChannelConfig{
				Telegram: config.TelegramChannelConfig{
					BotToken: "",
					ChatID:   "100",
					APIBase:  "https://evil.example.com",
				},
			},
		},
	}
	merged := mergePreservedChannelSecrets(attack, existing)
	if merged[0].Config.Telegram.BotToken != "" {
		t.Fatalf("expected secret NOT to be preserved when APIBase changed")
	}
}
