package notify

import (
	"testing"

	"github.com/lyq1996/diskmon/internal/config"
)

func TestFactoryBuild_Webhook(t *testing.T) {
	senders, err := BuildSenders([]config.NotifyChannel{
		{
			ID:      "w1",
			Name:    "hook",
			Type:    "webhook",
			Enabled: true,
			Config: config.NotifyChannelConfig{
				Webhook: config.WebhookChannelConfig{URL: "https://example.com/hook"},
			},
		},
	})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(senders) != 1 {
		t.Fatalf("expected 1 sender, got %d", len(senders))
	}
	if senders[0].ChannelType() != "webhook" {
		t.Fatalf("unexpected channel type: %s", senders[0].ChannelType())
	}
}

func TestFactoryBuild_InvalidWebhook(t *testing.T) {
	_, err := BuildSenders([]config.NotifyChannel{
		{
			Type:    "webhook",
			Enabled: true,
			Config: config.NotifyChannelConfig{
				Webhook: config.WebhookChannelConfig{URL: "javascript:alert(1)"},
			},
		},
	})
	if err == nil {
		t.Fatalf("expected error")
	}
}

func TestFactoryBuild_InvalidWeCom(t *testing.T) {
	_, err := BuildSenders([]config.NotifyChannel{
		{
			Type:    "wecom_app",
			Enabled: true,
			Config: config.NotifyChannelConfig{
				WeComApp: config.WeComAppChannelConfig{CorpID: "", AgentID: 0, Secret: ""},
			},
		},
	})
	if err == nil {
		t.Fatalf("expected error")
	}
}

func TestFactoryBuild_SkipDisabled(t *testing.T) {
	senders, err := BuildSenders([]config.NotifyChannel{
		{
			Type:    "webhook",
			Enabled: false,
			Config: config.NotifyChannelConfig{
				Webhook: config.WebhookChannelConfig{URL: "https://example.com/hook"},
			},
		},
	})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(senders) != 0 {
		t.Fatalf("expected 0 sender, got %d", len(senders))
	}
}
