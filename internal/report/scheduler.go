package report

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/db"
	"github.com/lyq1996/diskmon/internal/logx"
	"github.com/lyq1996/diskmon/internal/notify"
	"github.com/lyq1996/diskmon/internal/smart"
	"github.com/robfig/cron/v3"
)

const (
	defaultReportIntervalSeconds = config.DefaultReportInterval
	minReportIntervalSeconds     = config.MinReportInterval
	ReportStatusIdle             = "idle"
	ReportStatusSent             = "sent"
	ReportStatusFailed           = "failed"
	ReportStatusSkipped          = "skipped"
)

var cronExprParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

func ValidateCronExpr(expr string) error {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		return fmt.Errorf("cron expression is empty")
	}
	sched, err := cronExprParser.Parse(trimmed)
	if err != nil {
		return err
	}
	t1 := sched.Next(time.Now())
	if t1.IsZero() {
		return fmt.Errorf("cron expression has no upcoming schedule")
	}
	t2 := sched.Next(t1)
	if !t2.IsZero() && t2.Sub(t1) < time.Duration(minReportIntervalSeconds)*time.Second {
		return fmt.Errorf("cron schedule interval must be at least %d seconds", minReportIntervalSeconds)
	}
	return nil
}

type StatusSnapshot struct {
	LastStatus    string    `json:"last_status"`
	LastReason    string    `json:"last_reason,omitempty"`
	LastError     string    `json:"last_error,omitempty"`
	LastAttemptAt time.Time `json:"last_attempt_at,omitempty"`
	LastSentAt    time.Time `json:"last_sent_at,omitempty"`
	NextRunAt     time.Time `json:"next_run_at,omitempty"`
}

type ConfigReader interface {
	GetSmartReport() config.SmartReportConfig
	GetDiskEntries() []config.DiskEntry
}

type alertConfigReader interface {
	GetAlerts() config.AlertConfig
}

type SmartStore interface {
	GetLatestSmartRecord(disk string) (*db.SmartRecord, error)
}

type MessageDispatcher interface {
	DispatchAsync(ctx context.Context, msg notify.Message)
}

type SyncDispatcher interface {
	DispatchSync(ctx context.Context, msg notify.Message) notify.DispatchSummary
}

type Scheduler struct {
	cfg        ConfigReader
	db         SmartStore
	dispatcher MessageDispatcher

	ctx        context.Context
	cancel     context.CancelFunc
	wg         sync.WaitGroup
	startOnce  sync.Once
	stopOnce   sync.Once
	reconfigCh chan struct{}
	sendNowCh  chan struct{}
	periodicCh chan struct{}

	statusMu sync.RWMutex
	running  bool
	status   StatusSnapshot
}

func NewScheduler(cfg ConfigReader, database SmartStore, dispatcher MessageDispatcher) *Scheduler {
	ctx, cancel := context.WithCancel(context.Background())
	return &Scheduler{
		cfg:        cfg,
		db:         database,
		dispatcher: dispatcher,
		ctx:        ctx,
		cancel:     cancel,
		reconfigCh: make(chan struct{}, 1),
		sendNowCh:  make(chan struct{}, 1),
		periodicCh: make(chan struct{}, 1),
		status: StatusSnapshot{
			LastStatus: ReportStatusIdle,
		},
	}
}

func (s *Scheduler) Start() {
	s.startOnce.Do(func() {
		cfg := config.NormalizeSmartReport(s.cfg.GetSmartReport())
		logx.Infof(
			"report: scheduler start enabled=%v mode=%s interval_sec=%d cron=%q include_healthy=%v send_on_startup=%v",
			cfg.Enabled,
			cfg.Mode,
			cfg.Interval,
			cfg.CronExpr,
			cfg.IncludeHealthy,
			cfg.SendOnStartup,
		)
		s.statusMu.Lock()
		s.running = true
		s.statusMu.Unlock()
		s.wg.Add(1)
		go func() {
			defer func() {
				s.statusMu.Lock()
				s.running = false
				s.statusMu.Unlock()
				s.wg.Done()
			}()
			s.runLoop()
		}()
	})
}

func (s *Scheduler) Stop() {
	s.stopOnce.Do(func() {
		logx.Infof("report: scheduler stop")
		s.cancel()
		s.wg.Wait()
	})
}

