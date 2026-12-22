package smppsandbox

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestPduHeaderBytes(t *testing.T) {
	expectedBytes := []byte{
		0x00, 0x00, 0x00, 0x10,
		0x00, 0x00, 0x00, 0x15,
		0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0xEA,
	}
	actualBytes := headerPDU(ENQUIRE_LINK, STS_OK, 234)
	if !reflect.DeepEqual(expectedBytes, actualBytes) {
		fmt.Printf("expected: [%s]\nactual: [%s]\n\n", hex.EncodeToString(expectedBytes), hex.EncodeToString(actualBytes))
		t.Errorf("PDU header incorrectly encoded")
	}
}

func TestStringBodyPduBytes(t *testing.T) {
	expectedBytes := []byte{
		0x00, 0x00, 0x00, 0x17,
		0x80, 0x00, 0x00, 0x05,
		0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x84,
		0x31, 0x32, 0x33, 0x34, 0x35, 0x36, 0x00,
	}
	actualBytes := stringBodyPDU(DELIVER_SM_RESP, STS_OK, 132, "123456")
	if !reflect.DeepEqual(expectedBytes, actualBytes) {
		fmt.Printf("expected: [%s]\nactual: [%s]\n\n", hex.EncodeToString(expectedBytes), hex.EncodeToString(actualBytes))
		t.Errorf("PDU with string body incorrectly encoded")
	}
}

func TestDeliverSmServiceTypeLength(t *testing.T) {
	pdu := deliverSmPDU("1001", "77012110000", []byte("Test"), CODING_DEFAULT, 1, 0x04, nil)
	// service_type starts right after the 16 octet header and must fit in 6 octets (SMPP 3.4, 5.2.11)
	end := bytes.IndexByte(pdu[16:], 0)
	if end < 0 || end+1 > 6 {
		t.Fatalf("service_type is %d octets, max is 6", end+1)
	}
}

func TestDeliverSmPduBytes(t *testing.T) {
	expectedBytes := []byte{
		0x00, 0x00, 0x00, 0x3e, // command_length
		0x00, 0x00, 0x00, 0x05, // command_id
		0x00, 0x00, 0x00, 0x00, // command_status
		0x00, 0x00, 0x00, 0x66, // sequence_number
		0x00,                                                                               // service_type (empty)
		0x00, 0x00, 0x37, 0x37, 0x30, 0x31, 0x32, 0x31, 0x31, 0x30, 0x30, 0x30, 0x30, 0x00, // source_addr_ton, source_addr_npi, source_addr
		0x00, 0x00, 0x31, 0x30, 0x30, 0x31, 0x00, // dest_addr_ton, dest_addr_npi, destination_addr
		0x40,                   // esm class
		0x00,                   // protocol_id
		0x00,                   // priority_flag
		0x00,                   // schedule_delivery_time
		0x00,                   // validity_period
		0x00,                   // registered_delivery
		0x00,                   // replace_if_present_flag
		0x00,                   // data_coding
		0x00,                   // sm_default_msg_id
		0x04,                   // sm_length
		0x54, 0x65, 0x73, 0x74, // short_message
		0x02, 0x01, 0x00, 0x01, 0x03, // privacy_indicator tlv
		0x12, 0x04, 0x00, 0x01, 0x02, // ms_validity tlv
	}

	source_addr := "77012110000"
	destination_addr := "1001"
	short_message := "Test"
	sequence_number := 102
	privacy_indicator_tlv := TLV{0x0201, 1, []byte{3}}
	ms_validity_tlv := TLV{0x1204, 1, []byte{2}}
	tlv_list := []TLV{privacy_indicator_tlv, ms_validity_tlv}

	actualBytes := deliverSmPDU(source_addr, destination_addr, []byte(short_message), 0, sequence_number, 0x40, tlv_list)
	if !reflect.DeepEqual(expectedBytes, actualBytes) {
		fmt.Printf("expected: [%s]\nactual: [%s]\n\n", hex.EncodeToString(expectedBytes), hex.EncodeToString(actualBytes))
		t.Errorf("PDU with string body incorrectly encoded")
	}
}

func TestNewSeqNumRange(t *testing.T) {
	for range 100000 {
		if n := newSeqNum(); n < 1 || n > 0x7FFFFFFF {
			t.Fatalf("sequence_number out of range: %d", n)
		}
	}
}

