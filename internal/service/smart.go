package service

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/lyq1996/diskmon/internal/config"
	"github.com/lyq1996/diskmon/internal/db"
	"github.com/lyq1996/diskmon/internal/logx"
	"github.com/lyq1996/diskmon/internal/notify"
	"github.com/lyq1996/diskmon/internal/smart"
)

const (
	defaultQueryLimit = 100
	maxQueryLimit     = 1000
	sparklinePoints   = 12
)

type DiskOverview struct {
	Key                  string                `json:"key"`
	Disk                 string                `json:"disk"`
	Type                 string                `json:"type,omitempty"`
	Label                string                `json:"label,omitempty"`
	PowerMode            string                `json:"power_mode,omitempty"`
	Model                string                `json:"model"`
	SerialNumber         string                `json:"serial_number,omitempty"`
	Protocol             string                `json:"protocol,omitempty"`
	Capacity             string                `json:"capacity"`
	CapacityBytes        int64                 `json:"capacity_bytes,omitempty"`
	Temperature          string                `json:"temperature"`
	TemperatureC         *float64              `json:"temperature_c,omitempty"`
	TempLevel            string                `json:"temp_level,omitempty"`
	TempSparkline        []float64             `json:"temp_sparkline,omitempty"`
	PowerOnHours         *int64                `json:"power_on_hours,omitempty"`
	PowerOnDisplay       string                `json:"power_on_display,omitempty"`
	ReallocatedSectors   *int64                `json:"reallocated_sectors,omitempty"`
	PendingSectors       *int64                `json:"pending_sectors,omitempty"`
	UncorrectableSectors *int64                `json:"uncorrectable_sectors,omitempty"`
	NVMePercentageUsed   *int64                `json:"nvme_percentage_used,omitempty"`
	NVMeMediaErrors      *int64                `json:"nvme_media_errors,omitempty"`
	SCSIGrownDefects     *int64                `json:"scsi_grown_defects,omitempty"`
	Health               string                `json:"health"`
	SmartStatus          string                `json:"smart_status"`
	Standby              bool                  `json:"standby"`
	LastError            string                `json:"last_error,omitempty"`
	ConsecutiveErrors    int                   `json:"consecutive_errors,omitempty"`
	LastUpdated          string                `json:"last_updated"`
	LastUpdatedUnix      int64                 `json:"last_updated_unix,omitempty"`
	SelfTests            []smart.SelfTestEntry `json:"self_tests,omitempty"`
}

type DashboardSummary struct {
	Total         int      `json:"total"`
	Healthy       int      `json:"healthy"`
	Warning       int      `json:"warning"`
	Unknown       int      `json:"unknown"`
	Standby       int      `json:"standby"`
	MaxTempC      *float64 `json:"max_temp_c,omitempty"`
	MaxTemp       string   `json:"max_temp,omitempty"`
	Collecting    bool     `json:"collecting"`
	LastCollectAt string   `json:"last_collect_at,omitempty"`
}

type DashboardOverview struct {
	Summary DashboardSummary `json:"summary"`
	Disks   []DiskOverview   `json:"disks"`
}

type SmartRecordMeta struct {
	ID          int64  `json:"id"`
	CollectedAt string `json:"collected_at"`
}

type SmartRecordDetail struct {
	Record json.RawMessage  `json:"record"`
	Detail smart.DetailView `json:"detail"`
}

type SmartTrendPoint struct {
	CollectedAt string  `json:"collected_at"`
	Value       float64 `json:"value"`
}

type SmartTrendResult struct {
	Points          []SmartTrendPoint
	TotalRecords    int
	MatchedRecords  int
	NonNumericCount int
}

type AlertEventItem struct {
	ID        int64  `json:"id"`
	Disk      string `json:"disk"`
	Rule      string `json:"rule"`
	Severity  string `json:"severity"`
	Status    string `json:"status"`
	Message   string `json:"message"`
	CreatedAt string `json:"created_at"`
}

func (s *Service) GetDashboardOverview() DashboardOverview {
	return s.buildDashboardOverview(true)
}

