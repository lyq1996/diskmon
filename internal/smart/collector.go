package smart

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/db"
	"github.com/lyq1996/diskmon/internal/logx"
	"github.com/lyq1996/diskmon/internal/notify"
)

const (
	defaultSingleTimeout  = 30 * time.Second
	defaultMaxConcurrency = 4
	defaultNotifyCooldown = time.Hour
	minCollectIntervalSec = 60
)

type ConfigReader interface {
	GetDiskEntries() []config.DiskEntry
	GetInterval() int
	GetRetentionCount() int
}

type alertConfigReader interface {
	GetAlerts() config.AlertConfig
}

type SmartStore interface {
	StoreSmartRecord(disk, rawJSON string, keep int) error
}

type alertEventStore interface {
	InsertAlertEvent(ev db.AlertEvent) error
}

type alertMessageNotifier interface {
	NotifyAlert(disk, status, title, body string)
}

type CommandRunner interface {
	Run(ctx context.Context, entry config.DiskEntry) ([]byte, error)
}

type CollectorStatus struct {
	Collecting    bool
	LastCollectAt time.Time
}

type DiskRuntimeState struct {
	Standby           bool      `json:"standby"`
	ConsecutiveErrors int       `json:"consecutive_errors"`
	LastError         string    `json:"last_error,omitempty"`
	LastCheckedAt     time.Time `json:"last_checked_at,omitempty"`
}

type CollectorOption func(*Collector)

func WithCommandRunner(runner CommandRunner) CollectorOption {
	return func(c *Collector) {
		if runner != nil {
			c.runner = runner
		}
	}
}

func WithMaxConcurrency(n int) CollectorOption {
	return func(c *Collector) {
		if n > 0 {
			c.maxConcurrency = n
		}
	}
}

func WithSingleTimeout(d time.Duration) CollectorOption {
	return func(c *Collector) {
		if d > 0 {
			c.singleTimeout = d
		}
	}
}

func WithNotifyCooldown(d time.Duration) CollectorOption {
	return func(c *Collector) {
		if d >= 0 {
			c.notifyCooldown = d
			c.cooldownOverride = true
		}
	}
}

func ValidateSmartctlEntry(entry config.DiskEntry) (config.DiskEntry, error) {
	entry.Path = strings.TrimSpace(entry.Path)
	entry.Type = strings.TrimSpace(entry.Type)
	entry.PowerMode = strings.ToLower(strings.TrimSpace(entry.PowerMode))
	if entry.Path == "" {
		return entry, fmt.Errorf("disk path is empty")
	}
	if strings.HasPrefix(entry.Path, "-") || strings.Contains(entry.Path, "..") {
		return entry, fmt.Errorf("invalid disk path %q", entry.Path)
	}
	for _, r := range entry.Path {
		if unicode.IsControl(r) {
			return entry, fmt.Errorf("invalid disk path %q", entry.Path)
		}
	}
	if strings.HasPrefix(entry.Type, "-") {
		return entry, fmt.Errorf("invalid disk type %q", entry.Type)
	}
	for _, r := range entry.Type {
		if unicode.IsControl(r) {
			return entry, fmt.Errorf("invalid disk type %q", entry.Type)
		}
	}
	switch entry.PowerMode {
	case "", "standby", "idle", "sleep":
	default:
		return entry, fmt.Errorf("invalid power_mode %q", entry.PowerMode)
	}
	return entry, nil
}

type execRunner struct{}

func (execRunner) Run(ctx context.Context, entry config.DiskEntry) ([]byte, error) {
	valid, err := ValidateSmartctlEntry(entry)
	if err != nil {
		return nil, err
	}
	args := make([]string, 0, 8)
	if valid.PowerMode != "" {
		args = append(args, "-n", valid.PowerMode)
	}
	if valid.Type != "" {
		args = append(args, "-d", valid.Type)
	}
	args = append(args, "-a", "-j", "--", valid.Path)
	return exec.CommandContext(ctx, "smartctl", args...).Output()
}

