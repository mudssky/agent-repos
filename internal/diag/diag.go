package diag

import (
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
)

const redactedMask = "***"

var (
	// activeLogger holds the process-wide diagnostic logger (silent DiscardHandler by default).
	activeLogger atomic.Pointer[slog.Logger]

	// sensitiveFlagNames lists CLI flags whose separate or "=value" argument should be redacted.
	sensitiveFlagNames = []string{
		"--token",
		"--password",
		"--passwd",
		"--secret",
		"--api-key",
		"--apikey",
		"--auth",
		"--authorization",
		"--header",
	}

	urlSchemeRe  = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^\s'"` + "`" + `]+)`)
	bearerRe     = regexp.MustCompile(`(?i)\b(Bearer|Basic|Token)\s+([^\s'"]+)`)
	secretPairRe = regexp.MustCompile(`(?i)\b([A-Z0-9_]*(?:TOKEN|SECRET|PASSWORD|PASSWD|API_KEY|APIKEY|AUTH)[A-Z0-9_]*)=([^\s'"]+)`)
)

func init() {
	activeLogger.Store(slog.New(slog.DiscardHandler))
}

// Options configures CLI diagnostic logging for a command invocation.
type Options struct {
	Debug    bool
	EnvLevel string
	LogFile  string
	Stderr   io.Writer
}

// Logger returns the current CLI diagnostic logger. When diagnostic logging is
// disabled, the returned logger discards all records with negligible overhead.
func Logger() *slog.Logger {
	if l := activeLogger.Load(); l != nil {
		return l
	}
	return slog.New(slog.DiscardHandler)
}

// Enabled reports whether diagnostic logging is active at the given level.
func Enabled(level slog.Level) bool {
	return Logger().Handler().Enabled(nil, level) //nolint:staticcheck // nil context is explicitly accepted by slog.Handler.Enabled
}

// ParseLevel converts a level string ("debug", "info", "warn", "error", "off", "")
// into a slog.Level and an enabled boolean.
func ParseLevel(raw string) (slog.Level, bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "off", "none", "false", "0":
		return slog.LevelInfo, false, nil
	case "debug", "trace":
		return slog.LevelDebug, true, nil
	case "info":
		return slog.LevelInfo, true, nil
	case "warn", "warning":
		return slog.LevelWarn, true, nil
	case "error":
		return slog.LevelError, true, nil
	default:
		return slog.LevelInfo, false, fmt.Errorf("invalid log level %q (expected debug, info, warn, error, or off)", raw)
	}
}

// Configure activates CLI diagnostic logging according to opts and returns a cleanup
// function that closes any opened log file and restores the previous logger.
func Configure(opts Options) (func(), error) {
	level, enabled, err := ParseLevel(opts.EnvLevel)
	if err != nil {
		return func() {}, err
	}
	if opts.Debug {
		level = slog.LevelDebug
		enabled = true
	}
	logPath := strings.TrimSpace(opts.LogFile)
	if logPath != "" && !enabled {
		level = slog.LevelDebug
		enabled = true
	}
	if !enabled {
		prev := activeLogger.Swap(slog.New(slog.DiscardHandler))
		return func() { activeLogger.Store(prev) }, nil
	}

	out := opts.Stderr
	var file *os.File
	if logPath != "" {
		cleaned := filepath.Clean(logPath)
		if err := os.MkdirAll(filepath.Dir(cleaned), 0o700); err != nil {
			return func() {}, fmt.Errorf("create log file directory: %w", err)
		}
		f, err := os.OpenFile(cleaned, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return func() {}, fmt.Errorf("open log file %s: %w", cleaned, err)
		}
		file = f
		out = f
	}
	if out == nil {
		out = os.Stderr
	}

	handler := slog.NewTextHandler(out, &slog.HandlerOptions{Level: level})
	prev := activeLogger.Swap(slog.New(handler))
	return func() {
		activeLogger.Store(prev)
		if file != nil {
			_ = file.Close()
		}
	}, nil
}

// SanitizeURL masks credentials in a URL while preserving host and path.
func SanitizeURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	user := u.User.Username()
	_, hasPass := u.User.Password()
	if hasPass {
		return strings.Replace(raw, u.User.String()+"@", user+":"+redactedMask+"@", 1)
	}
	return strings.Replace(raw, u.User.String()+"@", redactedMask+"@", 1)
}

// SanitizeString masks URL credentials, bearer/basic auth headers, and common secret assignments.
func SanitizeString(s string) string {
	if s == "" {
		return s
	}
	out := urlSchemeRe.ReplaceAllStringFunc(s, SanitizeURL)
	out = bearerRe.ReplaceAllString(out, "$1 "+redactedMask)
	out = secretPairRe.ReplaceAllString(out, "$1="+redactedMask)
	return out
}

func isSensitiveFlag(arg string) bool {
	return slices.Contains(sensitiveFlagNames, strings.ToLower(arg))
}

// SanitizeArgs returns a copy of args with sensitive flag values and URL credentials redacted.
func SanitizeArgs(args []string) []string {
	if len(args) == 0 {
		return nil
	}
	out := make([]string, len(args))
	maskNext := false
	for i, arg := range args {
		if maskNext {
			out[i] = redactedMask
			maskNext = false
			continue
		}
		if isSensitiveFlag(arg) {
			out[i] = arg
			maskNext = true
			continue
		}
		if eq := strings.IndexByte(arg, '='); eq > 0 && isSensitiveFlag(arg[:eq]) {
			out[i] = arg[:eq+1] + redactedMask
			continue
		}
		out[i] = SanitizeString(arg)
	}
	return out
}
