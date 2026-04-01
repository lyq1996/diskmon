package smart

import (
	"context"
	"log"
	"os/exec"
	"sync"
	"time"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/db"
)

type Collector struct {
	cfg        *config.Config
	db         *db.DB
	ctx        context.Context
	cancel     context.CancelFunc
	wg         sync.WaitGroup
	collectCh  chan struct{}
	reconfigCh chan struct{}
}

func NewCollector(cfg *config.Config, database *db.DB) *Collector {
	ctx, cancel := context.WithCancel(context.Background())
	return &Collector{
		cfg:        cfg,
		db:         database,
		ctx:        ctx,
		cancel:     cancel,
		collectCh:  make(chan struct{}, 1),
		reconfigCh: make(chan struct{}, 1),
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
	for _, entry := range disks {
		select {
		case <-c.ctx.Done():
			return
		default:
		}
		if err := c.collectDisk(entry); err != nil {
			log.Printf("failed to collect SMART data for %s: %v", entry.Path, err)
		}
	}
}

func (c *Collector) collectDisk(entry config.DiskEntry) error {
	args := []string{}
	if entry.Type != "" {
		args = append(args, "-d", entry.Type)
	}
	args = append(args, "-a", "-j", entry.Path)
	out, err := exec.CommandContext(c.ctx, "smartctl", args...).Output()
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
	return nil
}
