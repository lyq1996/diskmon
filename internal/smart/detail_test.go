package smart

import (
	"testing"

	"github.com/lyq1996/diskmon/internal/config"
)

type customTestProvider struct{}

func (customTestProvider) BuildHeroCard(ctx *DetailBuildContext) *DetailHeroCard {
	if _, ok := ctx.Data["custom_vendor_metric"]; !ok {
		return nil
	}
	return &DetailHeroCard{
		Label: "Custom Metric",
		Value: "OK",
		Tone:  DetailToneGood,
	}
}

func (customTestProvider) BuildSection(ctx *DetailBuildContext) *DetailSection {
	val, ok := ToFloat64(ctx.Data["custom_vendor_metric"])
	if !ok {
		return nil
	}
	ctx.Consume("custom_vendor_metric")
	return &DetailSection{
		ID:    "custom_vendor",
		Title: "Vendor Telemetry",
		Kind:  DetailKindMetricsGrid,
		Items: []DetailField{
			{Label: "Vendor Score", Value: formatNumber(val), TrendPath: "custom_vendor_metric"},
		},
	}
}

func TestBuildDetailViewRespectsConfiguredAlertThresholds(t *testing.T) {
	raw := []byte(`{
		"device": {"name": "/dev/nvme0n1", "type": "nvme", "protocol": "NVMe"},
		"model_name": "Test NVMe",
		"smart_status": {"passed": true},
		"temperature": {"current": 62},
		"nvme_smart_health_information_log": {
			"temperature": 62,
			"percentage_used": 60,
			"available_spare": 80,
			"available_spare_threshold": 10,
			"data_units_read": 2000,
			"vendor_extra_counter": 7
		}
	}`)

	defaultView, err := BuildDetailView(raw, config.DefaultAlertConfig())
	if err != nil {
		t.Fatalf("BuildDetailView default failed: %v", err)
	}
	strictAlerts := config.DefaultAlertConfig()
	strictAlerts.NVMeTempWarnC = 60
	strictAlerts.NVMeTempCritC = 70
	strictAlerts.NVMeWearWarnPct = 50
	strictView, err := BuildDetailView(raw, strictAlerts)
	if err != nil {
		t.Fatalf("BuildDetailView strict failed: %v", err)
	}

	findHero := func(v DetailView, label string) *DetailHeroCard {
		for i := range v.HeroCards {
			if v.HeroCards[i].Label == label {
				return &v.HeroCards[i]
			}
		}
		return nil
	}

	if h := findHero(defaultView, "Temperature"); h == nil || h.Tone != DetailToneGood {
		t.Fatalf("expected default NVMe 62C to be good, got %+v", h)
	}
	if h := findHero(strictView, "Temperature"); h == nil || h.Tone != DetailToneWarn {
		t.Fatalf("expected strict NVMe 62C (>=60) to be warn, got %+v", h)
	}
	if h := findHero(defaultView, "NVMe Wear"); h == nil || h.Tone != DetailToneGood {
		t.Fatalf("expected default 60%% wear to be good, got %+v", h)
	}
	if h := findHero(strictView, "NVMe Wear"); h == nil || h.Tone != DetailToneWarn {
		t.Fatalf("expected strict 60%% wear (>=50) to be warn, got %+v", h)
	}

	var foundExtra bool
	for _, sec := range strictView.Sections {
		if sec.ID == "nvme_health" {
			for _, item := range sec.Items {
				if item.Label == "Vendor Extra Counter" && item.Value == "7" && item.TrendPath == "nvme_smart_health_information_log.vendor_extra_counter" {
					foundExtra = true
				}
			}
		}
	}
	if !foundExtra {
		t.Fatalf("expected unknown NVMe field vendor_extra_counter to be rendered dynamically")
	}
}

