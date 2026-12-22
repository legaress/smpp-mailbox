package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"time"
)

const (
	healthcheckTimeout = 3 * time.Second
	enquireLink        = 0x00000015
	enquireLinkResp    = 0x80000015
)

// runHealthcheck backs `smpp-sandbox healthcheck`, invoked by the
// Dockerfile's HEALTHCHECK. The final image is distroless/static (no
// shell, no curl/wget), so the binary has to probe itself. A bare TCP
// connect would pass even if the PDU read loop were wedged or deadlocked,
// so this sends a real unauthenticated enquire_link (allowed pre-bind, see
// the ENQUIRE_LINK case in smsc.go, and unaffected by FAILED_SUBMITS/
// FAILED_BINDS) and checks the enquire_link_resp comes back, plus an HTTP
// GET against the web UI.
func runHealthcheck() int {
	smscPort := getPort("SMSC_PORT", 2775)
	webPort := getPort("WEB_PORT", 12775)

	ok := true
	if err := checkSmppPort(smscPort); err != nil {
		fmt.Fprintln(os.Stderr, "healthcheck: smpp:", err)
		ok = false
	}
	if err := checkWebPort(webPort); err != nil {
		fmt.Fprintln(os.Stderr, "healthcheck: web:", err)
		ok = false
	}
	if !ok {
		return 1
	}
	return 0
}

func checkSmppPort(port int) error {
	conn, err := net.DialTimeout("tcp", fmt.Sprint("127.0.0.1:", port), healthcheckTimeout)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(healthcheckTimeout)); err != nil {
		return err
	}

	const seqNum = 1
	req := make([]byte, 16)
	binary.BigEndian.PutUint32(req[0:4], 16)
	binary.BigEndian.PutUint32(req[4:8], enquireLink)
	binary.BigEndian.PutUint32(req[8:12], 0)
	binary.BigEndian.PutUint32(req[12:16], seqNum)
	if _, err := conn.Write(req); err != nil {
		return err
	}

	resp := make([]byte, 16)
	if _, err := io.ReadFull(conn, resp); err != nil {
		return fmt.Errorf("reading enquire_link_resp: %w", err)
	}
	if cmdId := binary.BigEndian.Uint32(resp[4:8]); cmdId != enquireLinkResp {
		return fmt.Errorf("unexpected command_id in response: 0x%08x", cmdId)
	}
	if cmdSts := binary.BigEndian.Uint32(resp[8:12]); cmdSts != 0 {
		return fmt.Errorf("non-OK command_status in response: 0x%08x", cmdSts)
	}
	return nil
}

func checkWebPort(port int) error {
	client := http.Client{Timeout: healthcheckTimeout}
	resp, err := client.Get(fmt.Sprint("http://127.0.0.1:", port, "/"))
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status: %s", resp.Status)
	}
	return nil
}
