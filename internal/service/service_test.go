package service

import (
	"encoding/json"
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

func TestGetSmartTrend_StringNumericValue(t *testing.T) {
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

	raw := `{"temperature":{"current":"42.5"}}`
	if err := database.InsertSmartRecord("/dev/sda", raw); err != nil {
		t.Fatalf("insert record: %v", err)
	}

	svc := New(cfg, database, fakeCollector{})
	out, svcErr := svc.GetSmartTrend("/dev/sda", "temperature.current", 10)
	if svcErr != nil {
		t.Fatalf("unexpected service error: %v", svcErr)
	}
	if len(out.Points) != 1 {
		t.Fatalf("expected 1 point, got %d", len(out.Points))
	}
	if out.Points[0].Value != 42.5 {
		t.Fatalf("expected 42.5, got %v", out.Points[0].Value)
	}
}

func TestGetSmartRecordRawByID_ReturnsValidJSON(t *testing.T) {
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

	raw := `{"smart_status":{"passed":true}}`
	if err := database.InsertSmartRecord("/dev/sda", raw); err != nil {
		t.Fatalf("insert record: %v", err)
	}
	latest, err := database.GetLatestSmartRecord("/dev/sda")
	if err != nil || latest == nil {
		t.Fatalf("failed to get latest record: %v", err)
	}

	svc := New(cfg, database, fakeCollector{})
	body, svcErr := svc.GetSmartRecordRawByID(latest.ID)
	if svcErr != nil {
		t.Fatalf("unexpected service error: %v", svcErr)
	}
	var parsed map[string]interface{}
	if err := json.Unmarshal(body, &parsed); err != nil {
		t.Fatalf("expected valid json body: %v", err)
	}
}
