package smart

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/lyq1996/diskmon/internal/config"
)

const (
	StatusPassed  = "PASSED"
	StatusFailed  = "FAILED"
	StatusUnknown = "UNKNOWN"

	HealthGood    = "Good"
	HealthWarning = "Warning"
	HealthUnknown = "Unknown"

	TempLevelCool = "cool"
	TempLevelWarm = "warm"
	TempLevelHot  = "hot"
)

var criticalATAAttributeIDs = map[int]struct{}{
	5:   {},
	187: {},
	188: {},
	196: {},
	197: {},
	198: {},
}

func IsCriticalATAAttribute(id int) bool {
	_, ok := criticalATAAttributeIDs[id]
	return ok
}

func EffectiveTempThresholds(protocol string, alerts config.AlertConfig) (int, int) {
	norm := config.NormalizeAlertConfig(alerts)
	if strings.EqualFold(strings.TrimSpace(protocol), "NVMe") {
		return norm.NVMeTempWarnC, norm.NVMeTempCritC
	}
	return norm.TempWarnC, norm.TempCritC
}

func ClassifyTempLevel(tempC float64, protocol string, alerts config.AlertConfig) string {
	warnC, critC := EffectiveTempThresholds(protocol, alerts)
	switch {
	case tempC >= float64(critC):
		return TempLevelHot
	case tempC >= float64(warnC):
		return TempLevelWarm
	default:
		return TempLevelCool
	}
}

func FormatPowerOnHours(hours int64) string {
	if hours < 0 {
		return ""
	}
	if hours >= 24*365 {
		years := float64(hours) / (24 * 365)
		return fmt.Sprintf("%dh (%.1fy)", hours, years)
	}
	if hours >= 24 {
		days := hours / 24
		return fmt.Sprintf("%dh (%dd)", hours, days)
	}
	return fmt.Sprintf("%dh", hours)
}

type SelfTestEntry struct {
	Type          string `json:"type"`
	Status        string `json:"status"`
	Passed        *bool  `json:"passed,omitempty"`
	LifetimeHours *int64 `json:"lifetime_hours,omitempty"`
	LBA           string `json:"lba,omitempty"`
}

type Summary struct {
	Model                       string
	SerialNumber                string
	Protocol                    string
	CapacityBytes               int64
	Capacity                    string
	TemperatureC                *float64
	Temperature                 string
	PowerOnHours                *int64
	Passed                      *bool
	Status                      string
	Health                      string
	ReallocatedSectors          *int64
	PendingSectors              *int64
	UncorrectableSectors        *int64
	NVMeCriticalWarning         *int64
	NVMePercentageUsed          *int64
	NVMeAvailableSpare          *int64
	NVMeAvailableSpareThreshold *int64
	NVMeMediaErrors             *int64
	SCSIGrownDefects            *int64
	ExitStatus                  int
	Standby                     bool
	Messages                    []string
	SelfTests                   []SelfTestEntry
}

func ParseSummary(rawJSON []byte) (Summary, error) {
	data, err := decodeSmartMap(rawJSON)
	if err != nil {
		return Summary{
			Status: StatusUnknown,
			Health: HealthUnknown,
		}, err
	}
	return parseSummaryFromMap(data), nil
}

func decodeSmartMap(rawJSON []byte) (map[string]interface{}, error) {
	dec := json.NewDecoder(bytes.NewReader(rawJSON))
	dec.UseNumber()
	var data map[string]interface{}
	if err := dec.Decode(&data); err != nil {
		return nil, err
	}
	if data == nil {
		data = map[string]interface{}{}
	}
	return data, nil
}

func parseSummaryFromMap(data map[string]interface{}) Summary {
	summary := Summary{
		Status: StatusUnknown,
		Health: HealthUnknown,
	}

	summary.Model = firstNonEmptyString(
		stringField(data, "model_name"),
		stringField(data, "scsi_model_name"),
		stringField(data, "scsi_product"),
		stringField(data, "model_family"),
	)
	summary.SerialNumber = stringField(data, "serial_number")
	summary.Protocol = detectProtocol(data)

	if capBytes, ok := extractCapacityBytes(data); ok && capBytes > 0 {
		summary.CapacityBytes = capBytes
		summary.Capacity = FormatCapacity(float64(capBytes))
	}

	if tempC, ok := extractTemperatureC(data); ok {
		v := tempC
		summary.TemperatureC = &v
		summary.Temperature = fmt.Sprintf("%.0f°C", tempC)
	}

	if poh, ok := extractPowerOnHours(data); ok {
		v := poh
		summary.PowerOnHours = &v
	}

	if statusObj, ok := mapField(data, "smart_status"); ok {
		if passed, ok := statusObj["passed"].(bool); ok {
			p := passed
			summary.Passed = &p
			if passed {
				summary.Status = StatusPassed
				summary.Health = HealthGood
			} else {
				summary.Status = StatusFailed
				summary.Health = HealthWarning
			}
		}
	}

	extractHealthCounters(data, &summary)
	extractSmartctlMeta(data, &summary)
	summary.SelfTests = extractSelfTests(data)

	return summary
}

