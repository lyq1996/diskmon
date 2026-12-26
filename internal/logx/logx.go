package logx

import (
	"bytes"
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
	DefaultLevel     = "info"
	DefaultLogPath   = "diskmon.log"
	rotateMaxSizeMB  = 20
	rotateMaxBackups = 10
	rotateMaxAgeDays = 14
	rotateCompress   = true
	maxTailReadBytes = 256 * 1024
)

var (
	loggerMu      sync.RWMutex
	activeSink    io.Closer
	activeLogPath string
	baseLogger    zerolog.Logger
)

type resilientMultiWriter struct {
	writers []io.Writer
}

func (m resilientMultiWriter) Write(p []byte) (int, error) {
	for _, w := range m.writers {
		if w == nil {
			continue
		}
		_, _ = w.Write(p)
	}
	return len(p), nil
}

func init() {
	zerolog.TimeFieldFormat = time.RFC3339
	baseLogger = zerolog.New(os.Stdout).With().Timestamp().Logger()
}

func ParseLevel(level string) (zerolog.Level, error) {
	trimmed := strings.ToLower(strings.TrimSpace(level))
	if trimmed == "" {
		trimmed = DefaultLevel
	}
	switch trimmed {
	case "debug":
		return zerolog.DebugLevel, nil
	case "info":
		return zerolog.InfoLevel, nil
	case "warn", "warning":
		return zerolog.WarnLevel, nil
	case "error":
		return zerolog.ErrorLevel, nil
	default:
		return zerolog.InfoLevel, fmt.Errorf("invalid log level %q: allowed debug, info, warn, error", level)
	}
}

func SetLevel(level string) error {
	lvl, err := ParseLevel(level)
	if err != nil {
		return err
	}
	loggerMu.Lock()
	baseLogger = baseLogger.Level(lvl)
	loggerMu.Unlock()
	Infof("logx: level updated level=%s", lvl.String())
	return nil
}

func ActiveLogPath() string {
	loggerMu.RLock()
	defer loggerMu.RUnlock()
	return activeLogPath
}

func Close() error {
	loggerMu.Lock()
	prev := activeSink
	activeSink = nil
	activeLogPath = ""
	baseLogger = zerolog.New(os.Stdout).With().Timestamp().Logger()
	loggerMu.Unlock()
	if prev != nil {
		return prev.Close()
	}
	return nil
}

func Init(level, logPath string) error {
	lvl, err := ParseLevel(level)
	if err != nil {
		return err
	}
	logPath = strings.TrimSpace(logPath)
	if logPath == "" {
		logPath = DefaultLogPath
	}

	if err := ensureLogDir(logPath); err != nil {
		return err
	}
	if err := validateWritableLogFile(logPath); err != nil {
		return err
	}
	rotator := &lumberjack.Logger{
		Filename:   logPath,
		MaxSize:    rotateMaxSizeMB,
		MaxBackups: rotateMaxBackups,
		MaxAge:     rotateMaxAgeDays,
		Compress:   rotateCompress,
	}

	output := resilientMultiWriter{writers: []io.Writer{os.Stdout, rotator}}
	next := zerolog.New(output).Level(lvl).With().Timestamp().Logger()

	loggerMu.Lock()
	prev := activeSink
	activeSink = rotator
	activeLogPath = logPath
	baseLogger = next
	loggerMu.Unlock()

	if prev != nil {
		_ = prev.Close()
	}

	Infof(
		"logx: logger initialized level=%s file=%s rotate={max_size_mb:%d,max_backups:%d,max_age_days:%d,compress:%v}",
		lvl.String(),
		logPath,
		rotateMaxSizeMB,
		rotateMaxBackups,
		rotateMaxAgeDays,
		rotateCompress,
	)
	return nil
}

func validateWritableLogFile(path string) error {
	if info, err := os.Stat(path); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("log path %s is not a regular file", path)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("stat log file %s: %w", path, err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("open log file %s: %w", path, err)
	}
	info, statErr := f.Stat()
	closeErr := f.Close()
	if statErr != nil {
		return fmt.Errorf("stat opened log file %s: %w", path, statErr)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("log path %s is not a regular file", path)
	}
	if closeErr != nil {
		return fmt.Errorf("close log file %s: %w", path, closeErr)
	}
	return nil
}

func ReadTailLines(path string, maxLines int) ([]string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return []string{}, nil
	}
	if maxLines <= 0 {
		maxLines = 200
	}
	if maxLines > 1000 {
		maxLines = 1000
	}
	preInfo, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, err
	}
	if !preInfo.Mode().IsRegular() {
		return nil, fmt.Errorf("log path %s is not a regular file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("log path %s is not a regular file", path)
	}
	size := info.Size()
	start := int64(0)
	if size > maxTailReadBytes {
		start = size - maxTailReadBytes
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxTailReadBytes*2))
	if err != nil {
		return nil, err
	}
	if start > 0 && len(data) == 0 {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		start = 0
		data, err = io.ReadAll(io.LimitReader(f, maxTailReadBytes))
		if err != nil {
			return nil, err
		}
	}
	if len(data) > maxTailReadBytes {
		data = data[len(data)-maxTailReadBytes:]
		start = 1
	}
	if start > 0 {
		if idx := bytes.IndexByte(data, '\n'); idx >= 0 {
			data = data[idx+1:]
		}
	}
	normalized := strings.ReplaceAll(string(data), "\r\n", "\n")
	rawLines := strings.Split(strings.TrimRight(normalized, "\n"), "\n")
	if len(rawLines) == 1 && rawLines[0] == "" {
		return []string{}, nil
	}
	if len(rawLines) > maxLines {
		rawLines = rawLines[len(rawLines)-maxLines:]
	}
	return rawLines, nil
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
	loggerMu.RLock()
	baseLogger.Debug().Msgf(format, args...)
	loggerMu.RUnlock()
}

func Infof(format string, args ...interface{}) {
	loggerMu.RLock()
	baseLogger.Info().Msgf(format, args...)
	loggerMu.RUnlock()
}

func Warnf(format string, args ...interface{}) {
	loggerMu.RLock()
	baseLogger.Warn().Msgf(format, args...)
	loggerMu.RUnlock()
}

func Errorf(format string, args ...interface{}) {
	loggerMu.RLock()
	baseLogger.Error().Msgf(format, args...)
	loggerMu.RUnlock()
}

func Fatalf(format string, args ...interface{}) {
	loggerMu.RLock()
	l := baseLogger
	loggerMu.RUnlock()
	l.Fatal().Msgf(format, args...)
}
