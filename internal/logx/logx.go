package logx

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"gopkg.in/natefinch/lumberjack.v2"
)

const (
	defaultLevel     = "info"
	defaultLogPath   = "diskmon.log"
	rotateMaxSizeMB  = 20
	rotateMaxBackups = 10
	rotateMaxAgeDays = 14
	rotateCompress   = true
)

var (
	once         sync.Once
	configuredMu sync.Mutex
	configured   bool
	baseLogger   = zerolog.New(os.Stdout).With().Timestamp().Logger()
)

// Init configures the process-wide logger with a fixed rotating file sink.
// Rotation policies are intentionally hardcoded to keep operations predictable.
func Init(level, logPath string) error {
	configuredMu.Lock()
	defer configuredMu.Unlock()

	if strings.TrimSpace(level) == "" {
		level = defaultLevel
	}
	if strings.TrimSpace(logPath) == "" {
		logPath = defaultLogPath
	}
	lvl, err := zerolog.ParseLevel(strings.ToLower(strings.TrimSpace(level)))
	if err != nil {
		return fmt.Errorf("invalid log level %q: %w", level, err)
	}

	if err := ensureLogDir(logPath); err != nil {
		return err
	}
	rotator := &lumberjack.Logger{
		Filename:   logPath,
		MaxSize:    rotateMaxSizeMB,
		MaxBackups: rotateMaxBackups,
		MaxAge:     rotateMaxAgeDays,
		Compress:   rotateCompress,
	}

	output := io.MultiWriter(os.Stdout, rotator)
	zerolog.TimeFieldFormat = time.RFC3339
	zerolog.SetGlobalLevel(lvl)
	baseLogger = zerolog.New(output).With().Timestamp().Logger()
	zerolog.DefaultContextLogger = &baseLogger

	once.Do(func() {
		configured = true
	})
	if configured {
		Infof("logx: logger initialized level=%s file=%s rotate={max_size_mb:%d,max_backups:%d,max_age_days:%d,compress:%v}", lvl.String(), logPath, rotateMaxSizeMB, rotateMaxBackups, rotateMaxAgeDays, rotateCompress)
	}
	return nil
}

func ensureLogDir(path string) error {
	dir := filepath.Dir(path)
	if dir == "." || dir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create log directory %s: %w", dir, err)
	}
	return nil
}

func Debugf(format string, args ...interface{}) {
	baseLogger.Debug().Msgf(format, args...)
}

func Infof(format string, args ...interface{}) {
	baseLogger.Info().Msgf(format, args...)
}

func Warnf(format string, args ...interface{}) {
	baseLogger.Warn().Msgf(format, args...)
}

func Errorf(format string, args ...interface{}) {
	baseLogger.Error().Msgf(format, args...)
}

func Fatalf(format string, args ...interface{}) {
	baseLogger.Fatal().Msgf(format, args...)
}
