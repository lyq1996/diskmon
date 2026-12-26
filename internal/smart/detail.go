package smart

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/lyq1996/diskmon/internal/config"
)

const (
	DetailKindKVGrid      = "kv_grid"
	DetailKindMetricsGrid = "metrics_grid"
	DetailKindTable       = "table"

	DetailToneGood    = "good"
	DetailToneWarn    = "warn"
	DetailToneDanger  = "danger"
	DetailToneInfo    = "info"
	DetailToneUnknown = "unknown"

	nvmeDataUnitBytes = 512000.0
)

type DetailView struct {
	HeroCards    []DetailHeroCard `json:"hero_cards"`
	Sections     []DetailSection  `json:"sections"`
	ConsumedKeys []string         `json:"consumed_keys"`
}

type DetailHeroCard struct {
	Label     string `json:"label"`
	Value     string `json:"value"`
	Sub       string `json:"sub,omitempty"`
	Badge     string `json:"badge,omitempty"`
	BadgeTone string `json:"badge_tone,omitempty"`
	Tone      string `json:"tone"`
	TrendPath string `json:"trend_path,omitempty"`
}

type DetailSection struct {
	ID           string           `json:"id"`
	Title        string           `json:"title"`
	Kind         string           `json:"kind"`
	Badge        string           `json:"badge,omitempty"`
	BadgeTone    string           `json:"badge_tone,omitempty"`
	AnomalyCount int              `json:"anomaly_count,omitempty"`
	Items        []DetailField    `json:"items,omitempty"`
	Columns      []DetailColumn   `json:"columns,omitempty"`
	Rows         []DetailTableRow `json:"rows,omitempty"`
}

type DetailField struct {
	Label     string `json:"label"`
	Value     string `json:"value"`
	Sub       string `json:"sub,omitempty"`
	Mono      bool   `json:"mono,omitempty"`
	Tone      string `json:"tone,omitempty"`
	TrendPath string `json:"trend_path,omitempty"`
}

type DetailColumn struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Mono  bool   `json:"mono,omitempty"`
	Num   bool   `json:"num,omitempty"`
}

type DetailCell struct {
	Text      string `json:"text"`
	Strong    bool   `json:"strong,omitempty"`
	Pill      bool   `json:"pill,omitempty"`
	Tone      string `json:"tone,omitempty"`
	TrendPath string `json:"trend_path,omitempty"`
}

type DetailTableRow struct {
	Cells   []DetailCell `json:"cells"`
	Tone    string       `json:"tone,omitempty"`
	Anomaly bool         `json:"anomaly,omitempty"`
}

type DetailBuildContext struct {
	Data     map[string]interface{}
	Summary  Summary
	Alerts   config.AlertConfig
	consumed map[string]struct{}
}

func (c *DetailBuildContext) Consume(keys ...string) {
	for _, k := range keys {
		if _, exists := c.Data[k]; exists {
			c.consumed[k] = struct{}{}
		}
	}
}

type DetailSectionProvider interface {
	BuildHeroCard(ctx *DetailBuildContext) *DetailHeroCard
	BuildSection(ctx *DetailBuildContext) *DetailSection
}

var (
	detailProvidersMu    sync.RWMutex
	extraDetailProviders []DetailSectionProvider
)

func RegisterDetailProvider(p DetailSectionProvider) {
	if p == nil {
		return
	}
	detailProvidersMu.Lock()
	extraDetailProviders = append(extraDetailProviders, p)
	detailProvidersMu.Unlock()
}

func DefaultDetailProviders() []DetailSectionProvider {
	base := []DetailSectionProvider{
		deviceIdentityProvider{},
		ataAttributesProvider{},
		nvmeHealthProvider{},
		scsiDefectsProvider{},
		scsiErrorLogProvider{},
		selfTestLogProvider{},
	}
	detailProvidersMu.RLock()
	if len(extraDetailProviders) > 0 {
		base = append(base, extraDetailProviders...)
	}
	detailProvidersMu.RUnlock()
	return base
}

func BuildDetailView(rawJSON []byte, alerts config.AlertConfig) (DetailView, error) {
	return BuildDetailViewWithProviders(rawJSON, alerts, DefaultDetailProviders())
}

