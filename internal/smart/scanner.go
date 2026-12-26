package smart

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/lyq1996/diskmon/internal/config"
)

var partitionSuffixPattern = regexp.MustCompile(`-part\d+$`)

type ScannedDisk struct {
	Path             string `json:"path"`
	ByIDPath         string `json:"by_id_path,omitempty"`
	Type             string `json:"type,omitempty"`
	Protocol         string `json:"protocol,omitempty"`
	InfoName         string `json:"info_name,omitempty"`
	AlreadyMonitored bool   `json:"already_monitored"`
}

type ScanRunner interface {
	Scan(ctx context.Context) ([]byte, error)
}

type ByIDResolver func(devPath string) string

type execScanRunner struct{}

func (execScanRunner) Scan(ctx context.Context) ([]byte, error) {
	out, err := exec.CommandContext(ctx, "smartctl", "--scan-open", "-j").Output()
	if hasValidScanDevices(out) {
		return out, nil
	}
	fallback, ferr := exec.CommandContext(ctx, "smartctl", "--scan", "-j").Output()
	if hasValidScanDevices(fallback) {
		return fallback, nil
	}
	if len(out) > 0 && json.Valid(out) {
		return out, nil
	}
	if len(fallback) > 0 && json.Valid(fallback) {
		return fallback, nil
	}
	if err != nil {
		return nil, err
	}
	if ferr != nil {
		return nil, ferr
	}
	return nil, fmt.Errorf("smartctl scan returned empty output")
}

func hasValidScanDevices(raw []byte) bool {
	if len(raw) == 0 || !json.Valid(raw) {
		return false
	}
	var parsed struct {
		Devices []json.RawMessage `json:"devices"`
	}
	return json.Unmarshal(raw, &parsed) == nil && len(parsed.Devices) > 0
}

type Scanner struct {
	runner   ScanRunner
	resolver ByIDResolver
	timeout  time.Duration
}

func NewScanner(runner ScanRunner, resolver ByIDResolver) *Scanner {
	if runner == nil {
		runner = execScanRunner{}
	}
	return &Scanner{
		runner:   runner,
		resolver: resolver,
		timeout:  15 * time.Second,
	}
}

func (s *Scanner) Scan(ctx context.Context) ([]ScannedDisk, error) {
	runCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	out, err := s.runner.Scan(runCtx)
	if err != nil {
		return nil, fmt.Errorf("smartctl scan failed: %w", err)
	}
	resolver := s.resolver
	if resolver == nil {
		resolver = buildLinuxByIDResolver()
	}

	var parsed struct {
		Devices []struct {
			Name      string `json:"name"`
			InfoName  string `json:"info_name"`
			Type      string `json:"type"`
			Protocol  string `json:"protocol"`
			OpenError string `json:"open_error"`
		} `json:"devices"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return nil, fmt.Errorf("decode smartctl scan output: %w", err)
	}

	disks := make([]ScannedDisk, 0, len(parsed.Devices))
	for _, dev := range parsed.Devices {
		name := strings.TrimSpace(dev.Name)
		if name == "" {
			continue
		}
		typ := strings.TrimSpace(dev.Type)
		byID := ""
		if !config.IsMultiDiskControllerType(typ) && resolver != nil {
			byID = resolver(name)
		}
		disks = append(disks, ScannedDisk{
			Path:     name,
			ByIDPath: byID,
			Type:     typ,
			Protocol: strings.TrimSpace(dev.Protocol),
			InfoName: strings.TrimSpace(dev.InfoName),
		})
	}
	return disks, nil
}

func buildLinuxByIDResolver() ByIDResolver {
	entries, err := os.ReadDir("/dev/disk/by-id")
	if err != nil {
		return func(string) string { return "" }
	}
	byTarget := make(map[string][]string)
	for _, entry := range entries {
		name := entry.Name()
		if partitionSuffixPattern.MatchString(name) {
			continue
		}
		full := filepath.Join("/dev/disk/by-id", name)
		target, err := filepath.EvalSymlinks(full)
		if err != nil {
			continue
		}
		byTarget[target] = append(byTarget[target], full)
	}
	for target, candidates := range byTarget {
		sort.Slice(candidates, func(i, j int) bool {
			pi := byIDPriority(candidates[i])
			pj := byIDPriority(candidates[j])
			if pi != pj {
				return pi < pj
			}
			return candidates[i] < candidates[j]
		})
		byTarget[target] = candidates
	}
	return func(devPath string) string {
		resolvedTarget, err := filepath.EvalSymlinks(devPath)
		if err != nil {
			return ""
		}
		if candidates := byTarget[resolvedTarget]; len(candidates) > 0 {
			return candidates[0]
		}
		return ""
	}
}

func byIDPriority(path string) int {
	base := filepath.Base(path)
	switch {
	case strings.HasPrefix(base, "nvme-"):
		return 0
	case strings.HasPrefix(base, "ata-"):
		return 1
	case strings.HasPrefix(base, "scsi-"):
		return 2
	case strings.HasPrefix(base, "wwn-"):
		return 3
	default:
		return 4
	}
}
