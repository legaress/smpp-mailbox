package logging

import (
	"bytes"
	"log/slog"
	"os"
	"strings"
	"testing"
)

func TestSupportsColorNonTerminal(t *testing.T) {
	var buf bytes.Buffer
	if supportsColor(&buf) {
		t.Fatalf("expected supportsColor to be false for a non-*os.File writer")
	}
}

func TestSupportsColorRespectsNoColorEnv(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	if supportsColor(os.Stdout) {
		t.Fatalf("expected supportsColor to be false when NO_COLOR is set")
	}
}

func TestConsoleHandlerPlainOutput(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(newConsoleHandler(&buf, slog.LevelInfo))
	logger.Info("bind request", "system_id", "tester")

	out := buf.String()
	if !strings.Contains(out, "INFO") || !strings.Contains(out, "bind request") || !strings.Contains(out, "system_id=tester") {
		t.Fatalf("unexpected output: %q", out)
	}
	if strings.Contains(out, "\x1b[") {
		t.Fatalf("expected no ANSI escape codes for a non-terminal writer: %q", out)
	}
}

func TestConsoleHandlerRespectsLevel(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(newConsoleHandler(&buf, slog.LevelWarn))
	logger.Info("should be filtered out")
	logger.Warn("should appear")

	out := buf.String()
	if strings.Contains(out, "should be filtered out") {
		t.Fatalf("expected Info level to be filtered when handler level is Warn: %q", out)
	}
	if !strings.Contains(out, "should appear") {
		t.Fatalf("expected Warn message to appear: %q", out)
	}
}