func BuildDetailViewWithProviders(rawJSON []byte, alerts config.AlertConfig, providers []DetailSectionProvider) (DetailView, error) {
	data, err := decodeSmartMap(rawJSON)
	if err != nil {
		return DetailView{}, err
	}
	normAlerts := config.NormalizeAlertConfig(alerts)
	ctx := &DetailBuildContext{
		Data:     data,
		Summary:  parseSummaryFromMap(data),
		Alerts:   normAlerts,
		consumed: make(map[string]struct{}),
	}
	ctx.Consume("json_format_version", "smartctl")

	view := DetailView{
		HeroCards: buildBaseHeroCards(ctx),
		Sections:  make([]DetailSection, 0, len(providers)),
	}

	for _, provider := range providers {
		if provider == nil {
			continue
		}
		if card := provider.BuildHeroCard(ctx); card != nil {
			view.HeroCards = append(view.HeroCards, *card)
		}
		if sec := provider.BuildSection(ctx); sec != nil {
			view.Sections = append(view.Sections, *sec)
		}
	}

	view.ConsumedKeys = make([]string, 0, len(ctx.consumed))
	for k := range ctx.consumed {
		view.ConsumedKeys = append(view.ConsumedKeys, k)
	}
	sort.Strings(view.ConsumedKeys)
	return view, nil
}

func buildBaseHeroCards(ctx *DetailBuildContext) []DetailHeroCard {
	cards := make([]DetailHeroCard, 0, 5)
	ctx.Consume("smart_status", "smart_support")

	healthTone := DetailToneInfo
	badgeTone := DetailToneUnknown
	badgeText := StatusUnknown
	if ctx.Summary.Passed != nil {
		if *ctx.Summary.Passed {
			healthTone = DetailToneGood
			badgeTone = DetailToneGood
			badgeText = StatusPassed
		} else {
			healthTone = DetailToneDanger
			badgeTone = DetailToneDanger
			badgeText = StatusFailed
		}
	}
	protoSub := ctx.Summary.Protocol
	if protoSub == "" {
		protoSub = "—"
	}
	if rpm, ok := ToFloat64(ctx.Data["rotation_rate"]); ok && rpm > 0 {
		protoSub += fmt.Sprintf(" · %.0f RPM", rpm)
	}
	cards = append(cards, DetailHeroCard{
		Label:     "SMART Health",
		Badge:     badgeText,
		BadgeTone: badgeTone,
		Tone:      healthTone,
		Sub:       protoSub,
	})

	if tempC, tempPath, ok := extractTemperatureWithPath(ctx.Data); ok {
		ctx.Consume("temperature", "scsi_temperature")
		warnC, critC := EffectiveTempThresholds(ctx.Summary.Protocol, ctx.Alerts)
		level := ClassifyTempLevel(tempC, ctx.Summary.Protocol, ctx.Alerts)
		tone := DetailToneGood
		sub := fmt.Sprintf("Normal (< %d°C)", warnC)
		switch level {
		case TempLevelHot:
			tone = DetailToneDanger
			sub = fmt.Sprintf("Critical (>= %d°C)", critC)
		case TempLevelWarm:
			tone = DetailToneWarn
			sub = fmt.Sprintf("Elevated (>= %d°C)", warnC)
		}
		cards = append(cards, DetailHeroCard{
			Label:     "Temperature",
			Value:     fmt.Sprintf("%.0f°C", math.Round(tempC)),
			Sub:       sub,
			Tone:      tone,
			TrendPath: tempPath,
		})
	}

	if poh, pohPath, ok := extractPowerOnHoursWithPath(ctx.Data); ok {
		ctx.Consume("power_on_time")
		sub := "Cumulative uptime"
		if cycles, ok := extractPowerCycles(ctx.Data); ok {
			sub = fmt.Sprintf("%s power cycles", formatInt64(cycles))
		}
		cards = append(cards, DetailHeroCard{
			Label:     "Power-On Time",
			Value:     FormatPowerOnHours(poh),
			Sub:       sub,
			Tone:      DetailToneInfo,
			TrendPath: pohPath,
		})
	}

	if ctx.Summary.CapacityBytes > 0 {
		ctx.Consume("user_capacity", "nvme_total_capacity")
		cards = append(cards, DetailHeroCard{
			Label: "Capacity",
			Value: ctx.Summary.Capacity,
			Sub:   fmt.Sprintf("%s bytes", formatInt64(ctx.Summary.CapacityBytes)),
			Tone:  DetailToneInfo,
		})
	}

	return cards
}

