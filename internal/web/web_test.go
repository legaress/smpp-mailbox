package web

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	smppsandbox "github.com/legaress/smpp-sandbox"
)

func TestApiMessagesGetAndDelete(t *testing.T) {
	smsc := smppsandbox.NewSmsc(false)
	smsc.Outbox.Add(&smppsandbox.SentMessage{ID: "1", Text: "hi"})
	handler := apiMessagesHandler(smsc)

	req := httptest.NewRequest(http.MethodGet, "/api/messages", nil)
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET: expected 200, got %d", rec.Code)
	}
	var msgs []smppsandbox.SentMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &msgs); err != nil {
		t.Fatalf("GET: invalid JSON body %q: %v", rec.Body.String(), err)
	}
	if len(msgs) != 1 || msgs[0].ID != "1" {
		t.Fatalf("GET: unexpected body: %+v", msgs)
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/messages", nil)
	rec = httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE: expected 204, got %d", rec.Code)
	}
	if got := smsc.Outbox.List(); len(got) != 0 {
		t.Fatalf("DELETE: outbox not cleared: %+v", got)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/messages", nil)
	rec = httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST: expected 405, got %d", rec.Code)
	}
}

func TestApiMoHandlerErrors(t *testing.T) {
	smsc := smppsandbox.NewSmsc(false)
	handler := apiMoHandler(smsc)

	body, _ := json.Marshal(apiMoRequest{Sender: "1", Recipient: "2", Message: "hi", SystemID: "nope"})
	req := httptest.NewRequest(http.MethodPost, "/api/mo", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown session: expected 422, got %d: %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/mo", bytes.NewReader([]byte("{not json")))
	rec = httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid JSON: expected 400, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPut, "/api/mo", nil)
	rec = httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("PUT: expected 405, got %d", rec.Code)
	}
}

func TestApiMoHandlerSuccess(t *testing.T) {
	smsc := smppsandbox.NewSmsc(false)
	server, client := net.Pipe()
	defer client.Close()
	go io.Copy(io.Discard, client)
	smsc.Sessions.Store(1, smppsandbox.Session{SystemID: "s1", Conn: server, ReceiveMo: true})

	handler := apiMoHandler(smsc)
	body, _ := json.Marshal(apiMoRequest{Sender: "1", Recipient: "2", Message: "hi", SystemID: "s1"})
	req := httptest.NewRequest(http.MethodPost, "/api/mo", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp apiMoResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON body %q: %v", rec.Body.String(), err)
	}
	if !resp.Ok {
		t.Fatalf("expected ok:true, got %+v", resp)
	}
}

func TestApiMoHandlerGetSystemIds(t *testing.T) {
	smsc := smppsandbox.NewSmsc(false)
	server, client := net.Pipe()
	defer client.Close()
	go io.Copy(io.Discard, client)
	smsc.Sessions.Store(1, smppsandbox.Session{SystemID: "s1", Conn: server, ReceiveMo: true})

	handler := apiMoHandler(smsc)
	req := httptest.NewRequest(http.MethodGet, "/api/mo", nil)
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp apiMoSystemIdsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON body %q: %v", rec.Body.String(), err)
	}
	if len(resp.SystemIds) != 1 || resp.SystemIds[0] != "s1" {
		t.Fatalf("unexpected system_ids: %+v", resp.SystemIds)
	}
}

func TestApiResetHandler(t *testing.T) {
	smsc := smppsandbox.NewSmsc(false)
	smsc.Outbox.Add(&smppsandbox.SentMessage{ID: "1", Text: "hi"})
	server, client := net.Pipe()
	defer client.Close()
	go io.Copy(io.Discard, client)
	smsc.Sessions.Store(1, smppsandbox.Session{SystemID: "s1", Conn: server, ReceiveMo: true})

	handler := apiResetHandler(smsc)

	// An empty body still resets state, leaving config untouched.
	req := httptest.NewRequest(http.MethodPost, "/api/reset", nil)
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty body: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp apiResetResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("empty body: invalid JSON %q: %v", rec.Body.String(), err)
	}
	if !resp.Ok || resp.FailedSubmits || resp.FailedBinds {
		t.Fatalf("empty body: unexpected response: %+v", resp)
	}
	if len(smsc.Outbox.List()) != 0 {
		t.Fatalf("empty body: outbox not cleared")
	}
	if len(smsc.BoundSystemIds()) != 0 {
		t.Fatalf("empty body: session not disconnected")
	}

	// A body setting fields should apply them before resetting, and
	// echo the resulting config back.
	failedSubmits := true
	dlrDelayMs := 5
	silentSubmits := true
	failedSubmitStatus := uint32(smppsandbox.STS_INV_BIND_STS)
	dlrStatus := "EXPIRED"
	body, _ := json.Marshal(apiResetRequest{
		FailedSubmits:      &failedSubmits,
		DLRDelayMs:         &dlrDelayMs,
		SilentSubmits:      &silentSubmits,
		FailedSubmitStatus: &failedSubmitStatus,
		DLRStatus:          &dlrStatus,
	})
	req = httptest.NewRequest(http.MethodPost, "/api/reset", bytes.NewReader(body))
	rec = httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("config body: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("config body: invalid JSON %q: %v", rec.Body.String(), err)
	}
	if !resp.FailedSubmits || resp.DLRDelayMs != 5 {
		t.Fatalf("config body: unexpected response: %+v", resp)
	}
	if !resp.SilentSubmits || resp.FailedSubmitStatus != failedSubmitStatus || resp.DLRStatus != dlrStatus {
		t.Fatalf("config body: unexpected response: %+v", resp)
	}
	if !smsc.FailedSubmits {
		t.Fatalf("config body: Smsc.FailedSubmits not updated")
	}
	if !smsc.SilentSubmits || smsc.FailedSubmitStatus != smppsandbox.STS_INV_BIND_STS || smsc.DLRStatus != dlrStatus {
		t.Fatalf("config body: Smsc.SilentSubmits/FailedSubmitStatus/DLRStatus not updated: %+v", smsc)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/reset", bytes.NewReader([]byte("{not json")))
	rec = httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid JSON: expected 400, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/reset", nil)
	rec = httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET: expected 405, got %d", rec.Code)
	}
}

// TestAppPageRenders is a template-rendering smoke test, not a
// behavioral one: it only catches a broken Go template (a bad {{ }}
// action, a missing "icon-*" define, ExecuteTemplate erroring outright)
// -- it never runs a single line of Alpine/JS, so it would not have
// caught any of the real runtime bugs found manually against a live
// browser while building this UI (the nav needing an x-data root, the
// defer-ordering race, the nav height changing between views). That
// class of bug needs an actual browser; this project has no Go
// dependency that can drive one (see CLAUDE.md's "zero third-party Go
// dependencies"), so there isn't an automated substitute for it here.
func TestAppPageRenders(t *testing.T) {
	for _, path := range []string{"/", "/mo"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		appPageHandler()(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("%s: expected 200, got %d", path, rec.Code)
		}
		body := rec.Body.String()
		if strings.Contains(body, "{{") || strings.Contains(body, "}}") {
			t.Fatalf("%s: unresolved template action in output:\n%s", path, body)
		}
		for _, want := range []string{`x-data="appShell()"`, `id="favicon"`, `<svg`} {
			if !strings.Contains(body, want) {
				t.Fatalf("%s: expected output to contain %q", path, want)
			}
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/not-a-route", nil)
	rec := httptest.NewRecorder()
	appPageHandler()(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown path: expected 404, got %d", rec.Code)
	}
}
