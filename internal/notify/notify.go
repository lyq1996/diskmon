package notify

import (
	"context"
	"fmt"
	"time"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/logx"
)

// Notifier is implemented by anything that can alert when a disk SMART check fails.
type Notifier interface {
	NotifyFailed(disk string)
	NotifyRecovered(disk string)
}

// Noop silently discards all notifications.
type Noop struct{}

func (Noop) NotifyFailed(string)    {}
func (Noop) NotifyRecovered(string) {}

type DynamicNotifier struct {
	dispatcher *Dispatcher
}

func NewDynamicNotifier(getNotify func() config.Notify) *DynamicNotifier {
	return &DynamicNotifier{
		dispatcher: NewDispatcher(getNotify),
	}
}

func (n *DynamicNotifier) NotifyFailed(disk string) {
	if n == nil || n.dispatcher == nil {
		logx.Warnf("notify: NotifyFailed ignored dispatcher_not_ready disk=%s", disk)
		return
	}
	logx.Warnf("notify: NotifyFailed enqueue disk=%s", disk)
	n.dispatcher.DispatchAsync(context.Background(), Message{
		Disk:       disk,
		Status:     "FAILED",
		Title:      "Disk SMART Alert",
		Body:       fmt.Sprintf("Disk %s reported SMART failure", disk),
		OccurredAt: time.Now().UTC(),
	})
}

func (n *DynamicNotifier) NotifyRecovered(disk string) {
	if n == nil || n.dispatcher == nil {
		logx.Warnf("notify: NotifyRecovered ignored dispatcher_not_ready disk=%s", disk)
		return
	}
	logx.Infof("notify: NotifyRecovered enqueue disk=%s", disk)
	n.dispatcher.DispatchAsync(context.Background(), Message{
		Disk:       disk,
		Status:     "RECOVERED",
		Title:      "Disk SMART Recovered",
		Body:       fmt.Sprintf("Disk %s SMART status recovered", disk),
		OccurredAt: time.Now().UTC(),
	})
}

// BuildSenders validates and constructs enabled channel senders.
func BuildSenders(channels []config.NotifyChannel) ([]Sender, error) {
	return NewFactory().Build(channels)
}

// SendTestChannel sends a one-shot verification message to a single channel.
func SendTestChannel(ch config.NotifyChannel) error {
	if !ch.Enabled {
		ch.Enabled = true
	}
	logx.Infof("notify: SendTestChannel start id=%s name=%s type=%s enabled=%v", ch.ID, ch.Name, ch.Type, ch.Enabled)
	senders, err := BuildSenders([]config.NotifyChannel{ch})
	if err != nil {
		logx.Warnf("notify: SendTestChannel build failed id=%s type=%s err=%v", ch.ID, ch.Type, err)
		return err
	}
	if len(senders) == 0 {
		logx.Warnf("notify: SendTestChannel no active sender id=%s name=%s", ch.ID, ch.Name)
		return fmt.Errorf("no active sender for channel %q", ch.Name)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	err = senders[0].Send(ctx, Message{
		Disk:       "test-disk",
		Status:     "TEST",
		Title:      "DiskMon Test Message",
		Body:       "This is a test message from DiskMon channel verification.",
		OccurredAt: time.Now().UTC(),
	})
	if err != nil {
		logx.Warnf("notify: SendTestChannel failed id=%s type=%s err=%v", ch.ID, ch.Type, err)
		return err
	}
	logx.Infof("notify: SendTestChannel done id=%s type=%s", ch.ID, ch.Type)
	return nil
}
