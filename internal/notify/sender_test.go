package notify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lyq1996/diskmon/internal/config"
)

func TestWebhookSender_RetriesOn5xxAndStopsOn4xx(t *testing.T) {
	var attempts int32
	srv5xx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&attempts, 1)
		if n == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv5xx.Close()

	sender := &webhookSender{
		id:         "hook1",
		name:       "Hook 1",
		url:        srv5xx.URL,
		httpClient: srv5xx.Client(),
		backoff:    time.Millisecond,
	}
	if err := sender.Send(context.Background(), Message{Disk: "/dev/sda", Status: "FAILED", OccurredAt: time.Now()}); err != nil {
		t.Fatalf("expected retry to succeed, got err: %v", err)
	}
	if atomic.LoadInt32(&attempts) != 2 {
		t.Fatalf("expected 2 attempts, got %d", attempts)
	}

	var attempts4xx int32
	srv4xx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&attempts4xx, 1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv4xx.Close()

	sender4xx := &webhookSender{
		id:         "hook2",
		name:       "Hook 2",
		url:        srv4xx.URL,
		httpClient: srv4xx.Client(),
		backoff:    time.Millisecond,
	}
	if err := sender4xx.Send(context.Background(), Message{Disk: "/dev/sda", Status: "FAILED", OccurredAt: time.Now()}); err == nil {
		t.Fatalf("expected error on 400 response")
	}
	if atomic.LoadInt32(&attempts4xx) != 1 {
		t.Fatalf("expected 4xx not to retry, got %d attempts", attempts4xx)
	}
}

func TestWeComSender_TokenCacheAndRefreshOnExpiredErrCode(t *testing.T) {
	var tokenCalls int32
	var failFirstSendWith42001 atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/gettoken":
			n := atomic.AddInt32(&tokenCalls, 1)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"errcode":      0,
				"errmsg":       "ok",
				"access_token": "tok-" + string(rune('0'+n)),
				"expires_in":   7200,
			})
		case "/cgi-bin/message/send":
			if failFirstSendWith42001.CompareAndSwap(true, false) {
				_ = json.NewEncoder(w).Encode(map[string]interface{}{
					"errcode": 42001,
					"errmsg":  "access_token expired",
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"errcode": 0,
				"errmsg":  "ok",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cache := newWeComTokenCache()
	makeSender := func() *weComSender {
		return &weComSender{
			id:   "wecom-1",
			name: "Ops",
			cfg: config.WeComAppChannelConfig{
				CorpID:  "corp1",
				AgentID: 1001,
				Secret:  "top-secret",
				ToUser:  "@all",
				MsgType: "text",
			},
			baseURL:    srv.URL,
			httpClient: srv.Client(),
			tokenCache: cache,
		}
	}

	msg := Message{Disk: "/dev/sda", Status: "TEST", Title: "Test", Body: "Body", OccurredAt: time.Now()}
	if err := makeSender().Send(context.Background(), msg); err != nil {
		t.Fatalf("first send failed: %v", err)
	}
	if err := makeSender().Send(context.Background(), msg); err != nil {
		t.Fatalf("second send failed: %v", err)
	}
	if atomic.LoadInt32(&tokenCalls) != 1 {
		t.Fatalf("expected 1 gettoken call across cached dispatches, got %d", tokenCalls)
	}

	failFirstSendWith42001.Store(true)
	if err := makeSender().Send(context.Background(), msg); err != nil {
		t.Fatalf("third send with 42001 retry failed: %v", err)
	}
	if atomic.LoadInt32(&tokenCalls) != 2 {
		t.Fatalf("expected token refresh after 42001, got %d token calls", tokenCalls)
	}
}

func TestExtendedSenders_TelegramDingTalkFeishuBark(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		switch {
		case strings.Contains(r.URL.Path, "/sendMessage"):
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": true})
		case strings.HasPrefix(r.URL.Path, "/ding"):
			if r.URL.Query().Get("sign") == "" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"errcode": 0})
		case strings.HasPrefix(r.URL.Path, "/feishu"):
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"code": 0})
		case strings.HasPrefix(r.URL.Path, "/push"):
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"code": 200})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	channels := []config.NotifyChannel{
		{ID: "tg", Type: "telegram", Enabled: true, Config: config.NotifyChannelConfig{
			Telegram: config.TelegramChannelConfig{BotToken: "123:ABC", ChatID: "999", APIBase: srv.URL},
		}},
		{ID: "dt", Type: "dingtalk", Enabled: true, Config: config.NotifyChannelConfig{
			DingTalk: config.DingTalkChannelConfig{WebhookURL: srv.URL + "/ding", Secret: "SEC123"},
		}},
		{ID: "fs", Type: "feishu", Enabled: true, Config: config.NotifyChannelConfig{
			Feishu: config.FeishuChannelConfig{WebhookURL: srv.URL + "/feishu", Secret: "FS123"},
		}},
		{ID: "bk", Type: "bark", Enabled: true, Config: config.NotifyChannelConfig{
			Bark: config.BarkChannelConfig{ServerURL: srv.URL, DeviceKey: "key123", Group: "DiskMon"},
		}},
	}

	d := NewDispatcher(func() config.Notify { return config.Notify{Channels: channels} })
	sum := d.DispatchSync(context.Background(), Message{Disk: "/dev/sda", Status: "TEST", Title: "Hello", Body: "World", OccurredAt: time.Now()})
	if sum.ActiveSenders != 4 || sum.Succeeded != 4 || sum.Failed != 0 {
		t.Fatalf("unexpected extended dispatch summary: %+v", sum)
	}
	if atomic.LoadInt32(&hits) != 4 {
		t.Fatalf("expected 4 HTTP hits, got %d", hits)
	}
}

func TestDispatcher_DispatchSyncSummary(t *testing.T) {
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer okSrv.Close()

	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer badSrv.Close()

	d := NewDispatcher(func() config.Notify {
		return config.Notify{
			Channels: []config.NotifyChannel{
				{ID: "ok-1", Type: "webhook", Enabled: true, Config: config.NotifyChannelConfig{Webhook: config.WebhookChannelConfig{URL: okSrv.URL}}},
				{ID: "bad-1", Type: "webhook", Enabled: true, Config: config.NotifyChannelConfig{Webhook: config.WebhookChannelConfig{URL: badSrv.URL}}},
			},
		}
	})

	sum := d.DispatchSync(context.Background(), Message{Disk: "all-disks", Status: "REPORT_OK", OccurredAt: time.Now()})
	if sum.ActiveSenders != 2 || sum.Succeeded != 1 || sum.Failed != 1 || len(sum.Errors) != 1 {
		t.Fatalf("unexpected dispatch summary: %+v", sum)
	}
}