func extractPowerCycles(data map[string]interface{}) (int64, bool) {
	if v, ok := ToFloat64(data["power_cycle_count"]); ok {
		return int64(v), true
	}
	if nvmeLog, ok := mapField(data, "nvme_smart_health_information_log"); ok {
		if v, ok := ToFloat64(nvmeLog["power_cycles"]); ok {
			return int64(v), true
		}
	}
	return 0, false
}

type deviceIdentityProvider struct{}

func (deviceIdentityProvider) BuildHeroCard(_ *DetailBuildContext) *DetailHeroCard {
	return nil
}

func (deviceIdentityProvider) BuildSection(ctx *DetailBuildContext) *DetailSection {
	items := make([]DetailField, 0, 10)
	add := func(label, val string, mono bool) {
		val = strings.TrimSpace(val)
		if val == "" {
			return
		}
		items = append(items, DetailField{
			Label: label,
			Value: val,
			Mono:  mono,
		})
	}

	model := firstNonEmptyString(
		stringField(ctx.Data, "model_name"),
		stringField(ctx.Data, "scsi_model_name"),
		strings.TrimSpace(strings.Join([]string{
			stringField(ctx.Data, "scsi_vendor"),
			stringField(ctx.Data, "scsi_product"),
		}, " ")),
	)
	if model != "" {
		ctx.Consume("model_name", "scsi_model_name", "scsi_vendor", "scsi_product")
		add("Model", model, false)
	}
	if fam := stringField(ctx.Data, "model_family"); fam != "" {
		ctx.Consume("model_family")
		add("Model Family", fam, false)
	}
	if sn := stringField(ctx.Data, "serial_number"); sn != "" {
		ctx.Consume("serial_number")
		add("Serial Number", sn, true)
	}
	if fw := firstNonEmptyString(stringField(ctx.Data, "firmware_version"), stringField(ctx.Data, "scsi_revision")); fw != "" {
		ctx.Consume("firmware_version", "scsi_revision")
		add("Firmware", fw, true)
	}
	if dev, ok := mapField(ctx.Data, "device"); ok {
		ctx.Consume("device")
		parts := make([]string, 0, 2)
		if name := stringField(dev, "name"); name != "" {
			parts = append(parts, name)
		}
		if typ := stringField(dev, "type"); typ != "" {
			parts = append(parts, fmt.Sprintf("(-d %s)", typ))
		}
		add("Device Node", strings.Join(parts, " "), true)
	}
	if tp, ok := mapField(ctx.Data, "scsi_transport_protocol"); ok {
		if name := stringField(tp, "name"); name != "" {
			ctx.Consume("scsi_transport_protocol")
			add("Transport", name, false)
		}
	}
	var sectorParts []string
	if lb, ok := ToFloat64(ctx.Data["logical_block_size"]); ok && lb > 0 {
		ctx.Consume("logical_block_size")
		sectorParts = append(sectorParts, fmt.Sprintf("%.0fB logical", lb))
	}
	if pb, ok := ToFloat64(ctx.Data["physical_block_size"]); ok && pb > 0 {
		ctx.Consume("physical_block_size")
		sectorParts = append(sectorParts, fmt.Sprintf("%.0fB physical", pb))
	}
	if len(sectorParts) > 0 {
		add("Sector Size", strings.Join(sectorParts, " / "), true)
	}
	if ff, ok := mapField(ctx.Data, "form_factor"); ok {
		if name := stringField(ff, "name"); name != "" {
			ctx.Consume("form_factor")
			add("Form Factor", name, false)
		}
	}
	if rpm, ok := ToFloat64(ctx.Data["rotation_rate"]); ok {
		ctx.Consume("rotation_rate")
		if rpm == 0 {
			add("Media Type", "Solid State Device", false)
		} else {
			add("Media Type", fmt.Sprintf("%.0f RPM", rpm), false)
		}
	}
	if cycles, ok := ToFloat64(ctx.Data["power_cycle_count"]); ok {
		ctx.Consume("power_cycle_count")
		add("Power Cycles", formatInt64(int64(cycles)), true)
	}

	if len(items) == 0 {
		return nil
	}
	return &DetailSection{
		ID:    "device_identity",
		Title: "Device Information",
		Kind:  DetailKindKVGrid,
		Items: items,
	}
}

