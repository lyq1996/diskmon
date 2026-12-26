package service

import (
	"fmt"
	"strings"

	"github.com/lyq1996/diskmon/internal/smart"
)

func (s *Service) RenderPrometheusMetrics() string {
	overview := s.buildDashboardOverview(false)
	var b strings.Builder

	b.WriteString("# HELP diskmon_disks_total Total number of configured disks.\n")
	b.WriteString("# TYPE diskmon_disks_total gauge\n")
	b.WriteString(fmt.Sprintf("diskmon_disks_total %d\n", overview.Summary.Total))

	b.WriteString("# HELP diskmon_disk_info Static and discovered metadata about each monitored disk.\n")
	b.WriteString("# TYPE diskmon_disk_info gauge\n")
	for _, d := range overview.Disks {
		b.WriteString(fmt.Sprintf("diskmon_disk_info{%s} 1\n", promInfoLabels(d)))
	}

	b.WriteString("# HELP diskmon_disk_smart_passed SMART health check status (1=passed, 0=failed).\n")
	b.WriteString("# TYPE diskmon_disk_smart_passed gauge\n")
	for _, d := range overview.Disks {
		if d.SmartStatus == smart.StatusPassed {
			b.WriteString(fmt.Sprintf("diskmon_disk_smart_passed{%s} 1\n", promLabels(d)))
		} else if d.SmartStatus == smart.StatusFailed {
			b.WriteString(fmt.Sprintf("diskmon_disk_smart_passed{%s} 0\n", promLabels(d)))
		}
	}

	b.WriteString("# HELP diskmon_disk_temperature_celsius Disk temperature in degrees Celsius.\n")
	b.WriteString("# TYPE diskmon_disk_temperature_celsius gauge\n")
	for _, d := range overview.Disks {
		if d.TemperatureC != nil {
			b.WriteString(fmt.Sprintf("diskmon_disk_temperature_celsius{%s} %g\n", promLabels(d), *d.TemperatureC))
		}
	}

	b.WriteString("# HELP diskmon_disk_power_on_hours Disk cumulative power-on hours.\n")
	b.WriteString("# TYPE diskmon_disk_power_on_hours gauge\n")
	for _, d := range overview.Disks {
		if d.PowerOnHours != nil {
			b.WriteString(fmt.Sprintf("diskmon_disk_power_on_hours{%s} %d\n", promLabels(d), *d.PowerOnHours))
		}
	}

	b.WriteString("# HELP diskmon_disk_capacity_bytes Disk user capacity in bytes.\n")
	b.WriteString("# TYPE diskmon_disk_capacity_bytes gauge\n")
	for _, d := range overview.Disks {
		if d.CapacityBytes > 0 {
			b.WriteString(fmt.Sprintf("diskmon_disk_capacity_bytes{%s} %d\n", promLabels(d), d.CapacityBytes))
		}
	}

	b.WriteString("# HELP diskmon_disk_reallocated_sectors ATA reallocated sector count.\n")
	b.WriteString("# TYPE diskmon_disk_reallocated_sectors gauge\n")
	for _, d := range overview.Disks {
		if d.ReallocatedSectors != nil {
			b.WriteString(fmt.Sprintf("diskmon_disk_reallocated_sectors{%s} %d\n", promLabels(d), *d.ReallocatedSectors))
		}
	}

	b.WriteString("# HELP diskmon_disk_pending_sectors ATA current pending sector count.\n")
	b.WriteString("# TYPE diskmon_disk_pending_sectors gauge\n")
	for _, d := range overview.Disks {
		if d.PendingSectors != nil {
			b.WriteString(fmt.Sprintf("diskmon_disk_pending_sectors{%s} %d\n", promLabels(d), *d.PendingSectors))
		}
	}

	b.WriteString("# HELP diskmon_disk_uncorrectable_sectors ATA offline uncorrectable sector count.\n")
	b.WriteString("# TYPE diskmon_disk_uncorrectable_sectors gauge\n")
	for _, d := range overview.Disks {
		if d.UncorrectableSectors != nil {
			b.WriteString(fmt.Sprintf("diskmon_disk_uncorrectable_sectors{%s} %d\n", promLabels(d), *d.UncorrectableSectors))
		}
	}

	b.WriteString("# HELP diskmon_disk_nvme_percentage_used NVMe percentage used wear indicator.\n")
	b.WriteString("# TYPE diskmon_disk_nvme_percentage_used gauge\n")
	for _, d := range overview.Disks {
		if d.NVMePercentageUsed != nil {
			b.WriteString(fmt.Sprintf("diskmon_disk_nvme_percentage_used{%s} %d\n", promLabels(d), *d.NVMePercentageUsed))
		}
	}

	b.WriteString("# HELP diskmon_disk_nvme_media_errors NVMe media and data integrity errors.\n")
	b.WriteString("# TYPE diskmon_disk_nvme_media_errors gauge\n")
	for _, d := range overview.Disks {
		if d.NVMeMediaErrors != nil {
			b.WriteString(fmt.Sprintf("diskmon_disk_nvme_media_errors{%s} %d\n", promLabels(d), *d.NVMeMediaErrors))
		}
	}

	b.WriteString("# HELP diskmon_disk_scsi_grown_defects SCSI grown defect list count.\n")
	b.WriteString("# TYPE diskmon_disk_scsi_grown_defects gauge\n")
	for _, d := range overview.Disks {
		if d.SCSIGrownDefects != nil {
			b.WriteString(fmt.Sprintf("diskmon_disk_scsi_grown_defects{%s} %d\n", promLabels(d), *d.SCSIGrownDefects))
		}
	}

	b.WriteString("# HELP diskmon_disk_consecutive_errors Consecutive SMART collection failures for this disk.\n")
	b.WriteString("# TYPE diskmon_disk_consecutive_errors gauge\n")
	for _, d := range overview.Disks {
		b.WriteString(fmt.Sprintf("diskmon_disk_consecutive_errors{%s} %d\n", promLabels(d), d.ConsecutiveErrors))
	}

	b.WriteString("# HELP diskmon_disk_standby Whether the disk was skipped in standby mode (1=standby, 0=active).\n")
	b.WriteString("# TYPE diskmon_disk_standby gauge\n")
	for _, d := range overview.Disks {
		val := 0
		if d.Standby {
			val = 1
		}
		b.WriteString(fmt.Sprintf("diskmon_disk_standby{%s} %d\n", promLabels(d), val))
	}

	b.WriteString("# HELP diskmon_disk_last_collect_timestamp_seconds Unix timestamp of last SMART snapshot.\n")
	b.WriteString("# TYPE diskmon_disk_last_collect_timestamp_seconds gauge\n")
	for _, d := range overview.Disks {
		if d.LastUpdatedUnix > 0 {
			b.WriteString(fmt.Sprintf("diskmon_disk_last_collect_timestamp_seconds{%s} %d\n", promLabels(d), d.LastUpdatedUnix))
		}
	}

	return b.String()
}

func promLabels(d DiskOverview) string {
	return fmt.Sprintf(
		`disk="%s",label="%s"`,
		escapePromLabel(d.Key),
		escapePromLabel(d.Label),
	)
}

func promInfoLabels(d DiskOverview) string {
	return fmt.Sprintf(
		`disk="%s",label="%s",model="%s",protocol="%s"`,
		escapePromLabel(d.Key),
		escapePromLabel(d.Label),
		escapePromLabel(d.Model),
		escapePromLabel(d.Protocol),
	)
}

func escapePromLabel(v string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", "")
	return r.Replace(v)
}
