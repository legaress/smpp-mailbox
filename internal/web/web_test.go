package web

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/legaress/smpp-mailbox"
)

func TestApiMessagesGetAndDelete(t *testing.T) {
	smsc := smppmailbox.NewSmsc(false)
	smsc.Outbox.Add(&smppmailbox.SentMessage{ID: "1", Text: "hi"})
	handler := apiMessagesHandler(smsc)

	req := httptest.NewRequest(http.MethodGet, "/api/messages", nil)
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET: expected 200, got %d", rec.Code)
	}
	var msgs []smppmailbox.SentMessage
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
	smsc := smppmailbox.NewSmsc(false)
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

	req = httptest.NewRequest(http.MethodGet, "/api/mo", nil)
	rec = httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET: expected 405, got %d", rec.Code)
	}
}

func TestApiMoHandlerSuccess(t *testing.T) {
	smsc := smppmailbox.NewSmsc(false)
	server, client := net.Pipe()
	defer client.Close()
	go io.Copy(io.Discard, client)
	smsc.Sessions.Store(1, smppmailbox.Session{SystemID: "s1", Conn: server, ReceiveMo: true})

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