type ataAttributesProvider struct{}

func (ataAttributesProvider) BuildHeroCard(ctx *DetailBuildContext) *DetailHeroCard {
	ata, ok := mapField(ctx.Data, "ata_smart_attributes")
	if !ok {
		return nil
	}
	table, ok := ata["table"].([]interface{})
	if !ok || len(table) == 0 {
		return nil
	}
	var badTotal int64
	var critFlagged int
	failingCount := 0
	for _, rawItem := range table {
		row, ok := rawItem.(map[string]interface{})
		if !ok {
			continue
		}
		if strings.TrimSpace(stringField(row, "when_failed")) != "" {
			failingCount++
		}
		id, ok := ToInt64(row["id"])
		if !ok {
			continue
		}
		intID := int(id)
		if IsCriticalATAAttribute(intID) {
			if rawObj, ok := mapField(row, "raw"); ok {
				if val, ok := ToInt64(rawObj["value"]); ok && val > 0 {
					critFlagged++
					if intID == 5 || intID == 197 || intID == 198 {
						badTotal += val
					}
				}
			}
		}
	}
	tone := DetailToneGood
	val := "Clean"
	sub := "Reallocated / Pending / Uncorrectable"
	if failingCount > 0 {
		tone = DetailToneDanger
		sub = fmt.Sprintf("%d failing attributes", failingCount)
		if badTotal > 0 {
			val = fmt.Sprintf("%s bad", formatInt64(badTotal))
		} else {
			val = "Failing"
		}
	} else if badTotal > 0 {
		tone = DetailToneWarn
		val = fmt.Sprintf("%s bad", formatInt64(badTotal))
	} else if critFlagged > 0 {
		tone = DetailToneWarn
		val = fmt.Sprintf("%d flagged", critFlagged)
		sub = "Critical SMART attributes non-zero"
	}
	return &DetailHeroCard{
		Label: "Sector Health",
		Value: val,
		Sub:   sub,
		Tone:  tone,
	}
}

func (ataAttributesProvider) BuildSection(ctx *DetailBuildContext) *DetailSection {
	ata, ok := mapField(ctx.Data, "ata_smart_attributes")
	if !ok {
		return nil
	}
	table, ok := ata["table"].([]interface{})
	if !ok || len(table) == 0 {
		return nil
	}
	ctx.Consume("ata_smart_attributes")

	rows := make([]DetailTableRow, 0, len(table))
	anomalyCount := 0
	for idx, rawItem := range table {
		row, ok := rawItem.(map[string]interface{})
		if !ok {
			continue
		}
		idNum, hasID := ToFloat64(row["id"])
		idStr := "—"
		if hasID {
			idStr = strconv.Itoa(int(idNum))
		}
		name := stringField(row, "name")
		if name == "" {
			name = "Attribute " + idStr
		}
		curStr := formatOptionalNum(row["value"])
		worstStr := formatOptionalNum(row["worst"])
		threshStr := formatOptionalNum(row["thresh"])

		var rawVal float64
		hasRawVal := false
		rawStr := "—"
		if rawObj, ok := mapField(row, "raw"); ok {
			if v, ok := ToFloat64(rawObj["value"]); ok {
				rawVal = v
				hasRawVal = true
			}
			if s := stringField(rawObj, "string"); s != "" {
				rawStr = s
			} else if hasRawVal {
				rawStr = formatNumber(rawVal)
			}
		}

		whenFailed := stringField(row, "when_failed")
		statusText := "OK"
		statusTone := DetailToneGood
		rowTone := ""
		anomaly := false
		if whenFailed != "" {
			statusText = whenFailed
			statusTone = DetailToneDanger
			rowTone = DetailToneDanger
			anomaly = true
		} else if hasID && IsCriticalATAAttribute(int(idNum)) && hasRawVal && rawVal > 0 {
			statusText = "Check"
			statusTone = DetailToneWarn
			rowTone = DetailToneWarn
			anomaly = true
		}
		if anomaly {
			anomalyCount++
		}

		trendPath := ""
		if hasRawVal {
			if hasID {
				trendPath = fmt.Sprintf("ata_smart_attributes.id=%d.raw.value", int(idNum))
			} else {
				trendPath = fmt.Sprintf("ata_smart_attributes.table.%d.raw.value", idx)
			}
		}

		rows = append(rows, DetailTableRow{
			Tone:    rowTone,
			Anomaly: anomaly,
			Cells: []DetailCell{
				{Text: idStr},
				{Text: name, Strong: true},
				{Text: curStr},
				{Text: worstStr},
				{Text: threshStr},
				{Text: rawStr},
				{Text: statusText, Pill: true, Tone: statusTone},
				{TrendPath: trendPath},
			},
		})
	}

	badge := fmt.Sprintf("%d attrs", len(rows))
	badgeTone := ""
	if anomalyCount > 0 {
		badge = fmt.Sprintf("%d attrs · %d flagged", len(rows), anomalyCount)
		badgeTone = DetailToneWarn
	}

	return &DetailSection{
		ID:           "ata_attributes",
		Title:        "SMART Attributes",
		Kind:         DetailKindTable,
		Badge:        badge,
		BadgeTone:    badgeTone,
		AnomalyCount: anomalyCount,
		Columns: []DetailColumn{
			{Key: "id", Label: "ID", Mono: true, Num: true},
			{Key: "name", Label: "Attribute"},
			{Key: "value", Label: "Current", Num: true},
			{Key: "worst", Label: "Worst", Num: true},
			{Key: "thresh", Label: "Thresh", Num: true},
			{Key: "raw", Label: "Raw Value", Mono: true, Num: true},
			{Key: "status", Label: "Status"},
			{Key: "trend", Label: "Trend"},
		},
		Rows: rows,
	}
}