func ExtractSmartctlExitStatus(rawJSON []byte) (int, bool, bool) {
	data, err := decodeSmartMap(rawJSON)
	if err != nil {
		return 0, false, false
	}
	var s Summary
	hasMeta := extractSmartctlMeta(data, &s)
	return s.ExitStatus, s.Standby, hasMeta
}

func IsStandbyExit(rawJSON []byte, powerMode string, exitCode int) bool {
	pm := strings.ToLower(strings.TrimSpace(powerMode))
	if pm == "" || exitCode != 2 {
		return false
	}
	data, err := decodeSmartMap(rawJSON)
	if err != nil {
		return false
	}
	if mode := strings.ToUpper(stringField(data, "power_mode")); mode == "STANDBY" || mode == "SLEEP" || mode == "IDLE" {
		return true
	}
	meta, ok := mapField(data, "smartctl")
	if !ok {
		return false
	}
	msgs, ok := meta["messages"].([]interface{})
	if !ok {
		return false
	}
	for _, raw := range msgs {
		m, ok := raw.(map[string]interface{})
		if !ok {
			continue
		}
		upper := strings.ToUpper(stringField(m, "string"))
		if strings.Contains(upper, "DEVICE IS IN STANDBY") ||
			strings.Contains(upper, "DEVICE IS IN SLEEP") ||
			strings.Contains(upper, "DEVICE IS IN IDLE") {
			return true
		}
		if pm == "idle" && strings.Contains(upper, "ACTIVE OR IDLE") {
			return true
		}
	}
	return false
}

func FormatCapacity(bytesVal float64) string {
	switch {
	case bytesVal >= 1e12:
		tb := bytesVal / 1e12
		formatted := strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", tb), "0"), ".")
		return formatted + " TB"
	case bytesVal >= 1e9:
		return fmt.Sprintf("%.0f GB", bytesVal/1e9)
	case bytesVal >= 1e6:
		return fmt.Sprintf("%.0f MB", bytesVal/1e6)
	case bytesVal > 0:
		return fmt.Sprintf("%.0f B", bytesVal)
	default:
		return ""
	}
}

func ToFloat64(v interface{}) (float64, bool) {
	var f float64
	switch n := v.(type) {
	case float64:
		f = n
	case float32:
		f = float64(n)
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	case uint64:
		return float64(n), true
	case json.Number:
		parsed, err := n.Float64()
		if err != nil {
			return 0, false
		}
		f = parsed
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		if err != nil {
			return 0, false
		}
		f = parsed
	default:
		return 0, false
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func ToInt64(v interface{}) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case int32:
		return int64(n), true
	case uint64:
		if n <= math.MaxInt64 {
			return int64(n), true
		}
		return 0, false
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return i, true
		}
		if f, err := n.Float64(); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f >= math.MinInt64 && f <= math.MaxInt64 {
			return int64(f), true
		}
		return 0, false
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || n < math.MinInt64 || n > math.MaxInt64 {
			return 0, false
		}
		return int64(n), true
	case string:
		trimmed := strings.TrimSpace(n)
		if i, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
			return i, true
		}
		if f, err := strconv.ParseFloat(trimmed, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) && f >= math.MinInt64 && f <= math.MaxInt64 {
			return int64(f), true
		}
		return 0, false
	default:
		return 0, false
	}
}

func ExtractNumericByPath(data interface{}, path string) (float64, bool) {
	path = strings.TrimSpace(path)
	if path == "" {
		return 0, false
	}
	if strings.HasPrefix(path, "ata_smart_attributes.id=") {
		root, ok := data.(map[string]interface{})
		if !ok {
			return 0, false
		}
		rest := strings.TrimPrefix(path, "ata_smart_attributes.id=")
		parts := strings.SplitN(rest, ".", 2)
		attrID, err := strconv.Atoi(parts[0])
		if err != nil {
			return 0, false
		}
		subPath := ""
		if len(parts) == 2 {
			subPath = parts[1]
		}
		return extractATAAttrNumeric(root, attrID, subPath)
	}
	val, ok := lookupByPath(data, path)
	if !ok {
		return 0, false
	}
	return ToFloat64(val)
}

