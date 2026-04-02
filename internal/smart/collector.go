package smart

import (
	"context"
	"encoding/json"
	"log"
	"os/exec"
	"sync"
	"time"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/db"
	"github.com/lyq1996/diskmon/internal/notify"
)

type Collector struct {
	cfg        *config.Config
	db         *db.DB
	notifier   notify.Notifier
	ctx        context.Context
	cancel     context.CancelFunc
	wg         sync.WaitGroup
	collectCh  chan struct{}
	reconfigCh chan struct{}

	// lastNotified tracks when a failure notification was last sent per disk
	// to avoid spamming the webhook on every collection cycle.
	lastNotifiedMu sync.Mutex
	lastNotified   map[string]time.Time
	lastFailed     map[string]bool
	maxParallel    int
	singleTimeout  time.Duration
}

func NewCollector(cfg *config.Config, database *db.DB, notifier notify.Notifier) *Collector {
	ctx, cancel := context.WithCancel(context.Background())
	return &Collector{
		cfg:          cfg,
		db:           database,
		notifier:     notifier,
		ctx:          ctx,
		cancel:       cancel,
		collectCh:    make(chan struct{}, 1),
		reconfigCh:   make(chan struct{}, 1),
		lastNotified: make(map[string]time.Time),
		lastFailed:   make(map[string]bool),
		maxParallel:  4,
		singleTimeout: 30 * time.Second,
	}
}

func (c *Collector) Start() {
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		c.collect()
		for {
			interval := time.Duration(c.cfg.GetInterval()) * time.Second
			timer := time.NewTimer(interval)
			select {
			case <-c.ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
				c.collect()
			case <-c.collectCh:
				timer.Stop()
				c.collect()
			case <-c.reconfigCh:
				// Interval was updated; stop the old timer and re-loop with the new value.
				timer.Stop()
			}
		}
	}()
}

func (c *Collector) Stop() {
	c.cancel()
	c.wg.Wait()
}

func (c *Collector) CollectNow() {
	select {
	case c.collectCh <- struct{}{}:
	default:
	}
}

// Reconfigure signals the collector to reset its interval timer so that
// changes to the configured interval take effect immediately.
func (c *Collector) Reconfigure() {
	select {
	case c.reconfigCh <- struct{}{}:
	default:
	}
}

// CollectDiskAsync triggers an immediate collection for a single disk
// in a background goroutine.  Errors are only logged.
func (c *Collector) CollectDiskAsync(entry config.DiskEntry) {
	go func() {
		if err := c.collectDisk(entry); err != nil {
			log.Printf("failed to collect SMART data for %s: %v", entry.Path, err)
		}
	}()
}

func (c *Collector) collect() {
	disks := c.cfg.GetDiskEntries()
	sem := make(chan struct{}, c.maxParallel)
	var wg sync.WaitGroup
	for _, entry := range disks {
		select {
		case <-c.ctx.Done():
			wg.Wait()
			return
		default:
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(e config.DiskEntry) {
			defer wg.Done()
			defer func() { <-sem }()
			if err := c.collectDisk(e); err != nil {
				log.Printf("failed to collect SMART data for %s: %v", e.Path, err)
			}
		}(entry)
	}
	wg.Wait()
}

func (c *Collector) collectDisk(entry config.DiskEntry) error {
	args := []string{}
	if entry.Type != "" {
		args = append(args, "-d", entry.Type)
	}
	args = append(args, "-a", "-j", entry.Path)
	cmdCtx, cancel := context.WithTimeout(c.ctx, c.singleTimeout)
	defer cancel()
	out, err := exec.CommandContext(cmdCtx, "smartctl", args...).Output()
	if err != nil {
		if len(out) == 0 {
			return err
		}
		// smartctl uses non-zero exit codes to signal warnings (e.g. prefail attributes);
		// if we still got JSON output, store it and log the condition.
		log.Printf("smartctl exited with error for %s (output still stored): %v", entry.Path, err)
	}
	if err := c.db.InsertSmartRecord(entry.Path, string(out)); err != nil {
		return err
	}
	keep := c.cfg.GetRetentionCount()
	if pruneErr := c.db.PruneOldRecords(entry.Path, keep); pruneErr != nil {
		log.Printf("failed to prune old records for %s: %v", entry.Path, pruneErr)
	}
	c.checkAndNotify(entry.Path, out)
	return nil
}

// checkAndNotify inspects the SMART JSON output and fires a notification if
// smart_status.passed is false.  Notifications are rate-limited to at most
// once per hour per disk to avoid flooding the webhook on every collection
// cycle while a disk remains in a failed state.
func (c *Collector) checkAndNotify(disk string, rawJSON []byte) {
	var data map[string]interface{}
	if err := json.Unmarshal(rawJSON, &data); err != nil {
		return
	}
	smartStatus, ok := data["smart_status"].(map[string]interface{})
	if !ok {
		return
	}
	passed, ok := smartStatus["passed"].(bool)
	if !ok {
		return
	}

	if passed {
		c.lastNotifiedMu.Lock()
		wasFailed := c.lastFailed[disk]
		if wasFailed {
			delete(c.lastNotified, disk)
			c.lastFailed[disk] = false
		}
		c.lastNotifiedMu.Unlock()
		if wasFailed {
			log.Printf("SMART RECOVERED for %s – sending notification", disk)
			go c.notifier.NotifyRecovered(disk)
		}
		return
	}

	c.lastNotifiedMu.Lock()
	last := c.lastNotified[disk]
	if time.Since(last) < time.Hour {
		c.lastFailed[disk] = true
		c.lastNotifiedMu.Unlock()
		return
	}
	c.lastNotified[disk] = time.Now()
	c.lastFailed[disk] = true
	c.lastNotifiedMu.Unlock()

	log.Printf("SMART FAILED for %s – sending notification", disk)
	go c.notifier.NotifyFailed(disk)
}
