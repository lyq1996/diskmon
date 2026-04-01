package service

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/db"
)

type fakeCollector struct{}

func (fakeCollector) Reconfigure()                       {}
func (fakeCollector) CollectDiskAsync(config.DiskEntry) {}
func (fakeCollector) CollectNow()                        {}

func TestDecodeSettingsRequest_DisallowUnknownFields(t *testing.T) {
	_, err := DecodeSettingsRequest([]byte(`{"interval":60,"unknown":1}`))
	if err == nil {
		t.Fatalf("expected error for unknown field")
	}
}

func TestUpdateSettings_InvalidWebhook(t *testing.T) {
	tmp := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(tmp, []byte("auth:\n  username: admin\n  password_hash: '$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy'\n"), 0o600); err != nil {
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
	defer database.Close()

	svc := New(cfg, database, fakeCollector{})
	_, svcErr := svc.UpdateSettings(SettingsRequest{
		Interval:       60,
		Port:           8080,
		RetentionCount: 100,
		WebhookURL:     "javascript:alert(1)",
	})
	if svcErr == nil {
		t.Fatalf("expected service error")
	}
	if svcErr.Code != "INVALID_ARGUMENT" {
		t.Fatalf("unexpected code: %s", svcErr.Code)
	}
}