func extractATAAttrNumeric(data map[string]interface{}, attrID int, subPath string) (float64, bool) {
	ata, ok := mapField(data, "ata_smart_attributes")
	if !ok {
		return 0, false
	}
	table, ok := ata["table"].([]interface{})
	if !ok {
		return 0, false
	}
	for _, item := range table {
		row, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		id, ok := ToInt64(row["id"])
		if !ok || int(id) != attrID {
			continue
		}
		if subPath == "temp_c" {
			if rawObj, ok := mapField(row, "raw"); ok {
				if rawVal, ok := ToInt64(rawObj["value"]); ok {
					celsius := rawVal & 0xff
					if celsius >= 1 && celsius <= 120 {
						return float64(celsius), true
					}
				}
			}
			return 0, false
		}
		if subPath == "" {
			subPath = "raw.value"
		}
		val, ok := lookupByPath(row, subPath)
		if !ok {
			return 0, false
		}
		return ToFloat64(val)
	}
	return 0, false
}

func lookupByPath(data interface{}, path string) (interface{}, bool) {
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
		return lookupByPath(val, rest)
	case []interface{}:
		idx, err := strconv.Atoi(key)
		if err != nil || idx < 0 || idx >= len(v) {
			return nil, false
		}
		if rest == "" {
			return v[idx], true
		}
		return lookupByPath(v[idx], rest)
	default:
		return nil, false
	}
}

func extractHealthCounters(data map[string]interface{}, summary *Summary) {
	if v, ok := extractATAAttrRaw(data, 5); ok {
		summary.ReallocatedSectors = int64Ptr(v)
	}
	if v, ok := extractATAAttrRaw(data, 197); ok {
		summary.PendingSectors = int64Ptr(v)
	}
	if v, ok := extractATAAttrRaw(data, 198); ok {
		summary.UncorrectableSectors = int64Ptr(v)
	}
	if nvmeLog, ok := mapField(data, "nvme_smart_health_information_log"); ok {
		if v, ok := ToInt64(nvmeLog["critical_warning"]); ok {
			summary.NVMeCriticalWarning = int64Ptr(v)
		}
		if v, ok := ToInt64(nvmeLog["percentage_used"]); ok {
			summary.NVMePercentageUsed = int64Ptr(v)
		}
		if v, ok := ToInt64(nvmeLog["available_spare"]); ok {
			summary.NVMeAvailableSpare = int64Ptr(v)
		}
		if v, ok := ToInt64(nvmeLog["available_spare_threshold"]); ok {
			summary.NVMeAvailableSpareThreshold = int64Ptr(v)
		}
		if v, ok := ToInt64(nvmeLog["media_errors"]); ok {
			summary.NVMeMediaErrors = int64Ptr(v)
		}
	}
	if v, ok := ToInt64(data["scsi_grown_defect_list"]); ok {
		summary.SCSIGrownDefects = int64Ptr(v)
	}
}

func extractSmartctlMeta(data map[string]interface{}, summary *Summary) bool {
	if pm := strings.ToUpper(stringField(data, "power_mode")); pm == "STANDBY" || pm == "SLEEP" || pm == "IDLE" {
		summary.Standby = true
	}
	meta, ok := mapField(data, "smartctl")
	if !ok {
		return false
	}
	if code, ok := ToInt64(meta["exit_status"]); ok {
		summary.ExitStatus = int(code)
	}
	if msgs, ok := meta["messages"].([]interface{}); ok {
		for _, raw := range msgs {
			m, ok := raw.(map[string]interface{})
			if !ok {
				continue
			}
			text := stringField(m, "string")
			if text == "" {
				continue
			}
			summary.Messages = append(summary.Messages, text)
			upper := strings.ToUpper(text)
			if strings.Contains(upper, "DEVICE IS IN STANDBY") ||
				strings.Contains(upper, "DEVICE IS IN SLEEP") ||
				strings.Contains(upper, "DEVICE IS IN IDLE") {
				summary.Standby = true
			}
		}
	}
	return true
}

