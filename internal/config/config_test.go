package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfigLoadSaveSnapshotAndDeepCopy(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "sub", "config.yaml")
	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("load default config: %v", err)
	}
	if err := cfg.ValidateAuth(); err == nil {
		t.Fatalf("expected missing auth error on default config")
	}

	cfg.SetAuth(Auth{Username: "admin", PasswordHash: "hash1"})
	cfg.SetHost("127.0.0.1")
	cfg.SetPort(9090)
	cfg.SetInterval(300)
	cfg.SetDiskEntries([]DiskEntry{
		{Path: "/dev/sda", Type: "sat", Label: "Bay 1", PowerMode: "standby"},
		{Path: "/dev/bus/0", Type: "megaraid,0", Label: "RAID 0"},
		{Path: "/dev/bus/0", Type: "megaraid,1", Label: "RAID 1"},
	})
	cfg.SetNotify(Notify{
		Channels: []NotifyChannel{
			{ID: "ch1", Name: "Hook", Type: "webhook", Enabled: true, Config: NotifyChannelConfig{
				Webhook: WebhookChannelConfig{URL: "https://example.com/a"},
			}},
		},
	})

	if cfg.GetDiskEntries()[0].StorageKey() != "/dev/sda" {
		t.Fatalf("unexpected non-raid storage key: %s", cfg.GetDiskEntries()[0].StorageKey())
	}
	if cfg.GetDiskEntries()[1].StorageKey() != "/dev/bus/0::megaraid,0" {
		t.Fatalf("unexpected raid storage key: %s", cfg.GetDiskEntries()[1].StorageKey())
	}
	if cfg.GetDiskEntries()[2].StorageKey() != "/dev/bus/0::megaraid,1" {
		t.Fatalf("unexpected raid storage key: %s", cfg.GetDiskEntries()[2].StorageKey())
	}

	gotNotify := cfg.GetNotify()
	gotNotify.Channels[0].Name = "mutated"
	if cfg.GetNotify().Channels[0].Name != "Hook" {
		t.Fatalf("GetNotify returned aliased slice")
	}

	snap := cfg.Snapshot()
	cfg.SetPort(1234)
	cfg.SetDiskEntries(nil)
	cfg.Restore(snap)
	if cfg.GetPort() != 9090 || len(cfg.GetDiskEntries()) != 3 {
		t.Fatalf("Restore did not revert state: port=%d disks=%d", cfg.GetPort(), len(cfg.GetDiskEntries()))
	}

	if err := cfg.Save(); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	info, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("stat saved config: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions, got %o", info.Mode().Perm())
	}

	reloaded, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("reload saved config: %v", err)
	}
	if reloaded.GetPort() != 9090 || reloaded.GetHost() != "127.0.0.1" || len(reloaded.GetDiskEntries()) != 3 {
		t.Fatalf("reloaded config mismatch: %+v", reloaded)
	}

	reloaded.SetMetrics(MetricsConfig{Enabled: false, Public: false, Token: ""})
	if err := reloaded.Save(); err != nil {
		t.Fatalf("Save disabled metrics failed: %v", err)
	}
	reloaded2, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("reload disabled metrics failed: %v", err)
	}
	if reloaded2.GetMetrics().Enabled {
		t.Fatalf("expected disabled metrics to remain false after YAML round-trip")
	}
	if (DiskEntry{Path: "/dev/bus/0", Type: "MegaRAID,0"}).StorageKey() != "/dev/bus/0::megaraid,0" {
		t.Fatalf("expected case-insensitive RAID StorageKey normalization")
	}
}

func TestNormalizeSmartReport(t *testing.T) {
	got := NormalizeSmartReport(SmartReportConfig{Mode: "INVALID", Interval: -1, CronExpr: " "})
	if got.Mode != SmartReportModeInterval {
		t.Fatalf("expected interval mode, got %s", got.Mode)
	}
	if got.Interval != DefaultReportInterval {
		t.Fatalf("expected default interval %d, got %d", DefaultReportInterval, got.Interval)
	}
	if got.CronExpr != DefaultSmartReportCron {
		t.Fatalf("expected default cron %q, got %q", DefaultSmartReportCron, got.CronExpr)
	}
}