func (s *Service) buildDashboardOverview(includeSparkline bool) DashboardOverview {
	entries := s.cfg.GetDiskEntries()
	overview := DashboardOverview{
		Disks: make([]DiskOverview, 0, len(entries)),
	}
	if sr, ok := s.collector.(collectorStatusReader); ok {
		st := sr.Status()
		overview.Summary.Collecting = st.Collecting
		overview.Summary.LastCollectAt = formatTimeOrEmpty(st.LastCollectAt)
	}
	if len(entries) == 0 {
		return overview
	}

	keys := make([]string, 0, len(entries))
	for _, entry := range entries {
		keys = append(keys, entry.StorageKey())
	}

	var recentByDisk map[string][]*db.SmartRecord
	var latestByDisk map[string]*db.SmartRecord
	if includeSparkline {
		if rs, ok := s.db.(recentSmartStore); ok {
			if recs, err := rs.GetRecentSmartRecordsByDisk(keys, sparklinePoints); err == nil {
				recentByDisk = recs
			} else {
				logx.Warnf("service: recent records query failed err=%v", err)
			}
		}
	}
	if recentByDisk == nil {
		if bs, ok := s.db.(batchSmartStore); ok {
			if recs, err := bs.GetLatestSmartRecords(keys); err == nil {
				latestByDisk = recs
			}
		}
	}

	var runtimeStates map[string]smart.DiskRuntimeState
	if dr, ok := s.collector.(diskRuntimeStateReader); ok {
		runtimeStates = dr.GetDiskStates()
	}

	alertCfg := config.DefaultAlertConfig()
	if ext, ok := s.cfg.(extendedConfigStore); ok {
		alertCfg = ext.GetAlerts()
	}

	for _, entry := range entries {
		key := entry.StorageKey()
		var rec *db.SmartRecord
		var latestParsed *smart.Summary
		var spark []float64

		if recentByDisk != nil {
			list := recentByDisk[key]
			if len(list) > 0 {
				rec = list[0]
				for i := len(list) - 1; i >= 0; i-- {
					if p, err := smart.ParseSummary([]byte(list[i].RawJSON)); err == nil {
						if p.TemperatureC != nil {
							spark = append(spark, *p.TemperatureC)
						}
						if i == 0 {
							cp := p
							latestParsed = &cp
						}
					}
				}
			}
		} else if latestByDisk != nil {
			rec = latestByDisk[key]
		} else {
			var err error
			rec, err = s.db.GetLatestSmartRecord(key)
			if err != nil {
				logx.Warnf("service: dashboard record unavailable disk=%s err=%v", key, err)
			}
		}

		item := DiskOverview{
			Key:           key,
			Disk:          entry.Path,
			Type:          entry.Type,
			Label:         entry.Label,
			PowerMode:     entry.PowerMode,
			Health:        smart.HealthUnknown,
			TempSparkline: spark,
		}
		if runtimeStates != nil {
			if st, ok := runtimeStates[key]; ok {
				item.Standby = st.Standby
				item.LastError = st.LastError
				item.ConsecutiveErrors = st.ConsecutiveErrors
			}
		}
		if rec != nil {
			item.LastUpdated = rec.CollectedAt.UTC().Format(time.RFC3339)
			item.LastUpdatedUnix = rec.CollectedAt.UTC().Unix()
			parsed := latestParsed
			if parsed == nil {
				if p, err := smart.ParseSummary([]byte(rec.RawJSON)); err == nil {
					parsed = &p
				}
			}
			if parsed != nil {
				item.Model = parsed.Model
				item.SerialNumber = parsed.SerialNumber
				item.Protocol = parsed.Protocol
				item.Capacity = parsed.Capacity
				item.CapacityBytes = parsed.CapacityBytes
				item.Temperature = parsed.Temperature
				item.TemperatureC = parsed.TemperatureC
				if parsed.TemperatureC != nil {
					item.TempLevel = smart.ClassifyTempLevel(*parsed.TemperatureC, parsed.Protocol, alertCfg)
				}
				item.PowerOnHours = parsed.PowerOnHours
				if parsed.PowerOnHours != nil {
					item.PowerOnDisplay = smart.FormatPowerOnHours(*parsed.PowerOnHours)
				}
				item.ReallocatedSectors = parsed.ReallocatedSectors
				item.PendingSectors = parsed.PendingSectors
				item.UncorrectableSectors = parsed.UncorrectableSectors
				item.NVMePercentageUsed = parsed.NVMePercentageUsed
				item.NVMeMediaErrors = parsed.NVMeMediaErrors
				item.SCSIGrownDefects = parsed.SCSIGrownDefects
				item.Health = parsed.Health
				item.SmartStatus = parsed.Status
				item.SelfTests = parsed.SelfTests
			}
		}

		overview.Summary.Total++
		if item.Standby {
			overview.Summary.Standby++
		}
		switch item.Health {
		case smart.HealthGood:
			overview.Summary.Healthy++
		case smart.HealthWarning:
			overview.Summary.Warning++
		default:
			overview.Summary.Unknown++
		}
		if item.TemperatureC != nil {
			if overview.Summary.MaxTempC == nil || *item.TemperatureC > *overview.Summary.MaxTempC {
				v := *item.TemperatureC
				overview.Summary.MaxTempC = &v
				overview.Summary.MaxTemp = fmt.Sprintf("%.0f°C", v)
			}
		}
		overview.Disks = append(overview.Disks, item)
	}

	return overview
}