// TestListenServeEphemeralPort pins the reason Listen/Serve exist
// alongside Start: a caller that asks for an OS-assigned port ("127.0.0.1:0")
// needs to read back which one it actually got before accepting
// connections on it, which Start (it calls net.Listen internally and
// never returns the listener) has no way to support.
func TestListenServeEphemeralPort(t *testing.T) {
	smsc := NewSmsc(false)
	ln, err := smsc.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer ln.Close()

	addr := ln.Addr().String()
	if addr == "" {
		t.Fatal("expected a non-empty bound address")
	}

	go smsc.Serve(ln)

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}
	defer conn.Close()
}

// TestFailedSubmitsRejectsEveryOtherSubmit pins that FailedSubmits now
// decides based on an internal count of submit_sm PDUs seen, not the
// PDU's own (client-assigned) sequence_number -- a real SMPP client
// library can draw sequence numbers from the same counter for other
// purposes (e.g. the buffer it allocates to receive each response), so
// "every even sequence_number" doesn't reliably mean "every other
// submit_sm" from the client's point of view. Sending with a fixed,
// unrelated sequence_number here (7) still has to alternate
// accept/reject purely based on submit order.
func TestFailedSubmitsRejectsEveryOtherSubmit(t *testing.T) {
	smsc := NewSmsc(true)

	body := []byte{
		0x00,                  // service_type
		0x00, 0x00, '1', 0x00, // source_addr_ton, source_addr_npi, source_addr
		0x00, 0x00, '2', 0x00, // dest_addr_ton, dest_addr_npi, destination_addr
		0x00, 0x00, 0x00, // esm_class, protocol_id, priority_flag
		0x00, // schedule_delivery_time
		0x00, // validity_period
		0x00, // registered_delivery
	}

	var statuses []uint32
	for i := range 4 {
		server, client := net.Pipe()
		done := make(chan struct{})
		go func() {
			handleSmppConnection(smsc, server)
			close(done)
		}()

		client.Write(append(pduHeader(uint32(16+len(body)), SUBMIT_SM, 7), body...))
		client.SetReadDeadline(time.Now().Add(2 * time.Second))
		resp := make([]byte, 16)
		if _, err := io.ReadFull(client, resp); err != nil {
			t.Fatalf("submit %d: no response: %v", i, err)
		}
		statuses = append(statuses, binary.BigEndian.Uint32(resp[8:]))
		client.Close()
		<-done
	}

	for i, status := range statuses {
		wantRejected := (i+1)%2 == 0 // 2nd and 4th submit, 1-indexed
		gotRejected := status == uint32(STS_SYS_ERROR)
		if gotRejected != wantRejected {
			t.Errorf("submit %d: rejected=%v, want %v (status=0x%08x)", i+1, gotRejected, wantRejected, status)
		}
	}
}

func pduHeader(cmdLen, cmdId, seqNum uint32) []byte {
	h := make([]byte, 16)
	binary.BigEndian.PutUint32(h[0:], cmdLen)
	binary.BigEndian.PutUint32(h[4:], cmdId)
	binary.BigEndian.PutUint32(h[12:], seqNum)
	return h
}

func TestShortCommandLengthClosesConnection(t *testing.T) {
	server, client := net.Pipe()
	defer client.Close()
	done := make(chan struct{})
	go func() {
		handleSmppConnection(NewSmsc(false), server)
		close(done)
	}()
	client.Write(pduHeader(8, ENQUIRE_LINK, 1)) // command_length < 16
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("connection was not closed")
	}
}

func TestTruncatedSubmitSmGetsGenericNack(t *testing.T) {
	server, client := net.Pipe()
	defer client.Close()
	go handleSmppConnection(NewSmsc(false), server)
	// all fields up to validity_period, then the PDU ends (registered_delivery missing)
	body := []byte{
		0x00,                  // service_type
		0x00, 0x00, '1', 0x00, // source_addr_ton, source_addr_npi, source_addr
		0x00, 0x00, '2', 0x00, // dest_addr_ton, dest_addr_npi, destination_addr
		0x00, 0x00, 0x00, // esm_class, protocol_id, priority_flag
		0x00, // schedule_delivery_time
		0x00, // validity_period
	}
	client.Write(append(pduHeader(uint32(16+len(body)), SUBMIT_SM, 7), body...))
	client.SetReadDeadline(time.Now().Add(2 * time.Second))
	resp := make([]byte, 16)
	if _, err := io.ReadFull(client, resp); err != nil {
		t.Fatalf("no response: %v", err)
	}
	if id := binary.BigEndian.Uint32(resp[4:]); id != GENERIC_NACK {
		t.Fatalf("expected generic_nack, got command_id 0x%08x", id)
	}
	if seq := binary.BigEndian.Uint32(resp[12:]); seq != 7 {
		t.Fatalf("expected sequence_number 7, got %d", seq)
	}
}

