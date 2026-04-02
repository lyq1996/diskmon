package notify

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/logx"
)

type Builder func(ch config.NotifyChannel) (Sender, error)

type Factory struct {
	builders map[string]Builder
}

func NewFactory() *Factory {
	f := &Factory{builders: map[string]Builder{}}
	f.Register("webhook", buildWebhookSender)
	f.Register("wecom_app", buildWeComSender)
	return f
}

func (f *Factory) Register(typ string, b Builder) {
	f.builders[strings.ToLower(strings.TrimSpace(typ))] = b
}

func (f *Factory) Build(channels []config.NotifyChannel) ([]Sender, error) {
	out := make([]Sender, 0, len(channels))
	logx.Debugf("notify: factory build start channels=%d", len(channels))
	for i, ch := range channels {
		if !ch.Enabled {
			logx.Debugf("notify: factory skip disabled channel index=%d id=%s name=%s type=%s", i, ch.ID, ch.Name, ch.Type)
			continue
		}
		typ := strings.ToLower(strings.TrimSpace(ch.Type))
		builder, ok := f.builders[typ]
		if !ok {
			logx.Warnf("notify: factory unsupported channel index=%d id=%s type=%s", i, ch.ID, ch.Type)
			return nil, fmt.Errorf("channel[%d] unsupported type %q", i, ch.Type)
		}
		sender, err := builder(ch)
		if err != nil {
			logx.Warnf("notify: factory build failed index=%d id=%s type=%s err=%v", i, ch.ID, ch.Type, err)
			return nil, fmt.Errorf("channel[%d] %s: %w", i, typ, err)
		}
		logx.Debugf("notify: factory build ok index=%d channel_id=%s channel_type=%s", i, sender.ChannelID(), sender.ChannelType())
		out = append(out, sender)
	}
	logx.Debugf("notify: factory build done active_senders=%d", len(out))
	return out, nil
}

func validateWebhookURL(raw string) error {
	u, err := url.ParseRequestURI(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("url must be a valid http/https URL")
	}
	return nil
}

func validateWeComConfig(cfg config.WeComAppChannelConfig) error {
	if strings.TrimSpace(cfg.CorpID) == "" {
		return fmt.Errorf("corp_id is required")
	}
	if cfg.AgentID <= 0 {
		return fmt.Errorf("agent_id must be > 0")
	}
	if strings.TrimSpace(cfg.Secret) == "" {
		return fmt.Errorf("secret is required")
	}
	return nil
}

func channelIdentity(ch config.NotifyChannel, fallback string) (string, string) {
	id := strings.TrimSpace(ch.ID)
	if id == "" {
		id = fallback
	}
	name := strings.TrimSpace(ch.Name)
	if name == "" {
		name = id
	}
	return id, name
}