func (s *Service) ScanDisks(ctx context.Context) ([]smart.ScannedDisk, *ServiceError) {
	if s.scanner == nil {
		return nil, &ServiceError{Code: "UNAVAILABLE", Message: "disk scanner is unavailable", HTTPStatus: 503}
	}
	found, err := s.scanner.Scan(ctx)
	if err != nil {
		logx.Warnf("service: ScanDisks failed err=%v", err)
		return nil, &ServiceError{Code: "UNAVAILABLE", Message: err.Error(), HTTPStatus: 503}
	}
	existing := s.cfg.GetDiskEntries()
	monitoredKeys := make(map[string]struct{}, len(existing))
	monitoredPlainPaths := make(map[string]struct{}, len(existing))
	for _, e := range existing {
		monitoredKeys[e.StorageKey()] = struct{}{}
		if !config.IsMultiDiskControllerType(e.Type) {
			monitoredPlainPaths[strings.TrimSpace(e.Path)] = struct{}{}
		}
	}
	for i := range found {
		entry := config.DiskEntry{Path: found[i].Path, Type: found[i].Type}
		_, byKey := monitoredKeys[entry.StorageKey()]
		if config.IsMultiDiskControllerType(found[i].Type) {
			found[i].AlreadyMonitored = byKey
			continue
		}
		_, byPath := monitoredPlainPaths[strings.TrimSpace(found[i].Path)]
		_, byID := monitoredPlainPaths[strings.TrimSpace(found[i].ByIDPath)]
		found[i].AlreadyMonitored = byKey || byPath || (found[i].ByIDPath != "" && byID)
	}
	return found, nil
}

func (s *Service) StartSelfTest(ctx context.Context, diskKey, mode string) (string, *ServiceError) {
	validMode, err := smart.ValidateSelfTestMode(mode)
	if err != nil {
		return "", &ServiceError{Code: "INVALID_ARGUMENT", Message: err.Error(), HTTPStatus: 400}
	}
	target := strings.TrimSpace(diskKey)
	if target == "" {
		return "", &ServiceError{Code: "INVALID_ARGUMENT", Message: "disk parameter required", HTTPStatus: 400}
	}
	entries := s.cfg.GetDiskEntries()
	var matched *config.DiskEntry
	for _, entry := range entries {
		if entry.StorageKey() == target {
			cp := entry
			matched = &cp
			break
		}
	}
	if matched == nil {
		var pathMatches []config.DiskEntry
		for _, entry := range entries {
			if strings.TrimSpace(entry.Path) == target {
				pathMatches = append(pathMatches, entry)
			}
		}
		if len(pathMatches) == 1 {
			cp := pathMatches[0]
			matched = &cp
		} else if len(pathMatches) > 1 {
			return "", &ServiceError{Code: "INVALID_ARGUMENT", Message: "ambiguous disk path; specify full disk storage key", HTTPStatus: 400}
		}
	}
	if matched == nil {
		return "", &ServiceError{Code: "NOT_FOUND", Message: "disk is not in monitored devices", HTTPStatus: 404}
	}
	if s.selfTester == nil {
		return "", &ServiceError{Code: "UNAVAILABLE", Message: "self-test runner unavailable", HTTPStatus: 503}
	}
	msg, runErr := s.selfTester.StartSelfTest(ctx, *matched, validMode)
	if runErr != nil {
		logx.Warnf("service: StartSelfTest failed disk=%s mode=%s err=%v", matched.StorageKey(), validMode, runErr)
		return "", &ServiceError{Code: "UNAVAILABLE", Message: runErr.Error(), HTTPStatus: 503}
	}
	logx.Infof("service: StartSelfTest ok disk=%s mode=%s", matched.StorageKey(), validMode)
	return msg, nil
}

