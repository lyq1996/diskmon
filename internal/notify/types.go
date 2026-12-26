package notify

import (
	"context"
	"time"
)

type Message struct {
	Disk       string
	Status     string
	Title      string
	Body       string
	OccurredAt time.Time
}

type Sender interface {
	ChannelID() string
	ChannelType() string
	Send(ctx context.Context, msg Message) error
}

type Observer interface {
	OnDispatchStart(sender Sender, msg Message)
	OnDispatchDone(sender Sender, msg Message, err error, elapsed time.Duration)
}

type DispatchSummary struct {
	ActiveSenders int
	Succeeded     int
	Failed        int
	Errors        []string
}
