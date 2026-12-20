package main

import (
	"fmt"
	"log/slog"
	"net"
	"os"
	"strconv"
	"sync"
	"time"

	smppsandbox "github.com/legaress/smpp-sandbox"
	"github.com/legaress/smpp-sandbox/internal/web"
)

var wg sync.WaitGroup

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(runHealthcheck())
	}

	setupLogger()

	smscPort := getPort("SMSC_PORT", 2775)
	webPort := getPort("WEB_PORT", 12775)
	failedSubmits := os.Getenv("FAILED_SUBMITS") == "true"

	smsc := smppsandbox.NewSmsc(failedSubmits)
	smsc.FailedBinds = os.Getenv("FAILED_BINDS") == "true"
	if d, ok := getDurationMs("DLR_DELAY_MS", true); ok {
		smsc.DLRDelay = d
	}
	if d, ok := getDurationMs("ENQUIRE_LINK_INTERVAL_MS", false); ok {
		smsc.EnquireLinkInterval = d
	}

	// Bind both ports up front, synchronously, so a failure to bind
	// either one is reported before anything prints the "ready" banner
	// below, and before the other server has already started serving.
	smscLn, err := smsc.Listen(fmt.Sprint(":", smscPort))
	if err != nil {
		slog.Error("failed to bind SMPP port", "port", smscPort, "error", err)
		os.Exit(1)
	}

	webServer := web.NewServer(smsc)
	webLn, err := net.Listen("tcp", fmt.Sprint(":", webPort))
	if err != nil {
		slog.Error("failed to bind web port", "port", webPort, "error", err)
		os.Exit(1)
	}

	printBanner(smscPort, webPort)

	wg.Add(2)
	go func() {
		defer wg.Done()
		smsc.Serve(smscLn)
	}()
	go func() {
		defer wg.Done()
		webServer.Serve(webLn)
	}()

	wg.Wait()
}

// getDurationMs parses envVar as a millisecond duration. ok is false when
// the var is unset. rejectNegative controls whether a negative value is
// treated as invalid input (as for DLR_DELAY_MS) or a valid value (as for
// ENQUIRE_LINK_INTERVAL_MS, where negative/zero disables the keepalive).
func getDurationMs(envVar string, rejectNegative bool) (d time.Duration, ok bool) {
	ms := os.Getenv(envVar)
	if ms == "" {
		return 0, false
	}
	n, err := strconv.Atoi(ms)
	if err != nil || (rejectNegative && n < 0) {
		slog.Error("invalid "+envVar, "value", ms)
		os.Exit(1)
	}
	return time.Duration(n) * time.Millisecond, true
}

func getPort(envVar string, defVal int) int {
	port := defVal
	portStr := os.Getenv(envVar)
	if portStr != "" {
		p, err := strconv.Atoi(portStr)
		if err != nil || p < 1 {
			slog.Error("invalid port", "env_var", envVar, "value", portStr)
			os.Exit(1)
		} else {
			port = p
		}
	}
	return port
}