func (s *Service) GetAlertEvents(disk string, limit int) ([]AlertEventItem, *ServiceError) {
	store, ok := s.db.(alertHistoryStore)
	if !ok {
		return []AlertEventItem{}, nil
	}
	limit = clampQueryLimit(limit)
	events, err := store.GetAlertEvents(strings.TrimSpace(disk), limit)
	if err != nil {
		logx.Errorf("service: GetAlertEvents db failed err=%v", err)
		return nil, &ServiceError{Code: "INTERNAL", Message: "database error", HTTPStatus: 500}
	}
	out := make([]AlertEventItem, 0, len(events))
	for _, ev := range events {
		out = append(out, AlertEventItem{
			ID:        ev.ID,
			Disk:      ev.Disk,
			Rule:      ev.Rule,
			Severity:  ev.Severity,
			Status:    ev.Status,
			Message:   ev.Message,
			CreatedAt: ev.CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	return out, nil
}

func (s *Service) GetRecentLogs(lines int) ([]string, *ServiceError) {
	logPath := strings.TrimSpace(logx.ActiveLogPath())
	if logPath == "" {
		logPath = s.runtimeLogPath
	}
	rawLines, err := logx.ReadTailLines(logPath, lines)
	if err != nil {
		logx.Warnf("service: GetRecentLogs failed err=%v", err)
		return nil, &ServiceError{Code: "INTERNAL", Message: "failed to read log file", HTTPStatus: 500}
	}
	out := make([]string, len(rawLines))
	for i, line := range rawLines {
		out[i] = notify.SanitizeTextForLog(line)
	}
	return out, nil
}

func (s *Service) GetSmartRecordDetailByID(id int64) (*SmartRecordDetail, *ServiceError) {
	raw, svcErr := s.GetSmartRecordRawByID(id)
	if svcErr != nil {
		return nil, svcErr
	}
	alertCfg := config.DefaultAlertConfig()
	if ext, ok := s.cfg.(extendedConfigStore); ok {
		alertCfg = ext.GetAlerts()
	}
	detail, err := smart.BuildDetailView(raw, alertCfg)
	if err != nil {
		logx.Warnf("service: BuildDetailView failed id=%d err=%v", id, err)
	}
	return &SmartRecordDetail{
		Record: raw,
		Detail: detail,
	}, nil
}

func (s *Service) GetSmartHistory(disk string, limit int) ([]SmartRecordMeta, *ServiceError) {
	disk = strings.TrimSpace(disk)
	logx.Debugf("service: GetSmartHistory start disk=%q limit=%d", disk, limit)
	if disk == "" {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "disk parameter required", HTTPStatus: 400}
	}
	limit = clampQueryLimit(limit)
	records, err := s.db.GetSmartRecordsMeta(disk, limit)
	if err != nil {
		logx.Errorf("service: GetSmartHistory db failed disk=%q limit=%d err=%v", disk, limit, err)
		return nil, &ServiceError{Code: "INTERNAL", Message: "database error", HTTPStatus: 500}
	}
	out := make([]SmartRecordMeta, 0, len(records))
	for _, rec := range records {
		out = append(out, SmartRecordMeta{
			ID:          rec.ID,
			CollectedAt: rec.CollectedAt.UTC().Format(time.RFC3339),
		})
	}
	logx.Debugf("service: GetSmartHistory done disk=%q records=%d", disk, len(out))
	return out, nil
}

func (s *Service) GetSmartRecordRawByID(id int64) (json.RawMessage, *ServiceError) {
	logx.Debugf("service: GetSmartRecordRawByID start id=%d", id)
	if id <= 0 {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "invalid id", HTTPStatus: 400}
	}
	record, err := s.db.GetSmartRecordByID(id)
	if err != nil {
		logx.Errorf("service: GetSmartRecordRawByID db failed id=%d err=%v", id, err)
		return nil, &ServiceError{Code: "INTERNAL", Message: "database error", HTTPStatus: 500}
	}
	if record == nil {
		return nil, &ServiceError{Code: "NOT_FOUND", Message: "record not found", HTTPStatus: 404}
	}
	if !json.Valid([]byte(record.RawJSON)) {
		return nil, &ServiceError{Code: "INTERNAL", Message: "corrupted smart record JSON", HTTPStatus: 500}
	}
	logx.Debugf("service: GetSmartRecordRawByID done id=%d bytes=%d", id, len(record.RawJSON))
	return json.RawMessage(record.RawJSON), nil
}

func (s *Service) GetLatestSmartRecordRaw(disk string) (json.RawMessage, *ServiceError) {
	disk = strings.TrimSpace(disk)
	logx.Debugf("service: GetLatestSmartRecordRaw start disk=%q", disk)
	if disk == "" {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "disk not specified", HTTPStatus: 400}
	}
	record, err := s.db.GetLatestSmartRecord(disk)
	if err != nil {
		logx.Errorf("service: GetLatestSmartRecordRaw db failed disk=%q err=%v", disk, err)
		return nil, &ServiceError{Code: "INTERNAL", Message: "database error", HTTPStatus: 500}
	}
	if record == nil {
		return nil, &ServiceError{Code: "NOT_FOUND", Message: "no data", HTTPStatus: 404}
	}
	if !json.Valid([]byte(record.RawJSON)) {
		return nil, &ServiceError{Code: "INTERNAL", Message: "corrupted smart record JSON", HTTPStatus: 500}
	}
	logx.Debugf("service: GetLatestSmartRecordRaw done disk=%q bytes=%d", disk, len(record.RawJSON))
	return json.RawMessage(record.RawJSON), nil
}