func (s *Scheduler) Reconfigure() {
	select {
	case s.reconfigCh <- struct{}{}:
		logx.Debugf("report: reconfigure requested")
	default:
		logx.Debugf("report: reconfigure ignored queue_full=true")
	}
}

func (s *Scheduler) SendNow() error {
	s.statusMu.RLock()
	running := s.running
	s.statusMu.RUnlock()
	if !running || s.ctx.Err() != nil {
		return fmt.Errorf("smart report scheduler is not running")
	}
	select {
	case s.sendNowCh <- struct{}{}:
		logx.Infof("report: send-now requested")
		return nil
	default:
		return fmt.Errorf("smart report task already queued")
	}
}

func (s *Scheduler) GetStatus() StatusSnapshot {
	s.statusMu.RLock()
	defer s.statusMu.RUnlock()
	return s.status
}

func (s *Scheduler) setNextRunAt(t time.Time) {
	s.statusMu.Lock()
	s.status.NextRunAt = t
	s.statusMu.Unlock()
}

func (s *Scheduler) runLoop() {
	cfg := config.NormalizeSmartReport(s.cfg.GetSmartReport())
	runnerStop := s.startRunner(cfg)
	defer func() {
		if runnerStop != nil {
			runnerStop()
		}
	}()

	if cfg.Enabled && cfg.SendOnStartup {
		s.sendReport("startup", cfg)
	}

	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.periodicCh:
			current := config.NormalizeSmartReport(s.cfg.GetSmartReport())
			if !current.Enabled {
				s.markSkipped("periodic", "smart report is disabled")
				logx.Debugf("report: periodic send skipped enabled=false")
				continue
			}
			s.sendReport("periodic", current)
		case <-s.sendNowCh:
			current := config.NormalizeSmartReport(s.cfg.GetSmartReport())
			s.sendReport("manual", current)
		case <-s.reconfigCh:
			if runnerStop != nil {
				runnerStop()
			}
			drainSignal(s.periodicCh)
			current := config.NormalizeSmartReport(s.cfg.GetSmartReport())
			runnerStop = s.startRunner(current)
			logx.Debugf("report: loop reconfigured mode=%s interval_sec=%d cron=%q", current.Mode, current.Interval, current.CronExpr)
		}
	}
}

func drainSignal(ch chan struct{}) {
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}

func (s *Scheduler) startRunner(cfg config.SmartReportConfig) func() {
	if !cfg.Enabled {
		s.setNextRunAt(time.Time{})
		return func() {}
	}
	if cfg.Mode == config.SmartReportModeCron {
		stop, err := s.startCronRunner(cfg.CronExpr)
		if err == nil {
			return stop
		}
		s.setNextRunAt(time.Time{})
		s.markFailed("schedule", fmt.Sprintf("invalid cron expression: %v", err))
		logx.Warnf("report: start cron runner failed expr=%q err=%v", cfg.CronExpr, err)
		return func() {}
	}
	return s.startIntervalRunner(cfg.Interval)
}

func (s *Scheduler) startIntervalRunner(interval int) func() {
	every := time.Duration(normalizeIntervalSeconds(interval)) * time.Second
	s.setNextRunAt(time.Now().UTC().Add(every))
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	var closeOnce sync.Once
	go func() {
		defer close(doneCh)
		ticker := time.NewTicker(every)
		defer ticker.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-stopCh:
				return
			case <-ticker.C:
				s.setNextRunAt(time.Now().UTC().Add(every))
				s.enqueuePeriodic()
			}
		}
	}()
	return func() {
		closeOnce.Do(func() { close(stopCh) })
		<-doneCh
	}
}

func (s *Scheduler) startCronRunner(expr string) (func(), error) {
	if err := ValidateCronExpr(expr); err != nil {
		return nil, err
	}
	c := cron.New(cron.WithParser(cronExprParser))
	var entryID cron.EntryID
	var err error
	entryID, err = c.AddFunc(expr, func() {
		if entry := c.Entry(entryID); !entry.Next.IsZero() {
			s.setNextRunAt(entry.Next.UTC())
		}
		s.enqueuePeriodic()
	})
	if err != nil {
		return nil, err
	}
	c.Start()
	if entry := c.Entry(entryID); !entry.Next.IsZero() {
		s.setNextRunAt(entry.Next.UTC())
	}
	var stopOnce sync.Once
	return func() {
		stopOnce.Do(func() {
			ctx := c.Stop()
			if ctx != nil {
				<-ctx.Done()
			}
		})
	}, nil
}

