package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

func timeNowUnixNano() int64 { return time.Now().UnixNano() }

type Logger struct {
	mu   sync.Mutex
	file *os.File
	path string
}

func NewLogger(path string) *Logger {
	l := &Logger{path: path}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
		if f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			l.file = f
		}
	}
	return l
}

func (l *Logger) Printf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	line := fmt.Sprintf("[%s] %s\n", time.Now().Format("2006-01-02 15:04:05"), msg)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		_, _ = l.file.WriteString(line)
	}
	// 控制台版保留输出；windowed 版 stdout 为空也不报错。
	_, _ = os.Stdout.WriteString(line)
}

func (l *Logger) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
}

var unsafeName = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]+`)

func safeName(s, fallback string) string {
	s = strings.TrimSpace(s)
	s = unsafeName.ReplaceAllString(s, "_")
	s = strings.Trim(s, ". ")
	if s == "" {
		s = fallback
	}
	if len(s) > 120 {
		ext := filepath.Ext(s)
		base := strings.TrimSuffix(s, ext)
		if len(base) > 100 {
			base = base[:100]
		}
		s = base + ext
	}
	return s
}

func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) != "" {
			return strings.TrimSpace(line)
		}
	}
	return ""
}

func firstNonEmpty(xs ...string) string {
	for _, x := range xs {
		if strings.TrimSpace(x) != "" {
			return strings.TrimSpace(x)
		}
	}
	return ""
}

func asString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case jsonNumber:
		return x.String()
	case float64:
		return fmt.Sprintf("%v", x)
	case int:
		return fmt.Sprintf("%d", x)
	case bool:
		return fmt.Sprintf("%v", x)
	case nil:
		return ""
	default:
		return fmt.Sprintf("%v", x)
	}
}

// jsonNumber 是 encoding/json.Number 的最小接口，避免在 util 里重复导入。
type jsonNumber interface{ String() string }
