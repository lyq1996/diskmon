package smart

import (
	"context"
	"log"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/db"
)

type Collector struct {
	cfg       *config.Config
	db        *db.DB
	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	collectCh chan struct{}
}

func NewCollector(cfg *config.Config, database *db.DB) *Collector {
	ctx, cancel := context.WithCancel(context.Background())
	return &Collector{
		cfg:       cfg,
		db:        database,
		ctx:       ctx,
		cancel:    cancel,
		collectCh: make(chan struct{}, 1),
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

func (c *Collector) collect() {
	var disks []string
	if c.cfg.GetMode() == "manual" {
		disks = c.cfg.GetDisks()
	} else {
		available, err := GetAvailableDisks()
		if err != nil {
			log.Printf("failed to list block devices: %v", err)
			return
		}
		exclude := c.cfg.GetExclude()
		excludeSet := make(map[string]struct{}, len(exclude))
		for _, e := range exclude {
			excludeSet[e] = struct{}{}
		}
		for _, d := range available {
			if _, skip := excludeSet[d]; !skip {
				disks = append(disks, d)
			}
		}
	}

	for _, disk := range disks {
		select {
		case <-c.ctx.Done():
			return
		default:
		}
		if err := c.collectDisk(disk); err != nil {
			log.Printf("failed to collect SMART data for %s: %v", disk, err)
		}
	}
}

func (c *Collector) collectDisk(disk string) error {
	out, err := exec.CommandContext(c.ctx, "smartctl", "-a", "-j", disk).Output()
	if err != nil {
		if len(out) == 0 {
			return err
		}
		// smartctl uses non-zero exit codes to signal warnings (e.g. prefail attributes);
		// if we still got JSON output, store it and log the condition.
		log.Printf("smartctl exited with error for %s (output still stored): %v", disk, err)
	}
	return c.db.InsertSmartRecord(disk, string(out))
}

func GetAvailableDisks() ([]string, error) {
	out, err := exec.Command("lsblk", "-dpno", "NAME").Output()
	if err != nil {
		return nil, err
	}
	var disks []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			disks = append(disks, line)
		}
	}
	return disks, nil
}