func (s *Scheduler) enqueuePeriodic() {
	select {
	case s.periodicCh <- struct{}{}:
	default:
	}
}

func (s *Scheduler) sendReport(reason string, cfg config.SmartReportConfig) {
	now := time.Now().UTC()
	s.statusMu.Lock()
	s.status.LastAttemptAt = now
	s.status.LastReason = reason
	s.status.LastError = ""
	s.statusMu.Unlock()

	if s.dispatcher == nil {
		s.markFailed(reason, "dispatcher not ready")
		logx.Warnf("report: dispatcher not ready reason=%s", reason)
		return
	}
	msg, err := s.buildMessage(reason, cfg)
	if err != nil {
		s.markFailed(reason, err.Error())
		logx.Warnf("report: build message failed reason=%s err=%v", reason, err)
		return
	}

	if syncDisp, ok := s.dispatcher.(SyncDispatcher); ok {
		summary := syncDisp.DispatchSync(s.ctx, msg)
		switch {
		case summary.ActiveSenders == 0 && summary.Failed == 0:
			s.markSkipped(reason, "no enabled notification channels")
			logx.Infof("report: report skipped reason=%s no_enabled_channels=true", reason)
		case summary.Succeeded == 0:
			errMsg := strings.Join(summary.Errors, "; ")
			if errMsg == "" {
				errMsg = "all notification channels failed"
			}
			s.markFailed(reason, errMsg)
			logx.Warnf("report: report delivery failed reason=%s errors=%q", reason, errMsg)
		case summary.Failed > 0:
			errMsg := fmt.Sprintf("delivered %d/%d channels (%s)", summary.Succeeded, summary.ActiveSenders, strings.Join(summary.Errors, "; "))
			s.markSent(reason, errMsg)
			logx.Warnf("report: report partially sent reason=%s detail=%q", reason, errMsg)
		default:
			s.markSent(reason, "")
			logx.Infof("report: report sent reason=%s status=%s channels=%d", reason, msg.Status, summary.Succeeded)
		}
		return
	}

	s.dispatcher.DispatchAsync(s.ctx, msg)
	s.markSent(reason, "")
	logx.Infof("report: report dispatched reason=%s status=%s", reason, msg.Status)
}

func (s *Scheduler) markSent(reason, warning string) {
	now := time.Now().UTC()
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	s.status.LastStatus = ReportStatusSent
	s.status.LastReason = reason
	s.status.LastError = warning
	s.status.LastSentAt = now
	if s.status.LastAttemptAt.IsZero() {
		s.status.LastAttemptAt = now
	}
}

func (s *Scheduler) markFailed(reason, errMsg string) {
	now := time.Now().UTC()
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	s.status.LastStatus = ReportStatusFailed
	s.status.LastReason = reason
	s.status.LastError = errMsg
	if s.status.LastAttemptAt.IsZero() {
		s.status.LastAttemptAt = now
	}
}

func (s *Scheduler) markSkipped(reason, why string) {
	now := time.Now().UTC()
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	s.status.LastStatus = ReportStatusSkipped
	s.status.LastReason = reason
	s.status.LastError = why
	s.status.LastAttemptAt = now
}

