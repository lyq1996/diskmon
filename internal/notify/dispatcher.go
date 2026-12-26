package notify

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/logx"
)

const (
	defaultDispatchTimeout  = 25 * time.Second
	maxAsyncDispatches      = 16
)

type Dispatcher struct {
	getNotify func() config.Notify
	factory   *Factory
	observer  Observer
	timeout   time.Duration

	mu      sync.Mutex
	closed  bool
	baseCtx context.Context
	cancel  context.CancelFunc
	sem     chan struct{}
	asyncWG sync.WaitGroup
}

func NewDispatcher(getNotify func() config.Notify) *Dispatcher {
	ctx, cancel := context.WithCancel(context.Background())
	return &Dispatcher{
		getNotify: getNotify,
		factory:   NewFactory(),
		observer:  defaultObserver{},
		timeout:   defaultDispatchTimeout,
		baseCtx:   ctx,
		cancel:    cancel,
		sem:       make(chan struct{}, maxAsyncDispatches),
	}
}

func (d *Dispatcher) Close() {
	if d == nil {
		return
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	d.closed = true
	cancel := d.cancel
	d.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	d.asyncWG.Wait()
}

func (d *Dispatcher) DispatchAsync(ctx context.Context, msg Message) {
	if d == nil {
		return
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	if d.baseCtx == nil {
		d.baseCtx, d.cancel = context.WithCancel(context.Background())
	}
	if d.sem == nil {
		d.sem = make(chan struct{}, maxAsyncDispatches)
	}
	baseCtx := d.baseCtx
	sem := d.sem
	select {
	case sem <- struct{}{}:
		d.asyncWG.Add(1)
	default:
		d.mu.Unlock()
		logx.Warnf("notify: async dispatch queue full, dropping status=%s disk=%s", msg.Status, msg.Disk)
		return
	}
	d.mu.Unlock()

	go func() {
		defer d.asyncWG.Done()
		defer func() { <-sem }()
		runCtx := baseCtx
		if ctx != nil {
			var cancel context.CancelFunc
			runCtx, cancel = context.WithCancel(baseCtx)
			done := make(chan struct{})
			go func() {
				select {
				case <-ctx.Done():
					cancel()
				case <-done:
				}
			}()
			defer close(done)
			defer cancel()
		}
		d.Dispatch(runCtx, msg)
	}()
}

func (d *Dispatcher) Dispatch(ctx context.Context, msg Message) {
	_ = d.DispatchSync(ctx, msg)
}

func (d *Dispatcher) DispatchSync(ctx context.Context, msg Message) DispatchSummary {
	if d == nil || d.getNotify == nil || d.factory == nil {
		logx.Warnf("notify: dispatcher not ready status=%s disk=%s", msg.Status, msg.Disk)
		return DispatchSummary{Failed: 1, Errors: []string{"dispatcher not ready"}}
	}
	notifyCfg := d.getNotify()
	logx.Debugf("notify: dispatch prepare status=%s disk=%s configured_channels=%d timeout_ms=%d", msg.Status, msg.Disk, len(notifyCfg.Channels), d.timeout.Milliseconds())
	senders, buildErrs := d.factory.BuildPartial(notifyCfg.Channels)
	summary := DispatchSummary{
		ActiveSenders: len(senders),
		Failed:        len(buildErrs),
		Errors:        buildErrs,
	}
	if len(senders) == 0 {
		logx.Debugf("notify: no active sender status=%s disk=%s build_errors=%d", msg.Status, msg.Disk, len(buildErrs))
		return summary
	}
	logx.Infof("notify: dispatching status=%s disk=%s active_senders=%d", msg.Status, msg.Disk, len(senders))

	var mu sync.Mutex
	var wg sync.WaitGroup

	for _, sender := range senders {
		s := sender
		wg.Add(1)
		go func() {
			defer wg.Done()
			start := time.Now()
			if d.observer != nil {
				d.observer.OnDispatchStart(s, msg)
			}
			tctx := ctx
			if tctx == nil {
				tctx = context.Background()
			}
			if d.timeout > 0 {
				var cancel context.CancelFunc
				tctx, cancel = context.WithTimeout(tctx, d.timeout)
				defer cancel()
			}
			sendErr := s.Send(tctx, msg)
			if d.observer != nil {
				d.observer.OnDispatchDone(s, msg, sendErr, time.Since(start))
			}

			mu.Lock()
			if sendErr != nil {
				summary.Failed++
				summary.Errors = append(summary.Errors, fmt.Sprintf("%s: %s", s.ChannelID(), sanitizeErrForLog(sendErr)))
			} else {
				summary.Succeeded++
			}
			mu.Unlock()
		}()
	}

	wg.Wait()
	return summary
}

type defaultObserver struct{}

func (defaultObserver) OnDispatchStart(sender Sender, msg Message) {
	logx.Debugf("notify: dispatch start channel_id=%s channel_type=%s status=%s disk=%s", sender.ChannelID(), sender.ChannelType(), msg.Status, msg.Disk)
}

func (defaultObserver) OnDispatchDone(sender Sender, msg Message, err error, elapsed time.Duration) {
	if err != nil {
		logx.Warnf("notify: dispatch failed channel_id=%s channel_type=%s status=%s disk=%s elapsed_ms=%d err=%s", sender.ChannelID(), sender.ChannelType(), msg.Status, msg.Disk, elapsed.Milliseconds(), sanitizeErrForLog(err))
		return
	}
	logx.Infof("notify: dispatch ok channel_id=%s channel_type=%s status=%s disk=%s elapsed_ms=%d", sender.ChannelID(), sender.ChannelType(), msg.Status, msg.Disk, elapsed.Milliseconds())
}
