package notify

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"time"
)

// Notifier is implemented by anything that can alert when a disk SMART check
// fails.
type Notifier interface {
	NotifyFailed(disk string)
	NotifyRecovered(disk string)
}

// Noop silently discards all notifications.
type Noop struct{}

func (Noop) NotifyFailed(string) {}
func (Noop) NotifyRecovered(string) {}

type webhookPayload struct {
	Disk        string `json:"disk"`
	Status      string `json:"status"`
	CollectedAt string `json:"collected_at"`
}

var webhookClient = &http.Client{Timeout: 10 * time.Second}

// WebhookNotifier POSTs a JSON payload to the URL returned by GetURL on each
// failure.  GetURL is called on every invocation so that runtime config
// changes (e.g. the user updating the webhook URL in Settings) take effect
// immediately without restarting the process.
type WebhookNotifier struct {
	GetURL func() string
}

func (n *WebhookNotifier) NotifyFailed(disk string) {
	n.notify(disk, "FAILED")
}

func (n *WebhookNotifier) NotifyRecovered(disk string) {
	n.notify(disk, "RECOVERED")
}

func (n *WebhookNotifier) notify(disk, status string) {
	url := n.GetURL()
	if url == "" {
		return
	}
	p := webhookPayload{
		Disk:        disk,
		Status:      status,
		CollectedAt: time.Now().UTC().Format(time.RFC3339),
	}
	data, err := json.Marshal(p)
	if err != nil {
		log.Printf("notify: marshal error: %v", err)
		return
	}
	resp, err := webhookClient.Post(url, "application/json", bytes.NewReader(data))
	if err != nil {
		log.Printf("notify: webhook POST to %s failed: %v", url, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		log.Printf("notify: webhook %s returned status %d", url, resp.StatusCode)
	}
}