type nvmeMetricDescriptor struct {
	key       string
	label     string
	suffix    string
	dataUnits bool
	hours     bool
	evaluate  func(val float64, log map[string]interface{}, alerts config.AlertConfig) string
}

var nvmeMetricDescriptors = []nvmeMetricDescriptor{
	{
		key:   "critical_warning",
		label: "Critical Warning",
		evaluate: func(val float64, _ map[string]interface{}, _ config.AlertConfig) string {
			if val > 0 {
				return DetailToneDanger
			}
			return ""
		},
	},
	{
		key:    "temperature",
		label:  "Temperature",
		suffix: "°C",
		evaluate: func(val float64, _ map[string]interface{}, alerts config.AlertConfig) string {
			switch ClassifyTempLevel(val, "NVMe", alerts) {
			case TempLevelHot:
				return DetailToneDanger
			case TempLevelWarm:
				return DetailToneWarn
			default:
				return ""
			}
		},
	},
	{
		key:    "available_spare",
		label:  "Available Spare",
		suffix: "%",
		evaluate: func(val float64, log map[string]interface{}, _ config.AlertConfig) string {
			if thresh, ok := ToFloat64(log["available_spare_threshold"]); ok {
				if val <= thresh {
					return DetailToneDanger
				}
				if val <= thresh+10 {
					return DetailToneWarn
				}
			}
			return ""
		},
	},
	{
		key:    "available_spare_threshold",
		label:  "Spare Threshold",
		suffix: "%",
	},
	{
		key:    "percentage_used",
		label:  "Percentage Used",
		suffix: "%",
		evaluate: func(val float64, _ map[string]interface{}, alerts config.AlertConfig) string {
			return classifyNVMeWearTone(val, alerts)
		},
	},
	{
		key:       "data_units_read",
		label:     "Data Read",
		dataUnits: true,
	},
	{
		key:       "data_units_written",
		label:     "Data Written",
		dataUnits: true,
	},
	{
		key:   "power_on_hours",
		label: "Power-On Hours",
		hours: true,
	},
	{
		key:   "power_cycles",
		label: "Power Cycles",
	},
	{
		key:   "unsafe_shutdowns",
		label: "Unsafe Shutdowns",
	},
	{
		key:   "media_errors",
		label: "Media Errors",
		evaluate: func(val float64, _ map[string]interface{}, _ config.AlertConfig) string {
			if val > 0 {
				return DetailToneDanger
			}
			return ""
		},
	},
	{
		key:   "num_err_log_entries",
		label: "Error Log Entries",
	},
}

func classifyNVMeWearTone(wearPct float64, alerts config.AlertConfig) string {
	norm := config.NormalizeAlertConfig(alerts)
	warnPct := float64(norm.NVMeWearWarnPct)
	if wearPct >= 100 {
		return DetailToneDanger
	}
	if wearPct >= warnPct {
		return DetailToneWarn
	}
	return ""
}

