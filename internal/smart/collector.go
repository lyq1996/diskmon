package smart

import (
	"context"
	"encoding/json"
	"os/exec"
	"sync"
	"time"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/db"
	"github.com/lyq1996/diskmon/internal/logx"
	"github.com/lyq1996/diskmon/internal/notify"
)

type Collector struct {
	cfg           *config.Config
	db            *db.DB
	notifier      notify.Notifier
	ctx           context.Context
	cancel        context.CancelFunc
	wg            sync.WaitGroup
	startOnce     sync.Once
	stopOnce      sync.Once
	collectCh     chan struct{}
	reconfigCh    chan struct{}
	collectDiskCh chan config.DiskEntry

	// lastNotified tracks when a failure notification was last sent per disk
	// to avoid spamming the webhook on every collection cycle.
	lastNotifiedMu sync.Mutex
	lastNotified   map[string]time.Time
	lastFailed     map[string]bool
	singleTimeout  time.Duration
}

func NewCollector(cfg *config.Config, database *db.DB, notifier notify.Notifier) *Collector {
	ctx, cancel := context.WithCancel(context.Background())
	return &Collector{
		cfg:           cfg,
		db:            database,
		notifier:      notifier,
		ctx:           ctx,
		cancel:        cancel,
		collectCh:     make(chan struct{}, 1),
		reconfigCh:    make(chan struct{}, 1),
		collectDiskCh: make(chan config.DiskEntry, 16),
		lastNotified:  make(map[string]time.Time),
		lastFailed:    make(map[string]bool),
		singleTimeout: 30 * time.Second,
	}
}

func (c *Collector) Start() {
	c.startOnce.Do(func() {
		logx.Infof("smart: collector start interval_sec=%d disks=%d", c.cfg.GetInterval(), len(c.cfg.GetDiskEntries()))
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
				case entry := <-c.collectDiskCh:
					timer.Stop()
					if err := c.collectDisk(entry); err != nil {
						logx.Errorf("smart: collectDisk immediate failed disk=%s err=%v", entry.Path, err)
					}
				case <-c.reconfigCh:
					// Interval was updated; stop the old timer and re-loop with the new value.
					logx.Debugf("smart: collector reconfigured interval_sec=%d", c.cfg.GetInterval())
					timer.Stop()
				}
			}
		}()
	})
}

func (c *Collector) Stop() {
	c.stopOnce.Do(func() {
		logx.Infof("smart: collector stop")
		c.cancel()
		c.wg.Wait()
	})
}

func (c *Collector) CollectNow() {
	select {
	case c.collectCh <- struct{}{}:
		logx.Debugf("smart: collect-now requested")
	default:
		logx.Debugf("smart: collect-now ignored queue_full=true")
	}
}

// Reconfigure signals the collector to reset its interval timer so that
// changes to the configured interval take effect immediately.
func (c *Collector) Reconfigure() {
	select {
	case c.reconfigCh <- struct{}{}:
		logx.Debugf("smart: reconfigure requested")
	default:
		logx.Debugf("smart: reconfigure ignored queue_full=true")
	}
}

// CollectDiskAsync triggers an immediate collection for a single disk
// through the collector loop to keep all collection paths serialized.
func (c *Collector) CollectDiskAsync(entry config.DiskEntry) {
	select {
	case c.collectDiskCh <- entry:
		logx.Debugf("smart: collect-disk queued disk=%s type=%s", entry.Path, entry.Type)
	default:
		logx.Warnf("smart: collect queue full, skipping immediate collection disk=%s", entry.Path)
	}
}

func (c *Collector) collect() {
	disks := c.cfg.GetDiskEntries()
	logx.Debugf("smart: collect batch start disks=%d", len(disks))
	for _, entry := range disks {
		select {
		case <-c.ctx.Done():
			return
		default:
		}
		if err := c.collectDisk(entry); err != nil {
			logx.Errorf("smart: collectDisk failed disk=%s err=%v", entry.Path, err)
		}
	}
	logx.Debugf("smart: collect batch done disks=%d", len(disks))
}

func (c *Collector) collectDisk(entry config.DiskEntry) error {
	args := []string{}
	if entry.Type != "" {
		args = append(args, "-d", entry.Type)
	}
	args = append(args, "-a", "-j", entry.Path)
	logx.Debugf("smart: collectDisk run disk=%s type=%s args=%v timeout_sec=%d", entry.Path, entry.Type, args, int(c.singleTimeout.Seconds()))
	cmdCtx, cancel := context.WithTimeout(c.ctx, c.singleTimeout)
	defer cancel()
	out, err := exec.CommandContext(cmdCtx, "smartctl", args...).Output()
	if err != nil {
		if len(out) == 0 {
			logx.Errorf("smart: smartctl failed disk=%s err=%v", entry.Path, err)
			return err
		}
		// smartctl uses non-zero exit codes to signal warnings (e.g. prefail attributes);
		// if we still got JSON output, store it and log the condition.
		logx.Warnf("smart: smartctl exited with warning disk=%s err=%v output_bytes=%d", entry.Path, err, len(out))
	}
	keep := c.cfg.GetRetentionCount()
	if err := c.db.StoreSmartRecord(entry.Path, string(out), keep); err != nil {
		logx.Errorf("smart: store record failed disk=%s keep=%d err=%v", entry.Path, keep, err)
		return err
	}
	logx.Debugf("smart: collectDisk stored disk=%s output_bytes=%d", entry.Path, len(out))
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
		logx.Debugf("smart: skip notify parse failed disk=%s err=%v", disk, err)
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
			logx.Warnf("smart: SMART RECOVERED disk=%s sending notification", disk)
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

	logx.Warnf("smart: SMART FAILED disk=%s sending notification", disk)
	go c.notifier.NotifyFailed(disk)
}