func (s *Service) GetLatestSmartRecordModel(disk string) (*db.SmartRecord, *ServiceError) {
	disk = strings.TrimSpace(disk)
	logx.Debugf("service: GetLatestSmartRecordModel start disk=%q", disk)
	if disk == "" {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "disk not specified", HTTPStatus: 400}
	}
	record, err := s.db.GetLatestSmartRecord(disk)
	if err != nil {
		logx.Errorf("service: GetLatestSmartRecordModel db failed disk=%q err=%v", disk, err)
		return nil, &ServiceError{Code: "INTERNAL", Message: "database error", HTTPStatus: 500}
	}
	if record != nil {
		logx.Debugf("service: GetLatestSmartRecordModel done disk=%q id=%d", disk, record.ID)
	}
	return record, nil
}

func (s *Service) GetSmartTrend(disk, path string, limit int) (*SmartTrendResult, *ServiceError) {
	disk = strings.TrimSpace(disk)
	path = strings.TrimSpace(path)
	logx.Debugf("service: GetSmartTrend start disk=%q path=%q limit=%d", disk, path, limit)
	if disk == "" || path == "" {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "disk and path parameters required", HTTPStatus: 400}
	}
	limit = clampQueryLimit(limit)
	records, err := s.db.GetSmartRecords(disk, limit)
	if err != nil {
		logx.Errorf("service: GetSmartTrend db failed disk=%q path=%q limit=%d err=%v", disk, path, limit, err)
		return nil, &ServiceError{Code: "INTERNAL", Message: "database error", HTTPStatus: 500}
	}
	points := make([]SmartTrendPoint, 0, len(records))
	nonNumeric := 0
	for i := len(records) - 1; i >= 0; i-- {
		rec := records[i]
		parsed, err := decodeJSONValue([]byte(rec.RawJSON))
		if err != nil {
			continue
		}
		if fval, ok := smart.ExtractNumericByPath(parsed, path); ok {
			points = append(points, SmartTrendPoint{
				CollectedAt: rec.CollectedAt.UTC().Format(time.RFC3339),
				Value:       fval,
			})
		} else if _, exists := extractValueByPath(parsed, path); exists {
			nonNumeric++
		}
	}
	result := &SmartTrendResult{
		Points:          points,
		TotalRecords:    len(records),
		MatchedRecords:  len(points),
		NonNumericCount: nonNumeric,
	}
	logx.Debugf("service: GetSmartTrend done disk=%q path=%q points=%d total=%d non_numeric=%d", disk, path, result.MatchedRecords, result.TotalRecords, result.NonNumericCount)
	return result, nil
}

func (s *Service) GetSmartTrendCSV(disk, path string, limit int) (string, *ServiceError) {
	trend, svcErr := s.GetSmartTrend(disk, path, limit)
	if svcErr != nil {
		return "", svcErr
	}
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"collected_at", "value"})
	for _, pt := range trend.Points {
		_ = w.Write([]string{pt.CollectedAt, strconv.FormatFloat(pt.Value, 'f', -1, 64)})
	}
	w.Flush()
	return buf.String(), nil
}

func clampQueryLimit(limit int) int {
	if limit <= 0 {
		return defaultQueryLimit
	}
	if limit > maxQueryLimit {
		return maxQueryLimit
	}
	return limit
}

func decodeJSONValue(data []byte) (interface{}, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var out interface{}
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

func extractValueByPath(data interface{}, path string) (interface{}, bool) {
	if path == "" {
		return data, true
	}
	dotIdx := strings.Index(path, ".")
	var key, rest string
	if dotIdx < 0 {
		key = path
	} else {
		key = path[:dotIdx]
		rest = path[dotIdx+1:]
	}
	switch v := data.(type) {
	case map[string]interface{}:
		val, ok := v[key]
		if !ok {
			return nil, false
		}
		if rest == "" {
			return val, true
		}
		return extractValueByPath(val, rest)
	case []interface{}:
		idx, err := strconv.Atoi(key)
		if err != nil || idx < 0 || idx >= len(v) {
			return nil, false
		}
		if rest == "" {
			return v[idx], true
		}
		return extractValueByPath(v[idx], rest)
	default:
		return nil, false
	}
}