type nvmeHealthProvider struct{}

func (nvmeHealthProvider) BuildHeroCard(ctx *DetailBuildContext) *DetailHeroCard {
	logMap, ok := mapField(ctx.Data, "nvme_smart_health_information_log")
	if !ok {
		return nil
	}
	wear, ok := ToFloat64(logMap["percentage_used"])
	if !ok {
		return nil
	}
	tone := classifyNVMeWearTone(wear, ctx.Alerts)
	if tone == "" {
		tone = DetailToneGood
	}
	if cw, ok := ToFloat64(logMap["critical_warning"]); ok && cw > 0 {
		tone = DetailToneDanger
	}
	sub := fmt.Sprintf("Alert threshold: %d%%", ctx.Alerts.NVMeWearWarnPct)
	if spare, ok := ToFloat64(logMap["available_spare"]); ok {
		sub = fmt.Sprintf("Available spare: %.0f%% · Alert >= %d%%", spare, ctx.Alerts.NVMeWearWarnPct)
		if thresh, ok := ToFloat64(logMap["available_spare_threshold"]); ok {
			if spare <= thresh {
				tone = DetailToneDanger
			} else if spare <= thresh+10 && tone == DetailToneGood {
				tone = DetailToneWarn
			}
		}
	}
	return &DetailHeroCard{
		Label:     "NVMe Wear",
		Value:     fmt.Sprintf("%.0f%% used", wear),
		Sub:       sub,
		Tone:      tone,
		TrendPath: "nvme_smart_health_information_log.percentage_used",
	}
}

func (nvmeHealthProvider) BuildSection(ctx *DetailBuildContext) *DetailSection {
	logMap, ok := mapField(ctx.Data, "nvme_smart_health_information_log")
	if !ok || len(logMap) == 0 {
		return nil
	}
	ctx.Consume("nvme_smart_health_information_log")

	rendered := make(map[string]struct{}, len(logMap))
	items := make([]DetailField, 0, len(logMap))
	anomalyCount := 0

	appendMetric := func(key string, desc *nvmeMetricDescriptor) {
		raw, exists := logMap[key]
		if !exists || raw == nil {
			return
		}
		rendered[key] = struct{}{}
		label := formatKeyTitle(key)
		if desc != nil && desc.label != "" {
			label = desc.label
		}
		path := "nvme_smart_health_information_log." + key
		field := DetailField{Label: label}

		if num, ok := ToFloat64(raw); ok {
			field.TrendPath = path
			switch {
			case desc != nil && desc.dataUnits:
				capStr := FormatCapacity(num * nvmeDataUnitBytes)
				if capStr == "" {
					capStr = formatNumber(num)
				}
				field.Value = capStr
				field.Sub = fmt.Sprintf("%s units", formatNumber(num))
			case desc != nil && desc.hours:
				field.Value = FormatPowerOnHours(int64(math.Round(num)))
			default:
				suffix := ""
				if desc != nil {
					suffix = desc.suffix
				}
				field.Value = formatNumber(num) + suffix
			}
			if desc != nil && desc.evaluate != nil {
				field.Tone = desc.evaluate(num, logMap, ctx.Alerts)
			}
		} else if list, ok := raw.([]interface{}); ok {
			parts := make([]string, 0, len(list))
			for _, item := range list {
				parts = append(parts, fmt.Sprintf("%v", item))
			}
			field.Value = strings.Join(parts, ", ")
		} else {
			field.Value = fmt.Sprintf("%v", raw)
		}

		if field.Tone == DetailToneWarn || field.Tone == DetailToneDanger {
			anomalyCount++
		}
		items = append(items, field)
	}

	for i := range nvmeMetricDescriptors {
		d := nvmeMetricDescriptors[i]
		appendMetric(d.key, &d)
	}

	extraKeys := make([]string, 0)
	for k := range logMap {
		if _, done := rendered[k]; !done {
			extraKeys = append(extraKeys, k)
		}
	}
	sort.Strings(extraKeys)
	for _, k := range extraKeys {
		appendMetric(k, nil)
	}

	if len(items) == 0 {
		return nil
	}
	badge := ""
	badgeTone := ""
	if anomalyCount > 0 {
		badge = fmt.Sprintf("%d flagged", anomalyCount)
		badgeTone = DetailToneWarn
	}
	return &DetailSection{
		ID:           "nvme_health",
		Title:        "NVMe Health & Endurance",
		Kind:         DetailKindMetricsGrid,
		Badge:        badge,
		BadgeTone:    badgeTone,
		AnomalyCount: anomalyCount,
		Items:        items,
	}
}