func extractSelfTests(data map[string]interface{}) []SelfTestEntry {
	var out []SelfTestEntry
	if ataLog, ok := mapField(data, "ata_smart_self_test_log"); ok {
		appendATATable := func(sectionKey string) bool {
			sec, ok := mapField(ataLog, sectionKey)
			if !ok {
				return false
			}
			tbl, ok := sec["table"].([]interface{})
			if !ok || len(tbl) == 0 {
				return false
			}
			for _, raw := range tbl {
				row, ok := raw.(map[string]interface{})
				if !ok {
					continue
				}
				entry := SelfTestEntry{}
				if tObj, ok := mapField(row, "type"); ok {
					entry.Type = stringField(tObj, "string")
				}
				if sObj, ok := mapField(row, "status"); ok {
					entry.Status = stringField(sObj, "string")
					if p, ok := sObj["passed"].(bool); ok {
						pv := p
						entry.Passed = &pv
					}
				}
				if hrs, ok := ToInt64(row["lifetime_hours"]); ok {
					entry.LifetimeHours = int64Ptr(hrs)
				}
				if lba, ok := ToInt64(row["lba_of_first_error"]); ok {
					entry.LBA = strconv.FormatInt(lba, 10)
				}
				if entry.Type != "" || entry.Status != "" {
					out = append(out, entry)
				}
			}
			return true
		}
		if !appendATATable("extended") {
			appendATATable("standard")
		}
	}
	if nvmeLog, ok := mapField(data, "nvme_self_test_log"); ok {
		if tbl, ok := nvmeLog["table"].([]interface{}); ok {
			for _, raw := range tbl {
				row, ok := raw.(map[string]interface{})
				if !ok {
					continue
				}
				entry := SelfTestEntry{}
				if tObj, ok := mapField(row, "self_test_code"); ok {
					entry.Type = stringField(tObj, "string")
				}
				if sObj, ok := mapField(row, "self_test_result"); ok {
					entry.Status = stringField(sObj, "string")
					if v, ok := ToInt64(sObj["value"]); ok {
						if v == 0 {
							passed := true
							entry.Passed = &passed
						} else if v >= 5 {
							passed := false
							entry.Passed = &passed
						}
					}
				}
				if hrs, ok := ToInt64(row["power_on_hours"]); ok {
					entry.LifetimeHours = int64Ptr(hrs)
				}
				if lba, ok := ToInt64(row["failing_lba"]); ok {
					entry.LBA = strconv.FormatInt(lba, 10)
				}
				if entry.Type != "" || entry.Status != "" {
					out = append(out, entry)
				}
			}
		}
	}
	if scsiLog, ok := mapField(data, "scsi_self_test_log"); ok {
		if tbl, ok := scsiLog["table"].([]interface{}); ok {
			for _, raw := range tbl {
				row, ok := raw.(map[string]interface{})
				if !ok {
					continue
				}
				entry := SelfTestEntry{}
				if tObj, ok := mapField(row, "type"); ok {
					entry.Type = stringField(tObj, "string")
				}
				if sObj, ok := mapField(row, "status"); ok {
					entry.Status = stringField(sObj, "string")
					if p, ok := sObj["passed"].(bool); ok {
						pv := p
						entry.Passed = &pv
					}
				}
				if hrs, ok := ToInt64(row["lifetime_hours"]); ok {
					entry.LifetimeHours = int64Ptr(hrs)
				}
				if lba, ok := ToInt64(row["lba_of_first_error"]); ok {
					entry.LBA = strconv.FormatInt(lba, 10)
				}
				if entry.Type != "" || entry.Status != "" {
					out = append(out, entry)
				}
			}
		}
	}
	return out
}

func extractATAAttrRaw(data map[string]interface{}, attrID int) (int64, bool) {
	v, _, ok := extractATAAttrRawWithIndex(data, attrID)
	return v, ok
}

func extractATAAttrRawWithIndex(data map[string]interface{}, attrID int) (int64, int, bool) {
	ata, ok := mapField(data, "ata_smart_attributes")
	if !ok {
		return 0, -1, false
	}
	table, ok := ata["table"].([]interface{})
	if !ok {
		return 0, -1, false
	}
	for idx, item := range table {
		row, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		id, ok := ToInt64(row["id"])
		if !ok || int(id) != attrID {
			continue
		}
		if rawObj, ok := mapField(row, "raw"); ok {
			if val, ok := ToInt64(rawObj["value"]); ok {
				return val, idx, true
			}
		}
	}
	return 0, -1, false
}

