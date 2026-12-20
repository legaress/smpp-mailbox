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
	setupLogger()

	smscPort := getPort("SMSC_PORT", 2775)
	webPort := getPort("WEB_PORT", 12775)
	failedSubmits := os.Getenv("FAILED_SUBMITS") == "true"

	smsc := smppsandbox.NewSmsc(failedSubmits)
	smsc.FailedBinds = os.Getenv("FAILED_BINDS") == "true"
	if ms := os.Getenv("DLR_DELAY_MS"); ms != "" {
		n, err := strconv.Atoi(ms)
		if err != nil || n < 0 {
			slog.Error("invalid DLR_DELAY_MS", "value", ms)
			os.Exit(1)
		}
		smsc.DLRDelay = time.Duration(n) * time.Millisecond
	}
	if ms := os.Getenv("ENQUIRE_LINK_INTERVAL_MS"); ms != "" {
		n, err := strconv.Atoi(ms)
		if err != nil {
			slog.Error("invalid ENQUIRE_LINK_INTERVAL_MS", "value", ms)
			os.Exit(1)
		}
		smsc.EnquireLinkInterval = time.Duration(n) * time.Millisecond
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