type scsiDefectsProvider struct{}

func (scsiDefectsProvider) BuildHeroCard(ctx *DetailBuildContext) *DetailHeroCard {
	defects, ok := ToFloat64(ctx.Data["scsi_grown_defect_list"])
	if !ok {
		return nil
	}
	tone := DetailToneGood
	if defects > 0 {
		tone = DetailToneWarn
	}
	return &DetailHeroCard{
		Label:     "Grown Defects",
		Value:     formatNumber(defects),
		Sub:       "SCSI defect list",
		Tone:      tone,
		TrendPath: "scsi_grown_defect_list",
	}
}

func (scsiDefectsProvider) BuildSection(ctx *DetailBuildContext) *DetailSection {
	defects, ok := ToFloat64(ctx.Data["scsi_grown_defect_list"])
	if !ok {
		return nil
	}
	ctx.Consume("scsi_grown_defect_list")
	tone := ""
	anomalies := 0
	if defects > 0 {
		tone = DetailToneWarn
		anomalies = 1
	}
	return &DetailSection{
		ID:           "scsi_diagnostics",
		Title:        "SCSI / SAS Diagnostics",
		Kind:         DetailKindMetricsGrid,
		AnomalyCount: anomalies,
		Items: []DetailField{
			{
				Label:     "Grown Defect List",
				Value:     formatNumber(defects),
				Tone:      tone,
				TrendPath: "scsi_grown_defect_list",
			},
		},
	}
}

type scsiErrorLogProvider struct{}

func (scsiErrorLogProvider) BuildHeroCard(_ *DetailBuildContext) *DetailHeroCard {
	return nil
}

func (scsiErrorLogProvider) BuildSection(ctx *DetailBuildContext) *DetailSection {
	errLog, ok := mapField(ctx.Data, "scsi_error_counter_log")
	if !ok || len(errLog) == 0 {
		return nil
	}
	ops := make([]string, 0, len(errLog))
	for k, v := range errLog {
		if _, isMap := v.(map[string]interface{}); isMap {
			ops = append(ops, k)
		}
	}
	if len(ops) == 0 {
		return nil
	}
	ctx.Consume("scsi_error_counter_log")
	sort.Strings(ops)

	rows := make([]DetailTableRow, 0, len(ops))
	anomalyCount := 0
	for _, op := range ops {
		entry := errLog[op].(map[string]interface{})
		corrStr := formatOptionalNum(entry["total_errors_corrected"])
		uncorr, hasUncorr := ToFloat64(entry["total_uncorrected_errors"])
		uncorrStr := "—"
		uncorrPath := ""
		rowTone := ""
		anomaly := false
		if hasUncorr {
			uncorrStr = formatNumber(uncorr)
			uncorrPath = "scsi_error_counter_log." + op + ".total_uncorrected_errors"
			if uncorr > 0 {
				rowTone = DetailToneDanger
				anomaly = true
				anomalyCount++
			}
		}
		gbStr := "—"
		if gbRaw, exists := entry["gigabytes_processed"]; exists && gbRaw != nil {
			gbStr = strings.TrimSpace(fmt.Sprintf("%v", gbRaw))
			if gbStr == "" {
				gbStr = "—"
			}
		}
		eccFastStr := formatOptionalNum(entry["errors_corrected_by_eccfast"])
		eccDelayStr := formatOptionalNum(entry["errors_corrected_by_eccdelayed"])

		rows = append(rows, DetailTableRow{
			Tone:    rowTone,
			Anomaly: anomaly,
			Cells: []DetailCell{
				{Text: formatKeyTitle(op), Strong: true},
				{Text: corrStr},
				{Text: uncorrStr, TrendPath: uncorrPath},
				{Text: gbStr},
				{Text: eccFastStr},
				{Text: eccDelayStr},
			},
		})
	}

	badge := fmt.Sprintf("%d ops", len(rows))
	badgeTone := ""
	if anomalyCount > 0 {
		badge = fmt.Sprintf("%d ops · %d uncorrected", len(rows), anomalyCount)
		badgeTone = DetailToneDanger
	}
	return &DetailSection{
		ID:           "scsi_error_log",
		Title:        "SCSI / SAS Error Counters",
		Kind:         DetailKindTable,
		Badge:        badge,
		BadgeTone:    badgeTone,
		AnomalyCount: anomalyCount,
		Columns: []DetailColumn{
			{Key: "op", Label: "Operation"},
			{Key: "corrected", Label: "Corrected", Num: true},
			{Key: "uncorrected", Label: "Uncorrected", Num: true},
			{Key: "gb", Label: "GB Processed", Num: true},
			{Key: "ecc_fast", Label: "ECC Fast", Num: true},
			{Key: "ecc_delayed", Label: "ECC Delayed", Num: true},
		},
		Rows: rows,
	}
}