func TestBuildDetailViewATAAndSCSISections(t *testing.T) {
	ataRaw := []byte(`{
		"device": {"name": "/dev/sda", "protocol": "ATA"},
		"model_name": "ST8000",
		"smart_status": {"passed": false},
		"ata_smart_attributes": {
			"table": [
				{"id": 5, "name": "Reallocated_Sector_Ct", "value": 90, "worst": 90, "thresh": 100, "when_failed": "FAILING_NOW", "raw": {"value": 12, "string": "12"}},
				{"id": 9, "name": "Power_On_Hours", "value": 99, "worst": 99, "thresh": 0, "when_failed": "", "raw": {"value": 1000, "string": "1000"}},
				{"id": 194, "name": "Temperature_Celsius", "value": 60, "worst": 50, "thresh": 0, "when_failed": "", "raw": {"value": 42, "string": "42"}}
			]
		},
		"ata_smart_self_test_log": {
			"standard": {
				"table": [
					{"type": {"string": "Short offline"}, "status": {"string": "Completed: read failure", "passed": false}, "lifetime_hours": 950, "lba_of_first_error": 12345}
				]
			}
		}
	}`)

	ataView, err := BuildDetailView(ataRaw, config.DefaultAlertConfig())
	if err != nil {
		t.Fatalf("BuildDetailView ATA failed: %v", err)
	}
	var hasTempHero, hasATASec, hasSelfTestSec bool
	for _, h := range ataView.HeroCards {
		if h.Label == "Temperature" && h.Value == "42°C" && h.TrendPath == "ata_smart_attributes.id=194.temp_c" {
			hasTempHero = true
		}
	}
	if packedVal, ok := ExtractNumericByPath(map[string]interface{}{
		"ata_smart_attributes": map[string]interface{}{
			"table": []interface{}{
				map[string]interface{}{"id": 194, "raw": map[string]interface{}{"value": int64(0x002800140026)}},
			},
		},
	}, "ata_smart_attributes.id=194.temp_c"); !ok || packedVal != 38 {
		t.Fatalf("expected packed ATA temp 0x002800140026 to decode to 38C, got %v ok=%v", packedVal, ok)
	}
	for _, sec := range ataView.Sections {
		if sec.ID == "ata_attributes" && sec.AnomalyCount == 1 && len(sec.Rows) == 3 {
			hasATASec = true
		}
		if sec.ID == "self_test_log" && sec.AnomalyCount == 1 && len(sec.Rows) == 1 {
			hasSelfTestSec = true
		}
	}
	if !hasTempHero || !hasATASec || !hasSelfTestSec {
		t.Fatalf("unexpected ATA detail view: tempHero=%v ataSec=%v selfTest=%v", hasTempHero, hasATASec, hasSelfTestSec)
	}

	scsiRaw := []byte(`{
		"device": {"name": "/dev/bus/0", "type": "megaraid,1", "protocol": "SCSI"},
		"scsi_model_name": "ST4000NM",
		"scsi_revision": "0003",
		"smart_status": {"passed": true},
		"scsi_grown_defect_list": 2,
		"scsi_error_counter_log": {
			"read": {"total_errors_corrected": 10, "total_uncorrected_errors": 1, "gigabytes_processed": "500.0"},
			"write": {"total_errors_corrected": 0, "total_uncorrected_errors": 0, "gigabytes_processed": "200.0"}
		}
	}`)
	scsiView, err := BuildDetailView(scsiRaw, config.DefaultAlertConfig())
	if err != nil {
		t.Fatalf("BuildDetailView SCSI failed: %v", err)
	}
	var hasDefects, hasErrTable bool
	for _, sec := range scsiView.Sections {
		if sec.ID == "scsi_diagnostics" && sec.AnomalyCount == 1 {
			hasDefects = true
		}
		if sec.ID == "scsi_error_log" && sec.AnomalyCount == 1 && len(sec.Rows) == 2 {
			hasErrTable = true
		}
	}
	if !hasDefects || !hasErrTable {
		t.Fatalf("unexpected SCSI detail view: defects=%v errTable=%v", hasDefects, hasErrTable)
	}
}

func TestBuildDetailViewSupportsCustomProvidersAndDynamicConsumedKeys(t *testing.T) {
	raw := []byte(`{
		"model_name": "Extensible Disk",
		"smart_status": {"passed": true},
		"custom_vendor_metric": 99,
		"unhandled_future_field": {"foo": "bar"}
	}`)
	providers := append(DefaultDetailProviders(), customTestProvider{})
	view, err := BuildDetailViewWithProviders(raw, config.DefaultAlertConfig(), providers)
	if err != nil {
		t.Fatalf("BuildDetailViewWithProviders failed: %v", err)
	}
	consumed := make(map[string]bool, len(view.ConsumedKeys))
	for _, k := range view.ConsumedKeys {
		consumed[k] = true
	}
	if !consumed["custom_vendor_metric"] {
		t.Fatalf("expected custom_vendor_metric to be marked consumed, got %v", view.ConsumedKeys)
	}
	if consumed["unhandled_future_field"] {
		t.Fatalf("expected unhandled_future_field to remain unconsumed, got %v", view.ConsumedKeys)
	}
	if consumed["nvme_smart_health_information_log"] {
		t.Fatalf("expected absent keys not to appear in ConsumedKeys, got %v", view.ConsumedKeys)
	}
}
