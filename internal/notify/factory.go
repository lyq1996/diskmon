package notify

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/logx"
)

const maxNotifyRespBytes = 64 * 1024

func newNoRedirectHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

type Builder func(ch config.NotifyChannel) (Sender, error)

type Factory struct {
	mu         sync.RWMutex
	builders   map[string]Builder
	tokenCache *weComTokenCache
}

func NewFactory() *Factory {
	return newFactoryWithTokenCache(defaultWeComTokenCache)
}

func newFactoryWithTokenCache(cache *weComTokenCache) *Factory {
	if cache == nil {
		cache = newWeComTokenCache()
	}
	f := &Factory{
		builders:   map[string]Builder{},
		tokenCache: cache,
	}
	f.Register("webhook", buildWebhookSender)
	f.Register("wecom_app", func(ch config.NotifyChannel) (Sender, error) {
		return buildWeComSenderWithCache(ch, f.tokenCache)
	})
	f.Register("telegram", buildTelegramSender)
	f.Register("smtp", buildSMTPSender)
	f.Register("dingtalk", buildDingTalkSender)
	f.Register("feishu", buildFeishuSender)
	f.Register("bark", buildBarkSender)
	return f
}

func (f *Factory) Register(typ string, b Builder) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.builders[strings.ToLower(strings.TrimSpace(typ))] = b
}

func (f *Factory) lookupBuilder(typ string) (Builder, bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	b, ok := f.builders[strings.ToLower(strings.TrimSpace(typ))]
	return b, ok
}

func (f *Factory) Build(channels []config.NotifyChannel) ([]Sender, error) {
	out := make([]Sender, 0, len(channels))
	logx.Debugf("notify: factory build start channels=%d", len(channels))
	for i, ch := range channels {
		if !ch.Enabled {
			logx.Debugf("notify: factory skip disabled channel index=%d id=%q name=%q type=%q", i, ch.ID, ch.Name, ch.Type)
			continue
		}
		typ := strings.ToLower(strings.TrimSpace(ch.Type))
		builder, ok := f.lookupBuilder(typ)
		if !ok {
			logx.Warnf("notify: factory unsupported channel index=%d id=%q type=%q", i, ch.ID, ch.Type)
			return nil, fmt.Errorf("channel[%d] unsupported type %q", i, ch.Type)
		}
		sender, err := builder(ch)
		if err != nil {
			safeErr := sanitizeErrForLog(err)
			logx.Warnf("notify: factory build failed index=%d id=%q type=%q err=%s", i, ch.ID, ch.Type, safeErr)
			return nil, fmt.Errorf("channel[%d] %s: %s", i, typ, safeErr)
		}
		logx.Debugf("notify: factory build ok index=%d channel_id=%q channel_type=%q", i, sender.ChannelID(), sender.ChannelType())
		out = append(out, sender)
	}
	logx.Debugf("notify: factory build done active_senders=%d", len(out))
	return out, nil
}

func (f *Factory) BuildPartial(channels []config.NotifyChannel) ([]Sender, []string) {
	out := make([]Sender, 0, len(channels))
	var errs []string
	for i, ch := range channels {
		if !ch.Enabled {
			continue
		}
		typ := strings.ToLower(strings.TrimSpace(ch.Type))
		builder, ok := f.lookupBuilder(typ)
		if !ok {
			msg := fmt.Sprintf("channel[%d] unsupported type %q", i, ch.Type)
			logx.Warnf("notify: factory skip invalid channel index=%d id=%q err=%s", i, ch.ID, msg)
			errs = append(errs, msg)
			continue
		}
		sender, err := builder(ch)
		if err != nil {
			safeErr := sanitizeErrForLog(err)
			msg := fmt.Sprintf("channel[%d] %s: %s", i, typ, safeErr)
			logx.Warnf("notify: factory skip invalid channel index=%d id=%q err=%s", i, ch.ID, msg)
			errs = append(errs, msg)
			continue
		}
		out = append(out, sender)
	}
	return out, errs
}

func (f *Factory) ValidateAll(channels []config.NotifyChannel) error {
	for i, ch := range channels {
		typ := strings.ToLower(strings.TrimSpace(ch.Type))
		builder, ok := f.lookupBuilder(typ)
		if !ok {
			return fmt.Errorf("channel[%d] unsupported type %q", i, ch.Type)
		}
		if _, err := builder(ch); err != nil {
			return fmt.Errorf("channel[%d] %s: %s", i, typ, sanitizeErrForLog(err))
		}
	}
	return nil
}

func validateWebhookURL(raw string) error {
	u, err := url.ParseRequestURI(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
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
	if strings.TrimSpace(cfg.ToUser) == "" && strings.TrimSpace(cfg.ToParty) == "" && strings.TrimSpace(cfg.ToTag) == "" {
		return fmt.Errorf("at least one of to_user, to_party, or to_tag is required")
	}
	msgType := strings.ToLower(strings.TrimSpace(cfg.MsgType))
	if msgType != "" && msgType != "text" && msgType != "markdown" {
		return fmt.Errorf("msg_type must be text or markdown")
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