type selfTestLogProvider struct{}

func (selfTestLogProvider) BuildHeroCard(_ *DetailBuildContext) *DetailHeroCard {
	return nil
}

func (selfTestLogProvider) BuildSection(ctx *DetailBuildContext) *DetailSection {
	if len(ctx.Summary.SelfTests) == 0 {
		return nil
	}
	ctx.Consume("ata_smart_self_test_log", "nvme_self_test_log", "scsi_self_test_log")

	rows := make([]DetailTableRow, 0, len(ctx.Summary.SelfTests))
	anomalyCount := 0
	for _, entry := range ctx.Summary.SelfTests {
		testType := entry.Type
		if testType == "" {
			testType = "Self-test"
		}
		statusText := entry.Status
		if statusText == "" {
			statusText = "—"
		}
		statusCell := DetailCell{Text: statusText}
		rowTone := ""
		anomaly := false
		if entry.Passed != nil {
			statusCell.Pill = true
			if *entry.Passed {
				statusCell.Tone = DetailToneGood
			} else {
				statusCell.Tone = DetailToneDanger
				rowTone = DetailToneDanger
				anomaly = true
				anomalyCount++
			}
		}
		hoursStr := "—"
		if entry.LifetimeHours != nil {
			hoursStr = fmt.Sprintf("%sh", formatInt64(*entry.LifetimeHours))
		}
		lbaStr := entry.LBA
		if lbaStr == "" {
			lbaStr = "—"
		}
		rows = append(rows, DetailTableRow{
			Tone:    rowTone,
			Anomaly: anomaly,
			Cells: []DetailCell{
				{Text: testType, Strong: true},
				statusCell,
				{Text: hoursStr},
				{Text: lbaStr},
			},
		})
	}

	badge := strconv.Itoa(len(rows))
	badgeTone := ""
	if anomalyCount > 0 {
		badge = fmt.Sprintf("%d · %d failed", len(rows), anomalyCount)
		badgeTone = DetailToneDanger
	}
	return &DetailSection{
		ID:           "self_test_log",
		Title:        "Self-Test History",
		Kind:         DetailKindTable,
		Badge:        badge,
		BadgeTone:    badgeTone,
		AnomalyCount: anomalyCount,
		Columns: []DetailColumn{
			{Key: "type", Label: "Test Type"},
			{Key: "result", Label: "Result"},
			{Key: "hours", Label: "Lifetime Hours", Num: true},
			{Key: "lba", Label: "First Error LBA", Mono: true, Num: true},
		},
		Rows: rows,
	}
}

func formatKeyTitle(k string) string {
	parts := strings.Split(k, "_")
	for i, p := range parts {
		if len(p) > 0 {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return strings.Join(parts, " ")
}

func formatOptionalNum(raw interface{}) string {
	v, ok := ToFloat64(raw)
	if !ok {
		return "—"
	}
	return formatNumber(v)
}

func formatNumber(v float64) string {
	if math.Trunc(v) == v && math.Abs(v) < 1e15 {
		return formatInt64(int64(v))
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func formatInt64(n int64) string {
	neg := n < 0
	s := strconv.FormatInt(n, 10)
	if neg {
		s = s[1:]
	}
	if len(s) <= 3 {
		if neg {
			return "-" + s
		}
		return s
	}
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	rem := len(s) % 3
	if rem > 0 {
		b.WriteString(s[:rem])
		if len(s) > rem {
			b.WriteByte(',')
		}
	}
	for i := rem; i < len(s); i += 3 {
		if i > rem {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}