func TestDecodeShortMessage(t *testing.T) {
	if got := decodeShortMessage([]byte("hello"), CODING_DEFAULT); got != "hello" {
		t.Fatalf("default coding: got %q, want %q", got, "hello")
	}
	ucs2 := toUcs2Coding("héllo")
	if got := decodeShortMessage(ucs2, CODING_UCS2); got != "héllo" {
		t.Fatalf("ucs2 coding: got %q, want %q", got, "héllo")
	}
}

// TestSubmitSmCapturedInOutbox pins the "Mailpit for SMS" feature: a
// submit_sm with a short_message and registered_delivery set should show
// up in Smsc.Outbox with its text decoded, and its DLR status should
// move from "pending" to "delivered" once the (fast, test-configured)
// DLRDelay elapses.
func TestSubmitSmCapturedInOutbox(t *testing.T) {
	smsc := NewSmsc(false)
	smsc.DLRDelay = 20 * time.Millisecond

	msgText := []byte("Hola")
	body := []byte{
		0x00,                                 // service_type
		0x00, 0x00, '1', '2', '3', '4', 0x00, // source_addr_ton, npi, source_addr
		0x00, 0x00, '5', '6', '7', '8', 0x00, // dest_addr_ton, npi, destination_addr
		0x00, 0x00, 0x00, // esm_class, protocol_id, priority_flag
		0x00, // schedule_delivery_time
		0x00, // validity_period
		0x01, // registered_delivery
		0x00, // replace_if_present_flag
		0x00, // data_coding (default)
		0x00, // sm_default_msg_id
	}
	body = append(body, byte(len(msgText)))
	body = append(body, msgText...)

	server, client := net.Pipe()
	done := make(chan struct{})
	go func() {
		handleSmppConnection(smsc, server)
		close(done)
	}()
	defer func() {
		client.Close()
		<-done
	}()

	client.Write(append(pduHeader(uint32(16+len(body)), SUBMIT_SM, 1), body...))
	client.SetReadDeadline(time.Now().Add(2 * time.Second))
	resp := make([]byte, 16)
	if _, err := io.ReadFull(client, resp); err != nil {
		t.Fatalf("no submit_sm_resp: %v", err)
	}

	msgs := smsc.Outbox.List()
	if len(msgs) != 1 {
		t.Fatalf("expected 1 outbox message, got %d: %+v", len(msgs), msgs)
	}
	got := msgs[0]
	if got.Source != "1234" || got.Dest != "5678" || got.Text != "Hola" || got.Coding != "default" {
		t.Fatalf("unexpected outbox entry: %+v", got)
	}
	if got.Rejected {
		t.Fatalf("message should not be rejected: %+v", got)
	}
	if !got.DlrRequested || got.DlrStatus != "pending" {
		t.Fatalf("expected dlr_requested=true, dlr_status=pending right after submit: %+v", got)
	}

	// Drain the DLR PDU the server will try to send once DLRDelay elapses,
	// so that write doesn't block forever on this unbuffered net.Pipe.
	go io.Copy(io.Discard, client)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if smsc.Outbox.List()[0].DlrStatus == "delivered" {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("dlr_status never reached 'delivered', got %q", smsc.Outbox.List()[0].DlrStatus)
}

// buildSubmitSmBody assembles a submit_sm PDU body up through sm_length
// + short_message, so tests only need to supply the parts they care
// about; optional TLVs (tested separately) can be appended by the
// caller after this.
func buildSubmitSmBody(esmClass byte, dataCoding byte, shortMessage []byte) []byte {
	body := []byte{
		0x00,                  // service_type
		0x00, 0x00, '1', 0x00, // source_addr_ton, source_addr_npi, source_addr
		0x00, 0x00, '2', 0x00, // dest_addr_ton, dest_addr_npi, destination_addr
		esmClass, 0x00, 0x00, // esm_class, protocol_id, priority_flag
		0x00,       // schedule_delivery_time
		0x00,       // validity_period
		0x00,       // registered_delivery
		0x00,       // replace_if_present_flag
		dataCoding, // data_coding
		0x00,       // sm_default_msg_id
	}
	body = append(body, byte(len(shortMessage)))
	body = append(body, shortMessage...)
	return body
}

// tlvBytes encodes one optional parameter (tag/length/value), as found
// after submit_sm's mandatory fields.
func tlvBytes(tag uint16, value []byte) []byte {
	buf := make([]byte, 4)
	binary.BigEndian.PutUint16(buf[0:], tag)
	binary.BigEndian.PutUint16(buf[2:], uint16(len(value)))
	return append(buf, value...)
}

// TestSubmitSmMessagePayloadTlv pins that a submit_sm with an empty
// short_message but a message_payload TLV ends up in the outbox with
// the TLV's content, not an empty Text -- some SMPP client libraries
// send a long message this way instead of UDH-concatenated parts, and
// the outbox used to silently drop it.
func TestSubmitSmMessagePayloadTlv(t *testing.T) {
	smsc := NewSmsc(false)
	body := buildSubmitSmBody(0x00, CODING_DEFAULT, nil) // sm_length=0, no short_message
	body = append(body, tlvBytes(TLV_MESSAGE_PAYLOAD, []byte("payload text"))...)

	server, client := net.Pipe()
	done := make(chan struct{})
	go func() {
		handleSmppConnection(smsc, server)
		close(done)
	}()
	defer func() {
		client.Close()
		<-done
	}()

	client.Write(append(pduHeader(uint32(16+len(body)), SUBMIT_SM, 1), body...))
	client.SetReadDeadline(time.Now().Add(2 * time.Second))
	resp := make([]byte, 16)
	if _, err := io.ReadFull(client, resp); err != nil {
		t.Fatalf("no submit_sm_resp: %v", err)
	}

	msgs := smsc.Outbox.List()
	if len(msgs) != 1 {
		t.Fatalf("expected 1 outbox message, got %d", len(msgs))
	}
	if got := msgs[0].Text; got != "payload text" {
		t.Fatalf("Text = %q, want %q (from message_payload TLV)", got, "payload text")
	}
}

// TestSubmitSmStripsUdhForConcatenatedParts pins that a concatenated
// submit_sm (esm_class's UDHI bit set) has its leading UDH stripped
// before the outbox text is decoded, instead of showing a few garbled
// header bytes in front of the actual message.
func TestSubmitSmStripsUdhForConcatenatedParts(t *testing.T) {
	smsc := NewSmsc(false)
	udh := []byte{0x05, 0x00, 0x03, 0x2a, 0x02, 0x01} // UDHL=5, concat ref/total/seq
	shortMessage := append(append([]byte{}, udh...), []byte("hello")...)
	body := buildSubmitSmBody(0x40, CODING_DEFAULT, shortMessage) // 0x40 = UDHI flag

	server, client := net.Pipe()
	done := make(chan struct{})
	go func() {
		handleSmppConnection(smsc, server)
		close(done)
	}()
	defer func() {
		client.Close()
		<-done
	}()

	client.Write(append(pduHeader(uint32(16+len(body)), SUBMIT_SM, 1), body...))
	client.SetReadDeadline(time.Now().Add(2 * time.Second))
	resp := make([]byte, 16)
	if _, err := io.ReadFull(client, resp); err != nil {
		t.Fatalf("no submit_sm_resp: %v", err)
	}

	msgs := smsc.Outbox.List()
	if len(msgs) != 1 {
		t.Fatalf("expected 1 outbox message, got %d", len(msgs))
	}
	if got := msgs[0].Text; got != "hello" {
		t.Fatalf("Text = %q, want %q (UDH should have been stripped)", got, "hello")
	}
}

// buildBindBody assembles a minimal bind_transceiver PDU body: just
// enough mandatory fields (system_id, password, system_type,
// interface_version, addr_ton, addr_npi, address_range) for
// handleSmppConnection's lenient bind parsing, which only actually
// reads system_id.
func buildBindBody(systemId string) []byte {
	body := []byte(systemId)
	body = append(body, 0x00)              // system_id terminator
	body = append(body, []byte("pass")...) // password
	body = append(body, 0x00)              // password terminator
	body = append(body, 0x00)              // system_type (empty)
	body = append(body, 0x34, 0x00, 0x00)  // interface_version, addr_ton, addr_npi
	body = append(body, 0x00)              // address_range (empty)
	return body
}

// doBind sends a bind_transceiver for systemId over client and reads back
// its bind_resp, failing the test if it doesn't arrive.
func doBind(t *testing.T, client net.Conn, systemId string) {
	t.Helper()
	body := buildBindBody(systemId)
	client.Write(append(pduHeader(uint32(16+len(body)), BIND_TRANSCEIVER, 1), body...))
	client.SetReadDeadline(time.Now().Add(2 * time.Second))
	bindResp := make([]byte, 16+len("smpp-sandbox")+1)
	if _, err := io.ReadFull(client, bindResp); err != nil {
		t.Fatalf("no bind_resp: %v", err)
	}
}

// TestFailedBindsRejectsEveryOtherBind mirrors
// TestFailedSubmitsRejectsEveryOtherSubmit, for bind requests instead
// of submit_sm: FailedBinds should reject every other bind
// (deterministically, via an internal counter -- same reasoning as
// FailedSubmits) with ESME_RBINDFAIL, so a client under test can
// exercise its own bind-failure/retry handling.
func TestFailedBindsRejectsEveryOtherBind(t *testing.T) {
	smsc := NewSmsc(false)
	smsc.FailedBinds = true

	body := buildBindBody("client")

	var statuses []uint32
	for i := range 4 {
		server, client := net.Pipe()
		done := make(chan struct{})
		go func() {
			handleSmppConnection(smsc, server)
			close(done)
		}()

		client.Write(append(pduHeader(uint32(16+len(body)), BIND_TRANSCEIVER, 1), body...))
		client.SetReadDeadline(time.Now().Add(2 * time.Second))
		resp := make([]byte, 16)
		if _, err := io.ReadFull(client, resp); err != nil {
			t.Fatalf("bind %d: no response: %v", i, err)
		}
		statuses = append(statuses, binary.BigEndian.Uint32(resp[8:]))
		client.Close()
		<-done
	}

	for i, status := range statuses {
		wantRejected := (i+1)%2 == 0 // 2nd and 4th bind, 1-indexed
		gotRejected := status == uint32(STS_BINDFAIL)
		if gotRejected != wantRejected {
			t.Errorf("bind %d: rejected=%v, want %v (status=0x%08x)", i+1, gotRejected, wantRejected, status)
		}
	}
}

// TestKeepaliveSendsEnquireLink pins that a bound session gets an
// SMSC-initiated enquire_link once EnquireLinkInterval elapses, and
// that replying with enquire_link_resp doesn't confuse the connection
// (no bogus generic_nack, and it keeps answering normally afterwards).
func TestKeepaliveSendsEnquireLink(t *testing.T) {
	smsc := NewSmsc(false)
	smsc.EnquireLinkInterval = 20 * time.Millisecond

	server, client := net.Pipe()
	done := make(chan struct{})
	go func() {
		handleSmppConnection(smsc, server)
		close(done)
	}()
	defer func() {
		client.Close()
		<-done
	}()

	doBind(t, client, "client")

	// The next PDU, unprompted, should be the SMSC's own keepalive.
	client.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	keepalive := make([]byte, 16)
	if _, err := io.ReadFull(client, keepalive); err != nil {
		t.Fatalf("no keepalive enquire_link received: %v", err)
	}
	if cmdId := binary.BigEndian.Uint32(keepalive[4:]); cmdId != ENQUIRE_LINK {
		t.Fatalf("expected ENQUIRE_LINK, got command_id 0x%08x", cmdId)
	}
	keepaliveSeq := binary.BigEndian.Uint32(keepalive[12:])

	// Reply with enquire_link_resp, as a real client would.
	client.Write(pduHeader(16, ENQUIRE_LINK_RESP, keepaliveSeq))

	// The connection should still work normally afterwards: a real
	// enquire_link from the client gets a real enquire_link_resp, not
	// whatever confusion handling our own enquire_link_resp might cause.
	client.Write(pduHeader(16, ENQUIRE_LINK, 99))
	client.SetReadDeadline(time.Now().Add(2 * time.Second))
	resp := make([]byte, 16)
	if _, err := io.ReadFull(client, resp); err != nil {
		t.Fatalf("no enquire_link_resp after replying to keepalive: %v", err)
	}
	if cmdId := binary.BigEndian.Uint32(resp[4:]); cmdId != ENQUIRE_LINK_RESP {
		t.Fatalf("expected ENQUIRE_LINK_RESP, got command_id 0x%08x", cmdId)
	}
	if seq := binary.BigEndian.Uint32(resp[12:]); seq != 99 {
		t.Fatalf("expected sequence_number 99, got %d", seq)
	}
}

// buildDataSmBody assembles a data_sm PDU body up through data_coding
// -- data_sm has no short_message/sm_length fields at all, unlike
// submit_sm; its content (if any) only ever travels via a
// message_payload TLV, which the caller appends separately.
func buildDataSmBody(esmClass, registeredDelivery, dataCoding byte) []byte {
	return []byte{
		0x00,                  // service_type
		0x00, 0x00, '1', 0x00, // source_addr_ton, source_addr_npi, source_addr
		0x00, 0x00, '2', 0x00, // dest_addr_ton, dest_addr_npi, destination_addr
		esmClass, registeredDelivery, dataCoding,
	}
}

// TestDataSmWithMessagePayload pins that data_sm is handled through the
// same submission path as submit_sm (acceptOrRejectSubmission): its
// message_payload TLV content shows up in the outbox, and a requested
// delivery receipt still arrives, exactly as for submit_sm.
func TestDataSmWithMessagePayload(t *testing.T) {
	smsc := NewSmsc(false)
	smsc.DLRDelay = 20 * time.Millisecond

	body := buildDataSmBody(0x00, 0x01, CODING_DEFAULT) // registered_delivery=1
	body = append(body, tlvBytes(TLV_MESSAGE_PAYLOAD, []byte("data_sm payload"))...)

	server, client := net.Pipe()
	done := make(chan struct{})
	go func() {
		handleSmppConnection(smsc, server)
		close(done)
	}()
	defer func() {
		client.Close()
		<-done
	}()

	client.Write(append(pduHeader(uint32(16+len(body)), DATA_SM, 1), body...))
	client.SetReadDeadline(time.Now().Add(2 * time.Second))
	resp := make([]byte, 16)
	if _, err := io.ReadFull(client, resp); err != nil {
		t.Fatalf("no data_sm_resp: %v", err)
	}
	if cmdId := binary.BigEndian.Uint32(resp[4:]); cmdId != DATA_SM_RESP {
		t.Fatalf("expected DATA_SM_RESP, got command_id 0x%08x", cmdId)
	}
	if status := binary.BigEndian.Uint32(resp[8:]); status != uint32(STS_OK) {
		t.Fatalf("expected STS_OK, got 0x%08x", status)
	}

	msgs := smsc.Outbox.List()
	if len(msgs) != 1 {
		t.Fatalf("expected 1 outbox message, got %d", len(msgs))
	}
	got := msgs[0]
	if got.Text != "data_sm payload" || got.Source != "1" || got.Dest != "2" {
		t.Fatalf("unexpected outbox entry: %+v", got)
	}
	if !got.DlrRequested || got.DlrStatus != "pending" {
		t.Fatalf("expected dlr_requested=true, dlr_status=pending right after data_sm: %+v", got)
	}

	go io.Copy(io.Discard, client) // drain the DLR PDU so its write doesn't block
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if smsc.Outbox.List()[0].DlrStatus == "delivered" {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("dlr_status never reached 'delivered', got %q", smsc.Outbox.List()[0].DlrStatus)
}

// TestResetClearsStateAndDisconnectsSessions pins the behavior a caller
// reusing one long-lived Smsc across many test cases (e.g. one
// Testcontainers container) relies on: after Reset, the outbox is
// empty, no session is still considered bound, and the
// FailedSubmits/FailedBinds parity counters start over from the
// beginning -- not wherever they happened to be when Reset was called.
func TestResetClearsStateAndDisconnectsSessions(t *testing.T) {
	smsc := NewSmsc(true) // FailedSubmits: accept, reject, accept, reject, ...

	bindAndSubmitStatus := func(seq uint32) uint32 {
		server, client := net.Pipe()
		done := make(chan struct{})
		go func() {
			handleSmppConnection(smsc, server)
			close(done)
		}()
		defer func() {
			client.Close()
			<-done
		}()

		doBind(t, client, "resetclient")

		body := buildSubmitSmBody(0x00, CODING_DEFAULT, []byte("hi"))
		client.Write(append(pduHeader(uint32(16+len(body)), SUBMIT_SM, seq), body...))
		resp := make([]byte, 16)
		if _, err := io.ReadFull(client, resp); err != nil {
			t.Fatalf("no submit_sm_resp: %v", err)
		}
		return binary.BigEndian.Uint32(resp[8:])
	}

	if status := bindAndSubmitStatus(1); status != uint32(STS_OK) {
		t.Fatalf("submit 1: expected STS_OK, got 0x%08x", status)
	}
	if status := bindAndSubmitStatus(2); status != uint32(STS_SYS_ERROR) {
		t.Fatalf("submit 2: expected rejected before reset, got 0x%08x", status)
	}
	if len(smsc.Outbox.List()) != 2 {
		t.Fatalf("expected 2 outbox messages before reset, got %d", len(smsc.Outbox.List()))
	}

	// A session bound at the point Reset runs should be disconnected.
	server, client := net.Pipe()
	done := make(chan struct{})
	go func() {
		handleSmppConnection(smsc, server)
		close(done)
	}()
	doBind(t, client, "stillbound")
	if ids := smsc.BoundSystemIds(); len(ids) != 1 {
		t.Fatalf("expected 1 bound session before reset, got %v", ids)
	}

	smsc.Reset()

	if msgs := smsc.Outbox.List(); len(msgs) != 0 {
		t.Fatalf("expected empty outbox after reset, got %d messages", len(msgs))
	}
	if ids := smsc.BoundSystemIds(); len(ids) != 0 {
		t.Fatalf("expected no bound sessions after reset, got %v", ids)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("session's connection handler did not exit after Reset closed it")
	}
	client.Close()

	// The parity counter should start over: the very next submit (on a
	// fresh session) should be accepted again, not continue as if it
	// were the 3rd submit overall.
	if status := bindAndSubmitStatus(1); status != uint32(STS_OK) {
		t.Fatalf("submit after reset: expected STS_OK (counter should restart), got 0x%08x", status)
	}
}

// TestSilentSubmitsNeverResponds pins that SilentSubmits, like
// FailedSubmits, alternates based on an internal submit count: every
// other submit_sm gets no response at all (simulating an SMSC that
// accepted the bind but hangs on this one request), while the others get
// a normal submit_sm_resp.
func TestSilentSubmitsNeverResponds(t *testing.T) {
	smsc := NewSmsc(false)
	smsc.SilentSubmits = true

	body := buildSubmitSmBody(0x00, CODING_DEFAULT, []byte("hi"))

	for i := 1; i <= 4; i++ {
		server, client := net.Pipe()
		done := make(chan struct{})
		go func() {
			handleSmppConnection(smsc, server)
			close(done)
		}()

		client.Write(append(pduHeader(uint32(16+len(body)), SUBMIT_SM, 7), body...))

		wantSilent := i%2 == 0
		client.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		resp := make([]byte, 16)
		_, err := io.ReadFull(client, resp)
		if wantSilent && err == nil {
			t.Errorf("submit %d: expected no response (silent), got one", i)
		}
		if !wantSilent && err != nil {
			t.Errorf("submit %d: expected a normal submit_sm_resp, got error: %v", i, err)
		}

		client.Close()
		<-done
	}
}

// TestFailedSubmitStatusIsConfigurable pins that a rejected submit_sm
// responds with Smsc.FailedSubmitStatus instead of the hardcoded
// STS_SYS_ERROR this Smsc used before that field existed.
func TestFailedSubmitStatusIsConfigurable(t *testing.T) {
	smsc := NewSmsc(true)
	smsc.FailedSubmitStatus = STS_INV_BIND_STS

	body := buildSubmitSmBody(0x00, CODING_DEFAULT, []byte("hi"))

	var statuses []uint32
	for i := range 4 {
		server, client := net.Pipe()
		done := make(chan struct{})
		go func() {
			handleSmppConnection(smsc, server)
			close(done)
		}()

		client.Write(append(pduHeader(uint32(16+len(body)), SUBMIT_SM, 7), body...))
		client.SetReadDeadline(time.Now().Add(2 * time.Second))
		resp := make([]byte, 16)
		if _, err := io.ReadFull(client, resp); err != nil {
			t.Fatalf("submit %d: no response: %v", i, err)
		}
		statuses = append(statuses, binary.BigEndian.Uint32(resp[8:]))
		client.Close()
		<-done
	}

	for i, status := range statuses {
		wantRejected := (i+1)%2 == 0 // 2nd and 4th submit, 1-indexed
		gotRejected := status == uint32(STS_INV_BIND_STS)
		if gotRejected != wantRejected {
			t.Errorf("submit %d: rejected=%v, want %v (status=0x%08x)", i+1, gotRejected, wantRejected, status)
		}
		if !gotRejected && status != uint32(STS_OK) {
			t.Errorf("submit %d: expected STS_OK, got 0x%08x", i+1, status)
		}
	}
}

// TestDLRStatusIndependentOfFailedSubmits pins that Smsc.DLRStatus
// decides a DLR's outcome independently of FailedSubmits -- a submit can
// be accepted (FailedSubmits is false here) and still produce a DLR
// reporting EXPIRED, not just the DELIVRD/UNDELIV binary this Smsc had
// before DLRStatus existed.
func TestDLRStatusIndependentOfFailedSubmits(t *testing.T) {
	smsc := NewSmsc(false)
	smsc.DLRDelay = 20 * time.Millisecond
	smsc.DLRStatus = "EXPIRED"

	body := []byte{
		0x00,                  // service_type
		0x00, 0x00, '1', 0x00, // source_addr_ton, npi, source_addr
		0x00, 0x00, '2', 0x00, // dest_addr_ton, npi, destination_addr
		0x00, 0x00, 0x00, // esm_class, protocol_id, priority_flag
		0x00, // schedule_delivery_time
		0x00, // validity_period
		0x01, // registered_delivery
		0x00, // replace_if_present_flag
		0x00, // data_coding (default)
		0x00, // sm_default_msg_id
		0x00, // sm_length (empty short_message)
	}

	server, client := net.Pipe()
	done := make(chan struct{})
	go func() {
		handleSmppConnection(smsc, server)
		close(done)
	}()
	defer func() {
		client.Close()
		<-done
	}()

	client.Write(append(pduHeader(uint32(16+len(body)), SUBMIT_SM, 1), body...))
	client.SetReadDeadline(time.Now().Add(2 * time.Second))
	respHeader := make([]byte, 16)
	if _, err := io.ReadFull(client, respHeader); err != nil {
		t.Fatalf("no submit_sm_resp: %v", err)
	}
	if status := binary.BigEndian.Uint32(respHeader[8:]); status != uint32(STS_OK) {
		t.Fatalf("expected submit to be accepted, got status 0x%08x", status)
	}
	// submit_sm_resp's body carries the message_id string, not just a
	// 16-byte header -- drain it so it doesn't pollute the DLR read below.
	respRest := make([]byte, binary.BigEndian.Uint32(respHeader[0:])-16)
	if _, err := io.ReadFull(client, respRest); err != nil {
		t.Fatalf("no submit_sm_resp body: %v", err)
	}

	// Read the DLR PDU off the pipe and check its stat: text directly,
	// instead of only trusting the outbox's own mapped string.
	dlrHeader := make([]byte, 16)
	client.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(client, dlrHeader); err != nil {
		t.Fatalf("no delivery receipt header: %v", err)
	}
	cmdLen := binary.BigEndian.Uint32(dlrHeader[0:])
	rest := make([]byte, cmdLen-16)
	if _, err := io.ReadFull(client, rest); err != nil {
		t.Fatalf("no delivery receipt body: %v", err)
	}
	if !strings.Contains(string(rest), "stat:EXPIRED") {
		t.Fatalf("expected delivery receipt to contain stat:EXPIRED, got %q", rest)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got := smsc.Outbox.List()[0].DlrStatus; got == "expired" {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("dlr_status never reached 'expired', got %q", smsc.Outbox.List()[0].DlrStatus)
}
