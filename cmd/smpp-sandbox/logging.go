package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
)

// ANSI escape codes. Kept to the small, widely-supported set (no 256-color
// or truecolor), since this is meant to look fine in any terminal that
// supports color at all.
const (
	ansiReset  = "\x1b[0m"
	ansiBold   = "\x1b[1m"
	ansiDim    = "\x1b[2m"
	ansiRed    = "\x1b[31m"
	ansiGreen  = "\x1b[32m"
	ansiYellow = "\x1b[33m"
	ansiCyan   = "\x1b[36m"
	ansiGray   = "\x1b[90m"
)

// supportsColor follows the two conventions that matter here: NO_COLOR
// (https://no-color.org) always wins, and otherwise color is only used
// when writing to an actual terminal, not a file or a pipe (e.g. `docker
// logs`, redirected output, or CI logs, where escape codes are just noise
// or get mangled).
func supportsColor(w io.Writer) bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	stat, err := f.Stat()
	if err != nil {
		return false
	}
	return stat.Mode()&os.ModeCharDevice != 0
}

// consoleHandler is a slog.Handler for human-readable, optionally
// colorized console output -- short enough not to need a dependency,
// which is the whole reason this isn't just slog.NewTextHandler plus a
// color library.
type consoleHandler struct {
	w     io.Writer
	color bool
	level slog.Leveler
	attrs []slog.Attr
}

func newConsoleHandler(w io.Writer, level slog.Leveler) *consoleHandler {
	return &consoleHandler{w: w, color: supportsColor(w), level: level}
}

func (h *consoleHandler) Enabled(_ context.Context, level slog.Level) bool {
	minLevel := slog.LevelInfo
	if h.level != nil {
		minLevel = h.level.Level()
	}
	return level >= minLevel
}

func (h *consoleHandler) Handle(_ context.Context, r slog.Record) error {
	var buf bytes.Buffer

	ts := r.Time.Format("15:04:05.000")
	label, color := levelLabel(r.Level)

	if h.color {
		fmt.Fprintf(&buf, "%s%s%s %s%-5s%s %s", ansiGray, ts, ansiReset, color, label, ansiReset, r.Message)
	} else {
		fmt.Fprintf(&buf, "%s %-5s %s", ts, label, r.Message)
	}

	attrs := make([]slog.Attr, 0, len(h.attrs)+r.NumAttrs())
	attrs = append(attrs, h.attrs...)
	r.Attrs(func(a slog.Attr) bool {
		attrs = append(attrs, a)
		return true
	})
	for _, a := range attrs {
		if h.color {
			fmt.Fprintf(&buf, " %s%s=%s%v", ansiDim, a.Key, ansiReset, a.Value.Any())
		} else {
			fmt.Fprintf(&buf, " %s=%v", a.Key, a.Value.Any())
		}
	}
	buf.WriteByte('\n')

	_, err := h.w.Write(buf.Bytes())
	return err
}

func (h *consoleHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	nh := *h
	nh.attrs = append(append([]slog.Attr{}, h.attrs...), attrs...)
	return &nh
}

// WithGroup isn't implemented beyond identity: this simulator's logs are
// flat (a handful of key=value attrs per line), so grouping would add
// complexity with nothing in this codebase that needs it.
func (h *consoleHandler) WithGroup(_ string) slog.Handler {
	return h
}

func levelLabel(l slog.Level) (string, string) {
	switch {
	case l >= slog.LevelError:
		return "ERROR", ansiRed
	case l >= slog.LevelWarn:
		return "WARN", ansiYellow
	case l >= slog.LevelInfo:
		return "INFO", ansiCyan
	default:
		return "DEBUG", ansiGray
	}
}

// setupLogger installs the colored console handler as slog's default logger.
func setupLogger() {
	slog.SetDefault(slog.New(newConsoleHandler(os.Stdout, slog.LevelInfo)))
}

// printBanner prints a short, Vite-style startup summary once both
// servers are confirmed bound -- meant to be glanceable and to put a
// directly-usable URL in front of the person running this, instead of
// making them infer it from two separate log lines.
func printBanner(smscPort, webPort int) {
	color := supportsColor(os.Stdout)
	styled := func(code, s string) string {
		if !color {
			return s
		}
		return code + s + ansiReset
	}

	fmt.Println()
	fmt.Printf("  %s  %s\n", styled(ansiBold, "smpp-sandbox"), styled(ansiGreen, "ready"))
	fmt.Println()
	fmt.Printf("  %s  %s  %s\n", styled(ansiGreen, "➜"), styled(ansiBold, "SMPP:"), styled(ansiCyan, fmt.Sprintf("smpp://localhost:%d", smscPort)))
	fmt.Printf("  %s  %s   %s\n", styled(ansiGreen, "➜"), styled(ansiBold, "Web:"), styled(ansiCyan, fmt.Sprintf("http://localhost:%d/", webPort)))
	fmt.Println()
}