func int64Ptr(v int64) *int64 {
	x := v
	return &x
}

func mapField(m map[string]interface{}, key string) (map[string]interface{}, bool) {
	raw, ok := m[key]
	if !ok {
		return nil, false
	}
	sub, ok := raw.(map[string]interface{})
	return sub, ok
}

func stringField(m map[string]interface{}, key string) string {
	raw, ok := m[key]
	if !ok {
		return ""
	}
	s, ok := raw.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

func firstNonEmptyString(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func detectProtocol(data map[string]interface{}) string {
	if dev, ok := mapField(data, "device"); ok {
		if proto := stringField(dev, "protocol"); proto != "" {
			return proto
		}
	}
	if _, ok := data["nvme_smart_health_information_log"]; ok {
		return "NVMe"
	}
	if dev, ok := mapField(data, "device"); ok {
		if typ := strings.ToLower(stringField(dev, "type")); typ != "" {
			if strings.HasPrefix(typ, "nvme") || strings.HasPrefix(typ, "snt") {
				return "NVMe"
			}
			if _, hasATA := data["ata_smart_attributes"]; hasATA {
				return "ATA"
			}
			if _, hasSCSI := data["scsi_grown_defect_list"]; hasSCSI {
				return "SCSI"
			}
			return strings.ToUpper(typ)
		}
	}
	if _, ok := data["ata_smart_attributes"]; ok {
		return "ATA"
	}
	if _, ok := data["scsi_grown_defect_list"]; ok {
		return "SCSI"
	}
	return ""
}

func extractCapacityBytes(data map[string]interface{}) (int64, bool) {
	if userCap, ok := mapField(data, "user_capacity"); ok {
		if b, ok := ToInt64(userCap["bytes"]); ok {
			return b, true
		}
	}
	if b, ok := ToInt64(data["nvme_total_capacity"]); ok {
		return b, true
	}
	return 0, false
}

func extractTemperatureC(data map[string]interface{}) (float64, bool) {
	v, _, ok := extractTemperatureWithPath(data)
	return v, ok
}

func extractTemperatureWithPath(data map[string]interface{}) (float64, string, bool) {
	if tempObj, ok := mapField(data, "temperature"); ok {
		if current, ok := ToFloat64(tempObj["current"]); ok {
			return current, "temperature.current", true
		}
	}
	if nvmeLog, ok := mapField(data, "nvme_smart_health_information_log"); ok {
		if current, ok := ToFloat64(nvmeLog["temperature"]); ok {
			return current, "nvme_smart_health_information_log.temperature", true
		}
		if sensors, ok := nvmeLog["temperature_sensors"].([]interface{}); ok && len(sensors) > 0 {
			if current, ok := ToFloat64(sensors[0]); ok && current > 0 {
				return current, "nvme_smart_health_information_log.temperature_sensors.0", true
			}
		}
	}
	if scsiTemp, ok := mapField(data, "scsi_temperature"); ok {
		if current, ok := ToFloat64(scsiTemp["current"]); ok {
			return current, "scsi_temperature.current", true
		}
	}
	for _, attrID := range []int{194, 190} {
		if raw, _, ok := extractATAAttrRawWithIndex(data, attrID); ok {
			celsius := raw & 0xff
			if celsius >= 1 && celsius <= 120 {
				return float64(celsius), fmt.Sprintf("ata_smart_attributes.id=%d.temp_c", attrID), true
			}
		}
	}
	return 0, "", false
}

func extractPowerOnHours(data map[string]interface{}) (int64, bool) {
	v, _, ok := extractPowerOnHoursWithPath(data)
	return v, ok
}

func extractPowerOnHoursWithPath(data map[string]interface{}) (int64, string, bool) {
	if pot, ok := mapField(data, "power_on_time"); ok {
		if hours, ok := ToInt64(pot["hours"]); ok {
			return hours, "power_on_time.hours", true
		}
	}
	if nvmeLog, ok := mapField(data, "nvme_smart_health_information_log"); ok {
		if hours, ok := ToInt64(nvmeLog["power_on_hours"]); ok {
			return hours, "nvme_smart_health_information_log.power_on_hours", true
		}
	}
	if raw, _, ok := extractATAAttrRawWithIndex(data, 9); ok && raw >= 0 {
		return raw, "ata_smart_attributes.id=9.raw.value", true
	}
	return 0, "", false
}
