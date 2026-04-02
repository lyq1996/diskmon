package notify

import (
	"context"
	"time"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/logx"
)

type Dispatcher struct {
	getNotify func() config.Notify
	factory   *Factory
	observer  Observer
	timeout   time.Duration
}

func NewDispatcher(getNotify func() config.Notify) *Dispatcher {
	return &Dispatcher{
		getNotify: getNotify,
		factory:   NewFactory(),
		observer:  defaultObserver{},
		timeout:   12 * time.Second,
	}
}

func (d *Dispatcher) DispatchAsync(ctx context.Context, msg Message) {
	go d.Dispatch(ctx, msg)
}

func (d *Dispatcher) Dispatch(ctx context.Context, msg Message) {
	if d == nil || d.getNotify == nil || d.factory == nil {
		logx.Warnf("notify: dispatcher not ready status=%s disk=%s", msg.Status, msg.Disk)
		return
	}
	notifyCfg := d.getNotify()
	logx.Debugf("notify: dispatch prepare status=%s disk=%s configured_channels=%d timeout_ms=%d", msg.Status, msg.Disk, len(notifyCfg.Channels), d.timeout.Milliseconds())
	senders, err := d.factory.Build(notifyCfg.Channels)
	if err != nil {
		logx.Warnf("notify: build senders failed status=%s disk=%s err=%v", msg.Status, msg.Disk, err)
		return
	}
	if len(senders) == 0 {
		logx.Debugf("notify: no active sender status=%s disk=%s", msg.Status, msg.Disk)
		return
	}
	logx.Infof("notify: dispatching status=%s disk=%s active_senders=%d", msg.Status, msg.Disk, len(senders))
	for _, sender := range senders {
		s := sender
		go func() {
			start := time.Now()
			d.observer.OnDispatchStart(s, msg)
			tctx := ctx
			if tctx == nil {
				tctx = context.Background()
			}
			if d.timeout > 0 {
				var cancel context.CancelFunc
				tctx, cancel = context.WithTimeout(tctx, d.timeout)
				defer cancel()
			}
			err := s.Send(tctx, msg)
			d.observer.OnDispatchDone(s, msg, err, time.Since(start))
		}()
	}
}

type defaultObserver struct{}

func (defaultObserver) OnDispatchStart(sender Sender, msg Message) {
	logx.Debugf("notify: dispatch start channel_id=%s channel_type=%s status=%s disk=%s", sender.ChannelID(), sender.ChannelType(), msg.Status, msg.Disk)
}

func (defaultObserver) OnDispatchDone(sender Sender, msg Message, err error, elapsed time.Duration) {
	if err != nil {
		logx.Warnf("notify: dispatch failed channel_id=%s channel_type=%s status=%s disk=%s elapsed_ms=%d err=%v", sender.ChannelID(), sender.ChannelType(), msg.Status, msg.Disk, elapsed.Milliseconds(), err)
		return
	}
	logx.Infof("notify: dispatch ok channel_id=%s channel_type=%s status=%s disk=%s elapsed_ms=%d", sender.ChannelID(), sender.ChannelType(), msg.Status, msg.Disk, elapsed.Milliseconds())
}