type attrBaseline struct {
	Reallocated   *int64
	Pending       *int64
	Uncorrectable *int64
	NVMeMediaErr  *int64
	SCSIDefects   *int64
}

type Collector struct {
	cfg              ConfigReader
	db               SmartStore
	notifier         notify.Notifier
	runner           CommandRunner
	ctx              context.Context
	cancel           context.CancelFunc
	wg               sync.WaitGroup
	startOnce        sync.Once
	stopOnce         sync.Once
	collectCh        chan struct{}
	reconfigCh       chan struct{}
	collectDiskCh    chan config.DiskEntry
	maxConcurrency   int
	singleTimeout    time.Duration
	notifyCooldown   time.Duration
	cooldownOverride bool

	alertMu        sync.Mutex
	lastNotified   map[string]time.Time
	activeAlerts   map[string]bool
	activeSeverity map[string]string
	prevCounters   map[string]attrBaseline

	runtimeMu   sync.RWMutex
	diskRuntime map[string]DiskRuntimeState

	statusMu      sync.RWMutex
	collecting    bool
	lastCollectAt time.Time
}

func NewCollector(cfg ConfigReader, database SmartStore, notifier notify.Notifier, opts ...CollectorOption) *Collector {
	if notifier == nil {
		notifier = notify.Noop{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &Collector{
		cfg:            cfg,
		db:             database,
		notifier:       notifier,
		runner:         execRunner{},
		ctx:            ctx,
		cancel:         cancel,
		collectCh:      make(chan struct{}, 1),
		reconfigCh:     make(chan struct{}, 1),
		collectDiskCh:  make(chan config.DiskEntry, 16),
		maxConcurrency: defaultMaxConcurrency,
		singleTimeout:  defaultSingleTimeout,
		notifyCooldown: defaultNotifyCooldown,
		lastNotified:   make(map[string]time.Time),
		activeAlerts:   make(map[string]bool),
		activeSeverity: make(map[string]string),
		prevCounters:   make(map[string]attrBaseline),
		diskRuntime:    make(map[string]DiskRuntimeState),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

func (c *Collector) Start() {
	c.startOnce.Do(func() {
		logx.Infof(
			"smart: collector start interval_sec=%d disks=%d concurrency=%d",
			c.effectiveIntervalSeconds(),
			len(c.cfg.GetDiskEntries()),
			c.maxConcurrency,
		)
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			c.collect()
			nextFullAt := time.Now().Add(time.Duration(c.effectiveIntervalSeconds()) * time.Second)
			for {
				wait := time.Until(nextFullAt)
				if wait < 0 {
					wait = 0
				}
				timer := time.NewTimer(wait)
				select {
				case <-c.ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
					c.collect()
					nextFullAt = time.Now().Add(time.Duration(c.effectiveIntervalSeconds()) * time.Second)
				case <-c.collectCh:
					timer.Stop()
					c.collect()
					nextFullAt = time.Now().Add(time.Duration(c.effectiveIntervalSeconds()) * time.Second)
				case entry := <-c.collectDiskCh:
					timer.Stop()
					c.wg.Add(1)
					go func(e config.DiskEntry) {
						defer c.wg.Done()
						if err := c.collectDisk(e); err != nil && c.ctx.Err() == nil {
							logx.Errorf("smart: collectDisk immediate failed disk=%s err=%v", e.StorageKey(), err)
						}
					}(entry)
				case <-c.reconfigCh:
					timer.Stop()
					interval := time.Duration(c.effectiveIntervalSeconds()) * time.Second
					if candidate := time.Now().Add(interval); candidate.Before(nextFullAt) {
						nextFullAt = candidate
					}
					logx.Debugf("smart: collector reconfigured interval_sec=%d", c.effectiveIntervalSeconds())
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

func (c *Collector) Reconfigure() {
	select {
	case c.reconfigCh <- struct{}{}:
		logx.Debugf("smart: reconfigure requested")
	default:
		logx.Debugf("smart: reconfigure ignored queue_full=true")
	}
}

func (c *Collector) CollectDiskAsync(entry config.DiskEntry) {
	select {
	case c.collectDiskCh <- entry:
		logx.Debugf("smart: collect-disk queued disk=%s type=%s", entry.StorageKey(), entry.Type)
	default:
		logx.Warnf("smart: collect queue full, skipping immediate collection disk=%s", entry.StorageKey())
	}
}

func (c *Collector) Status() CollectorStatus {
	c.statusMu.RLock()
	defer c.statusMu.RUnlock()
	return CollectorStatus{
		Collecting:    c.collecting,
		LastCollectAt: c.lastCollectAt,
	}
}

func (c *Collector) GetDiskStates() map[string]DiskRuntimeState {
	c.runtimeMu.RLock()
	defer c.runtimeMu.RUnlock()
	out := make(map[string]DiskRuntimeState, len(c.diskRuntime))
	for k, v := range c.diskRuntime {
		out[k] = v
	}
	return out
}

func (c *Collector) effectiveIntervalSeconds() int {
	sec := c.cfg.GetInterval()
	if sec < minCollectIntervalSec {
		return minCollectIntervalSec
	}
	return sec
}

func (c *Collector) currentAlertConfig() config.AlertConfig {
	if reader, ok := c.cfg.(alertConfigReader); ok {
		return config.NormalizeAlertConfig(reader.GetAlerts())
	}
	return config.DefaultAlertConfig()
}

func (c *Collector) effectiveCooldown(cfg config.AlertConfig) time.Duration {
	if c.cooldownOverride {
		return c.notifyCooldown
	}
	if cfg.CooldownMinutes > 0 {
		return time.Duration(cfg.CooldownMinutes) * time.Minute
	}
	return c.notifyCooldown
}

func (c *Collector) setCollecting(active bool) {
	c.statusMu.Lock()
	c.collecting = active
	if !active {
		c.lastCollectAt = time.Now().UTC()
	}
	c.statusMu.Unlock()
}

func (c *Collector) collect() {
	disks := c.cfg.GetDiskEntries()
	c.setCollecting(true)
	defer c.setCollecting(false)

	logx.Debugf("smart: collect batch start disks=%d concurrency=%d", len(disks), c.maxConcurrency)
	if len(disks) > 0 {
		sem := make(chan struct{}, c.maxConcurrency)
		var batchWG sync.WaitGroup
		for _, entry := range disks {
			if c.ctx.Err() != nil {
				batchWG.Wait()
				return
			}
			select {
			case <-c.ctx.Done():
				batchWG.Wait()
				return
			case sem <- struct{}{}:
			}
			entry := entry
			batchWG.Add(1)
			go func() {
				defer batchWG.Done()
				defer func() { <-sem }()
				if err := c.collectDisk(entry); err != nil && c.ctx.Err() == nil {
					logx.Errorf("smart: collectDisk failed disk=%s err=%v", entry.StorageKey(), err)
				}
			}()
		}
		batchWG.Wait()
	}

	c.pruneState(disks)
	logx.Debugf("smart: collect batch done disks=%d", len(disks))
}

func (c *Collector) pruneState(activeDisks []config.DiskEntry) {
	active := make(map[string]struct{}, len(activeDisks))
	for _, d := range activeDisks {
		active[d.StorageKey()] = struct{}{}
	}
	c.alertMu.Lock()
	for k := range c.activeAlerts {
		diskKey := strings.SplitN(k, "|", 2)[0]
		if _, ok := active[diskKey]; !ok {
			delete(c.activeAlerts, k)
			delete(c.activeSeverity, k)
			delete(c.lastNotified, k)
		}
	}
	for diskKey := range c.prevCounters {
		if _, ok := active[diskKey]; !ok {
			delete(c.prevCounters, diskKey)
		}
	}
	c.alertMu.Unlock()

	c.runtimeMu.Lock()
	for diskKey := range c.diskRuntime {
		if _, ok := active[diskKey]; !ok {
			delete(c.diskRuntime, diskKey)
		}
	}
	c.runtimeMu.Unlock()
}

func (c *Collector) collectDisk(entry config.DiskEntry) error {
	diskKey := entry.StorageKey()
	logx.Debugf("smart: collectDisk run disk=%s type=%s power_mode=%s timeout_sec=%d", diskKey, entry.Type, entry.PowerMode, int(c.singleTimeout.Seconds()))
	cmdCtx, cancel := context.WithTimeout(c.ctx, c.singleTimeout)
	defer cancel()

	out, err := c.runner.Run(cmdCtx, entry)
	if c.ctx.Err() != nil {
		return c.ctx.Err()
	}
	exitCode := extractExitCode(err)

	if exitCode < 0 {
		sigErr := fmt.Errorf("smartctl terminated by signal/timeout for %s: %w", diskKey, err)
		c.recordCollectFailure(entry, sigErr)
		return sigErr
	}

	if len(out) > 0 && json.Valid(out) {
		jsonExit, _, hasMeta := ExtractSmartctlExitStatus(out)
		if hasMeta && exitCode == 0 {
			exitCode = jsonExit
		}
		if IsStandbyExit(out, entry.PowerMode, exitCode) {
			c.recordStandby(diskKey)
			logx.Infof("smart: disk is in standby, skipped wakeup disk=%s", diskKey)
			return nil
		}
		if (exitCode & 0x03) != 0 {
			openErr := fmt.Errorf("smartctl device open/cli error (exit=%d) for %s", exitCode, diskKey)
			c.recordCollectFailure(entry, openErr)
			return openErr
		}
	} else {
		if err == nil {
			err = fmt.Errorf("smartctl returned invalid JSON for %s", diskKey)
		}
		c.recordCollectFailure(entry, err)
		return err
	}

	if err != nil {
		logx.Warnf("smart: smartctl exited with warning disk=%s exit_code=%d output_bytes=%d", diskKey, exitCode, len(out))
	}

	c.evaluateHealthAndAlert(entry, out)

	keep := c.cfg.GetRetentionCount()
	if storeErr := c.db.StoreSmartRecord(diskKey, string(out), keep); storeErr != nil {
		logx.Errorf("smart: store record failed disk=%s keep=%d err=%v", diskKey, keep, storeErr)
		c.recordCollectFailure(entry, storeErr)
		return storeErr
	}
	logx.Debugf("smart: collectDisk stored disk=%s output_bytes=%d", diskKey, len(out))
	c.recordCollectSuccess(entry)
	return nil
}

func extractExitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return -1
	}
	return 1
}

func (c *Collector) recordStandby(diskKey string) {
	c.runtimeMu.Lock()
	state := c.diskRuntime[diskKey]
	state.Standby = true
	state.ConsecutiveErrors = 0
	state.LastError = ""
	state.LastCheckedAt = time.Now().UTC()
	c.diskRuntime[diskKey] = state
	c.runtimeMu.Unlock()
}

func (c *Collector) recordCollectFailure(entry config.DiskEntry, err error) {
	diskKey := entry.StorageKey()
	c.runtimeMu.Lock()
	state := c.diskRuntime[diskKey]
	state.Standby = false
	state.ConsecutiveErrors++
	state.LastError = err.Error()
	state.LastCheckedAt = time.Now().UTC()
	failures := state.ConsecutiveErrors
	c.diskRuntime[diskKey] = state
	c.runtimeMu.Unlock()

	alertCfg := c.currentAlertConfig()
	if alertCfg.AlertOnCollectFail && failures >= alertCfg.CollectFailThreshold {
		msg := fmt.Sprintf("Disk %s failed SMART collection %d times consecutively: %s", entry.DisplayName(), failures, err.Error())
		c.triggerRuleAlert(entry, "collect_fail", "critical", "Disk SMART Collection Failed", msg, alertCfg)
	}
}

func (c *Collector) recordCollectSuccess(entry config.DiskEntry) {
	diskKey := entry.StorageKey()
	c.runtimeMu.Lock()
	c.diskRuntime[diskKey] = DiskRuntimeState{
		Standby:           false,
		ConsecutiveErrors: 0,
		LastError:         "",
		LastCheckedAt:     time.Now().UTC(),
	}
	c.runtimeMu.Unlock()

	c.resolveRuleAlert(entry, "collect_fail", "Disk SMART Collection Recovered", fmt.Sprintf("Disk %s SMART collection recovered", entry.DisplayName()))
}

func (c *Collector) evaluateHealthAndAlert(entry config.DiskEntry, rawJSON []byte) {
	summary, err := ParseSummary(rawJSON)
	if err != nil {
		logx.Debugf("smart: skip notify parse failed disk=%s err=%v", entry.StorageKey(), err)
		return
	}
	alertCfg := c.currentAlertConfig()

	if summary.Passed != nil {
		if *summary.Passed {
			c.resolveSmartStatusAlert(entry)
		} else {
			c.triggerSmartStatusAlert(entry, alertCfg)
		}
	}

	if summary.TemperatureC != nil {
		temp := *summary.TemperatureC
		warnC, critC := EffectiveTempThresholds(summary.Protocol, alertCfg)
		switch ClassifyTempLevel(temp, summary.Protocol, alertCfg) {
		case TempLevelHot:
			c.triggerRuleAlert(entry, "temperature", "critical", "Disk Temperature Critical", fmt.Sprintf("Disk %s temperature reached %.0f°C (critical threshold %d°C)", entry.DisplayName(), temp, critC), alertCfg)
		case TempLevelWarm:
			c.triggerRuleAlert(entry, "temperature", "warning", "Disk Temperature High", fmt.Sprintf("Disk %s temperature reached %.0f°C (warning threshold %d°C)", entry.DisplayName(), temp, warnC), alertCfg)
		default:
			c.resolveRuleAlert(entry, "temperature", "Disk Temperature Normal", fmt.Sprintf("Disk %s temperature returned to %.0f°C", entry.DisplayName(), temp))
		}
	}

	if summary.NVMeCriticalWarning != nil && *summary.NVMeCriticalWarning > 0 {
		c.triggerRuleAlert(entry, "nvme_critical_warning", "critical", "NVMe Critical Warning", fmt.Sprintf("Disk %s reported NVMe critical_warning=%d", entry.DisplayName(), *summary.NVMeCriticalWarning), alertCfg)
	} else if summary.NVMeCriticalWarning != nil {
		c.resolveRuleAlert(entry, "nvme_critical_warning", "NVMe Critical Warning Cleared", fmt.Sprintf("Disk %s NVMe critical_warning cleared", entry.DisplayName()))
	}

	if summary.NVMePercentageUsed != nil {
		if *summary.NVMePercentageUsed >= int64(alertCfg.NVMeWearWarnPct) {
			sev := "warning"
			if *summary.NVMePercentageUsed >= 100 {
				sev = "critical"
			}
			c.triggerRuleAlert(entry, "nvme_wear", sev, "NVMe Wear Threshold Exceeded", fmt.Sprintf("Disk %s NVMe wear reached %d%% (threshold %d%%)", entry.DisplayName(), *summary.NVMePercentageUsed, alertCfg.NVMeWearWarnPct), alertCfg)
		} else {
			c.resolveRuleAlert(entry, "nvme_wear", "NVMe Wear Normal", fmt.Sprintf("Disk %s NVMe wear is %d%% (below threshold %d%%)", entry.DisplayName(), *summary.NVMePercentageUsed, alertCfg.NVMeWearWarnPct))
		}
	}

	if summary.NVMeAvailableSpare != nil && summary.NVMeAvailableSpareThreshold != nil {
		if *summary.NVMeAvailableSpare <= *summary.NVMeAvailableSpareThreshold {
			c.triggerRuleAlert(entry, "nvme_spare", "critical", "NVMe Available Spare Low", fmt.Sprintf("Disk %s available spare %d%% <= threshold %d%%", entry.DisplayName(), *summary.NVMeAvailableSpare, *summary.NVMeAvailableSpareThreshold), alertCfg)
		} else {
			c.resolveRuleAlert(entry, "nvme_spare", "NVMe Available Spare Recovered", fmt.Sprintf("Disk %s available spare recovered to %d%%", entry.DisplayName(), *summary.NVMeAvailableSpare))
		}
	}

	c.evaluateCounterIncreases(entry, summary, alertCfg)
}

func mergeBaseline(prev, cur attrBaseline) attrBaseline {
	out := prev
	if cur.Reallocated != nil {
		out.Reallocated = cur.Reallocated
	}
	if cur.Pending != nil {
		out.Pending = cur.Pending
	}
	if cur.Uncorrectable != nil {
		out.Uncorrectable = cur.Uncorrectable
	}
	if cur.NVMeMediaErr != nil {
		out.NVMeMediaErr = cur.NVMeMediaErr
	}
	if cur.SCSIDefects != nil {
		out.SCSIDefects = cur.SCSIDefects
	}
	return out
}

func (c *Collector) evaluateCounterIncreases(entry config.DiskEntry, summary Summary, alertCfg config.AlertConfig) {
	diskKey := entry.StorageKey()
	cur := attrBaseline{
		Reallocated:   summary.ReallocatedSectors,
		Pending:       summary.PendingSectors,
		Uncorrectable: summary.UncorrectableSectors,
		NVMeMediaErr:  summary.NVMeMediaErrors,
		SCSIDefects:   summary.SCSIGrownDefects,
	}

	c.alertMu.Lock()
	prev, hasPrev := c.prevCounters[diskKey]
	c.prevCounters[diskKey] = mergeBaseline(prev, cur)
	c.alertMu.Unlock()

	if !hasPrev || !alertCfg.AlertOnAttrIncrease {
		return
	}

	checkIncrease := func(name string, before, after *int64) {
		if before == nil || after == nil || *after <= *before {
			return
		}
		msg := fmt.Sprintf("Disk %s %s increased from %d to %d", entry.DisplayName(), name, *before, *after)
		c.triggerRuleAlert(entry, "attr_"+name, "warning", "Disk Error Counter Increased", msg, alertCfg)
	}

	checkIncrease("reallocated_sectors", prev.Reallocated, cur.Reallocated)
	checkIncrease("pending_sectors", prev.Pending, cur.Pending)
	checkIncrease("uncorrectable_sectors", prev.Uncorrectable, cur.Uncorrectable)
	checkIncrease("nvme_media_errors", prev.NVMeMediaErr, cur.NVMeMediaErr)
	checkIncrease("scsi_grown_defects", prev.SCSIDefects, cur.SCSIDefects)
}

func (c *Collector) triggerSmartStatusAlert(entry config.DiskEntry, alertCfg config.AlertConfig) {
	diskKey := entry.StorageKey()
	stateKey := diskKey + "|smart_status"
	cooldown := c.effectiveCooldown(alertCfg)

	c.alertMu.Lock()
	last := c.lastNotified[stateKey]
	if !last.IsZero() && time.Since(last) < cooldown {
		c.activeAlerts[stateKey] = true
		c.alertMu.Unlock()
		return
	}
	c.lastNotified[stateKey] = time.Now()
	c.activeAlerts[stateKey] = true
	c.alertMu.Unlock()

	logx.Warnf("smart: SMART FAILED disk=%s sending notification", diskKey)
	c.persistAlertEvent(db.AlertEvent{
		Disk:      diskKey,
		Rule:      "smart_status",
		Severity:  "critical",
		Status:    "FAILED",
		Message:   fmt.Sprintf("Disk %s reported SMART failure", entry.DisplayName()),
		CreatedAt: time.Now().UTC(),
	})
	c.notifier.NotifyFailed(entry.DisplayName())
}

func (c *Collector) resolveSmartStatusAlert(entry config.DiskEntry) {
	diskKey := entry.StorageKey()
	stateKey := diskKey + "|smart_status"

	c.alertMu.Lock()
	wasFailed := c.activeAlerts[stateKey]
	if wasFailed {
		delete(c.lastNotified, stateKey)
		delete(c.activeSeverity, stateKey)
		c.activeAlerts[stateKey] = false
	}
	c.alertMu.Unlock()

	if wasFailed {
		logx.Warnf("smart: SMART RECOVERED disk=%s sending notification", diskKey)
		c.persistAlertEvent(db.AlertEvent{
			Disk:      diskKey,
			Rule:      "smart_status",
			Severity:  "info",
			Status:    "RECOVERED",
			Message:   fmt.Sprintf("Disk %s SMART status recovered", entry.DisplayName()),
			CreatedAt: time.Now().UTC(),
		})
		c.notifier.NotifyRecovered(entry.DisplayName())
	}
}

func severityRank(sev string) int {
	switch strings.ToLower(strings.TrimSpace(sev)) {
	case "critical":
		return 3
	case "warning":
		return 2
	case "info":
		return 1
	default:
		return 0
	}
}

func (c *Collector) triggerRuleAlert(entry config.DiskEntry, rule, severity, title, message string, alertCfg config.AlertConfig) {
	diskKey := entry.StorageKey()
	stateKey := diskKey + "|" + rule
	cooldown := c.effectiveCooldown(alertCfg)

	c.alertMu.Lock()
	last := c.lastNotified[stateKey]
	prevSev := c.activeSeverity[stateKey]
	escalated := severityRank(severity) > severityRank(prevSev)
	if !last.IsZero() && time.Since(last) < cooldown && !escalated {
		c.activeAlerts[stateKey] = true
		c.alertMu.Unlock()
		return
	}
	c.lastNotified[stateKey] = time.Now()
	c.activeAlerts[stateKey] = true
	c.activeSeverity[stateKey] = severity
	c.alertMu.Unlock()

	logx.Warnf("smart: alert triggered disk=%s rule=%s severity=%s", diskKey, rule, severity)
	c.persistAlertEvent(db.AlertEvent{
		Disk:      diskKey,
		Rule:      rule,
		Severity:  severity,
		Status:    "ALERT",
		Message:   message,
		CreatedAt: time.Now().UTC(),
	})
	if an, ok := c.notifier.(alertMessageNotifier); ok {
		an.NotifyAlert(diskKey, strings.ToUpper(severity), title, message)
	}
}

func (c *Collector) resolveRuleAlert(entry config.DiskEntry, rule, title, message string) {
	diskKey := entry.StorageKey()
	stateKey := diskKey + "|" + rule

	c.alertMu.Lock()
	wasActive := c.activeAlerts[stateKey]
	if wasActive {
		delete(c.lastNotified, stateKey)
		delete(c.activeSeverity, stateKey)
		c.activeAlerts[stateKey] = false
	}
	c.alertMu.Unlock()

	if !wasActive {
		return
	}
	logx.Infof("smart: alert resolved disk=%s rule=%s", diskKey, rule)
	c.persistAlertEvent(db.AlertEvent{
		Disk:      diskKey,
		Rule:      rule,
		Severity:  "info",
		Status:    "RECOVERED",
		Message:   message,
		CreatedAt: time.Now().UTC(),
	})
	if an, ok := c.notifier.(alertMessageNotifier); ok {
		an.NotifyAlert(diskKey, "RECOVERED", title, message)
	}
}

func (c *Collector) persistAlertEvent(ev db.AlertEvent) {
	store, ok := c.db.(alertEventStore)
	if !ok {
		return
	}
	if err := store.InsertAlertEvent(ev); err != nil {
		logx.Warnf("smart: persist alert event failed disk=%s rule=%s err=%v", ev.Disk, ev.Rule, err)
	}
}