func (s *Scheduler) buildMessage(reason string, cfg config.SmartReportConfig) (notify.Message, error) {
	now := time.Now().UTC()
	disks := s.cfg.GetDiskEntries()
	if len(disks) == 0 {
		body := fmt.Sprintf(
			"Reason: %s\nGeneratedAt: %s\nSummary: no disks configured.",
			reason,
			now.Format(time.RFC3339),
		)
		return notify.Message{
			Disk:       "all-disks",
			Status:     "REPORT_WARN",
			Title:      "DiskMon SMART Report",
			Body:       body,
			OccurredAt: now,
		}, nil
	}

	type diskSummary struct {
		Display     string
		Status      string
		Temperature string
		Model       string
		CollectedAt string
		Note        string
	}

	alertCfg := config.DefaultAlertConfig()
	if ar, ok := s.cfg.(alertConfigReader); ok {
		alertCfg = config.NormalizeAlertConfig(ar.GetAlerts())
	}

	summaries := make([]diskSummary, 0, len(disks))
	healthyCount := 0
	warningCount := 0
	failedCount := 0
	unknownCount := 0
	noDataCount := 0
	errorCount := 0

	for _, disk := range disks {
		item := diskSummary{
			Display:     disk.DisplayName(),
			Status:      "NO_DATA",
			CollectedAt: "-",
		}

		rec, err := s.db.GetLatestSmartRecord(disk.StorageKey())
		if err != nil {
			item.Status = "ERROR"
			item.Note = "db_read_failed"
			errorCount++
			summaries = append(summaries, item)
			continue
		}
		if rec == nil {
			noDataCount++
			summaries = append(summaries, item)
			continue
		}

		item.CollectedAt = rec.CollectedAt.UTC().Format(time.RFC3339)
		parsed, parseErr := smart.ParseSummary([]byte(rec.RawJSON))
		if parseErr != nil {
			item.Status = smart.StatusUnknown
			item.Note = "invalid_json"
			unknownCount++
			summaries = append(summaries, item)
			continue
		}
		item.Model = trimText(parsed.Model, 64)
		var notes []string
		if parsed.TemperatureC != nil {
			item.Temperature = fmt.Sprintf("%.0fC", *parsed.TemperatureC)
			lvl := smart.ClassifyTempLevel(*parsed.TemperatureC, parsed.Protocol, alertCfg)
			if lvl == smart.TempLevelHot {
				notes = append(notes, "temp_critical")
			} else if lvl == smart.TempLevelWarm {
				notes = append(notes, "temp_high")
			}
		}
		if parsed.NVMeCriticalWarning != nil && *parsed.NVMeCriticalWarning > 0 {
			notes = append(notes, fmt.Sprintf("nvme_critical_warning=%d", *parsed.NVMeCriticalWarning))
		}
		if parsed.NVMePercentageUsed != nil && *parsed.NVMePercentageUsed >= int64(alertCfg.NVMeWearWarnPct) {
			notes = append(notes, fmt.Sprintf("nvme_wear=%d%%", *parsed.NVMePercentageUsed))
		}
		item.Note = strings.Join(notes, ",")
		item.Status = parsed.Status
		switch parsed.Status {
		case smart.StatusPassed:
			if len(notes) > 0 {
				item.Status = "WARNING"
				warningCount++
			} else {
				healthyCount++
			}
		case smart.StatusFailed:
			failedCount++
		default:
			unknownCount++
		}
		summaries = append(summaries, item)
	}

	status := "REPORT_OK"
	if failedCount > 0 || warningCount > 0 || unknownCount > 0 || noDataCount > 0 || errorCount > 0 {
		status = "REPORT_WARN"
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("Reason: %s\n", reason))
	b.WriteString(fmt.Sprintf("GeneratedAt: %s\n", now.Format(time.RFC3339)))
	b.WriteString(fmt.Sprintf(
		"Summary: total=%d healthy=%d warning=%d failed=%d unknown=%d no_data=%d errors=%d\n",
		len(disks),
		healthyCount,
		warningCount,
		failedCount,
		unknownCount,
		noDataCount,
		errorCount,
	))

	included := 0
	for _, item := range summaries {
		if !cfg.IncludeHealthy && item.Status == smart.StatusPassed {
			continue
		}
		included++
		b.WriteString("- ")
		b.WriteString(item.Display)
		b.WriteString(" | ")
		b.WriteString(item.Status)
		if item.Temperature != "" {
			b.WriteString(" | temp=")
			b.WriteString(item.Temperature)
		}
		if item.Model != "" {
			b.WriteString(" | model=")
			b.WriteString(item.Model)
		}
		b.WriteString(" | collected_at=")
		b.WriteString(item.CollectedAt)
		if item.Note != "" {
			b.WriteString(" | note=")
			b.WriteString(item.Note)
		}
		b.WriteString("\n")
	}
	if included == 0 {
		b.WriteString("- No disk details selected for this report.\n")
	}

	return notify.Message{
		Disk:       "all-disks",
		Status:     status,
		Title:      "DiskMon SMART Report",
		Body:       strings.TrimSpace(b.String()),
		OccurredAt: now,
	}, nil
}

func trimText(s string, max int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if max <= 0 || len(runes) <= max {
		return s
	}
	if max <= 3 {
		return string(runes[:max])
	}
	return string(runes[:max-3]) + "..."
}

func normalizeIntervalSeconds(interval int) int {
	if interval <= 0 {
		return defaultReportIntervalSeconds
	}
	if interval < minReportIntervalSeconds {
		return minReportIntervalSeconds
	}
	return interval
}
