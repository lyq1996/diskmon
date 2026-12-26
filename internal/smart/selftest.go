package smart

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/lyq1996/diskmon/internal/config"
)

const (
	SelfTestModeShort = "short"
	SelfTestModeLong  = "long"
)

type SelfTestRunner interface {
	StartSelfTest(ctx context.Context, entry config.DiskEntry, mode string) (string, error)
}

type ExecSelfTestRunner struct {
	Timeout time.Duration
}

func ValidateSelfTestMode(mode string) (string, error) {
	m := strings.ToLower(strings.TrimSpace(mode))
	switch m {
	case SelfTestModeShort, SelfTestModeLong:
		return m, nil
	default:
		return "", fmt.Errorf("mode must be short or long")
	}
}

func (r ExecSelfTestRunner) StartSelfTest(ctx context.Context, entry config.DiskEntry, mode string) (string, error) {
	validMode, err := ValidateSelfTestMode(mode)
	if err != nil {
		return "", err
	}
	validEntry, err := ValidateSmartctlEntry(entry)
	if err != nil {
		return "", err
	}
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	args := make([]string, 0, 8)
	if validEntry.Type != "" {
		args = append(args, "-d", validEntry.Type)
	}
	args = append(args, "-t", validMode, "-j", "--", validEntry.Path)
	out, err := exec.CommandContext(cmdCtx, "smartctl", args...).Output()
	msg := extractSelfTestMessage(out)
	if err != nil {
		exitCode := extractExitCode(err)
		if exitCode >= 0 && len(out) > 0 && json.Valid(out) {
			jsonExit, _, hasMeta := ExtractSmartctlExitStatus(out)
			effectiveExit := exitCode
			if hasMeta && effectiveExit == 0 {
				effectiveExit = jsonExit
			}
			if (effectiveExit & 0x07) == 0 {
				if msg == "" {
					msg = fmt.Sprintf("Started %s self-test on %s", validMode, validEntry.DisplayName())
				}
				return msg, nil
			}
		}
		if msg == "" {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				msg = trimMessageRunes(strings.TrimSpace(string(exitErr.Stderr)), 300)
			}
		}
		if msg != "" {
			return msg, fmt.Errorf("smartctl self-test failed: %s", msg)
		}
		return "", fmt.Errorf("smartctl self-test failed: %w", err)
	}
	if msg == "" {
		msg = fmt.Sprintf("Started %s self-test on %s", validMode, validEntry.DisplayName())
	}
	return msg, nil
}

func extractSelfTestMessage(raw []byte) string {
	var parsed struct {
		Smartctl struct {
			Messages []struct {
				String string `json:"string"`
			} `json:"messages"`
		} `json:"smartctl"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return trimMessageRunes(strings.TrimSpace(string(raw)), 300)
	}
	parts := make([]string, 0, len(parsed.Smartctl.Messages))
	for _, m := range parsed.Smartctl.Messages {
		if s := strings.TrimSpace(m.String); s != "" {
			parts = append(parts, s)
		}
	}
	return trimMessageRunes(strings.Join(parts, "; "), 300)
}

func trimMessageRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	count := 0
	for idx := range s {
		if count == maxRunes {
			return s[:idx] + "..."
		}
		count++
	}
	return s
}
