package main

import (
	"fmt"
	"log/slog"
	"net"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/legaress/smscsim"
	"github.com/legaress/smscsim/internal/logging"
	"github.com/legaress/smscsim/internal/web"
)

var wg sync.WaitGroup

func main() {
	logging.Setup()

	smscPort := getPort("SMSC_PORT", 2775)
	webPort := getPort("WEB_PORT", 12775)
	failedSubmits := "true" == os.Getenv("FAILED_SUBMITS")

	smsc := smscsim.NewSmsc(failedSubmits)
	if ms := os.Getenv("DLR_DELAY_MS"); ms != "" {
		n, err := strconv.Atoi(ms)
		if err != nil || n < 0 {
			slog.Error("invalid DLR_DELAY_MS", "value", ms)
			os.Exit(1)
		}
		smsc.DLRDelay = time.Duration(n) * time.Millisecond
	}

	// Bind both ports up front, synchronously, so a failure to bind
	// either one is reported before anything prints the "ready" banner
	// below, and before the other server has already started serving.
	smscLn, err := smsc.Listen(fmt.Sprint(":", smscPort))
	if err != nil {
		slog.Error("failed to bind SMPP port", "port", smscPort, "error", err)
		os.Exit(1)
	}

	webServer := web.NewWebServer(smsc)
	webLn, err := net.Listen("tcp", fmt.Sprint(":", webPort))
	if err != nil {
		slog.Error("failed to bind web port", "port", webPort, "error", err)
		os.Exit(1)
	}

	logging.PrintBanner(smscPort, webPort)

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
