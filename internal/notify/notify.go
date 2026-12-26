package notify

import (
	"context"
	"fmt"
	"time"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/logx"
)

type Notifier interface {
	NotifyFailed(disk string)
	NotifyRecovered(disk string)
}

type Noop struct{}

func (Noop) NotifyFailed(string)    {}
func (Noop) NotifyRecovered(string) {}

type DynamicNotifier struct {
	dispatcher *Dispatcher
}

func NewDynamicNotifier(getNotify func() config.Notify) *DynamicNotifier {
	return NewDynamicNotifierWithDispatcher(NewDispatcher(getNotify))
}

func NewDynamicNotifierWithDispatcher(dispatcher *Dispatcher) *DynamicNotifier {
	return &DynamicNotifier{
		dispatcher: dispatcher,
	}
}

func (n *DynamicNotifier) NotifyFailed(disk string) {
	n.NotifyAlert(disk, "FAILED", "Disk SMART Alert", fmt.Sprintf("Disk %s reported SMART failure", disk))
}

func (n *DynamicNotifier) NotifyRecovered(disk string) {
	n.NotifyAlert(disk, "RECOVERED", "Disk SMART Recovered", fmt.Sprintf("Disk %s SMART status recovered", disk))
}

func (n *DynamicNotifier) NotifyAlert(disk, status, title, body string) {
	if n == nil || n.dispatcher == nil {
		logx.Warnf("notify: NotifyAlert ignored dispatcher_not_ready disk=%s status=%s", disk, status)
		return
	}
	logx.Infof("notify: NotifyAlert enqueue disk=%s status=%s", disk, status)
	n.dispatcher.DispatchAsync(context.Background(), Message{
		Disk:       disk,
		Status:     status,
		Title:      title,
		Body:       body,
		OccurredAt: time.Now().UTC(),
	})
}

func BuildSenders(channels []config.NotifyChannel) ([]Sender, error) {
	return NewFactory().Build(channels)
}

func ValidateChannels(channels []config.NotifyChannel) error {
	return NewFactory().ValidateAll(channels)
}

func SendTestChannel(ch config.NotifyChannel) error {
	if !ch.Enabled {
		ch.Enabled = true
	}
	logx.Infof("notify: SendTestChannel start id=%q name=%q type=%q enabled=%v", ch.ID, ch.Name, ch.Type, ch.Enabled)
	senders, err := BuildSenders([]config.NotifyChannel{ch})
	if err != nil {
		safeErr := sanitizeErrForLog(err)
		logx.Warnf("notify: SendTestChannel build failed id=%q type=%q err=%s", ch.ID, ch.Type, safeErr)
		return fmt.Errorf("%s", safeErr)
	}
	if len(senders) == 0 {
		logx.Warnf("notify: SendTestChannel no active sender id=%q name=%q", ch.ID, ch.Name)
		return fmt.Errorf("no active sender for channel %q", ch.Name)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	err = senders[0].Send(ctx, Message{
		Disk:       "test-disk",
		Status:     "TEST",
		Title:      "DiskMon Test Message",
		Body:       "This is a test message from DiskMon channel verification.",
		OccurredAt: time.Now().UTC(),
	})
	if err != nil {
		safeErr := sanitizeErrForLog(err)
		logx.Warnf("notify: SendTestChannel failed id=%q type=%q err=%s", ch.ID, ch.Type, safeErr)
		return fmt.Errorf("%s", safeErr)
	}
	logx.Infof("notify: SendTestChannel done id=%q type=%q", ch.ID, ch.Type)
	return nil
}
