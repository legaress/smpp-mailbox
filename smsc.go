// Package smppsandbox implements Smsc, a lightweight SMPP 3.4 SMSC
// (SMS center) simulator for testing SMPP clients without a real
// carrier connection.
//
// Embed it directly in a Go test:
//
//	smsc := smppsandbox.NewSmsc(false)
//	ln, err := smsc.Listen("127.0.0.1:0") // an OS-assigned ephemeral port
//	if err != nil {
//		t.Fatal(err)
//	}
//	defer ln.Close()
//	go smsc.Serve(ln)
//
//	// point your SMPP client at ln.Addr().String(), then either:
//	msgs := smsc.Outbox.List()                            // inspect what it submit_sm'd
//	err = smsc.SendMoMessage(sender, dest, text, systemId) // or simulate an inbound MO
//
// This package only implements a small subset of SMPP 3.4 -- see the
// module's README for exactly which PDUs and limitations -- and it
// does no PDU validation, so it's meant for test/dev use, not as a
// hardened SMPP gateway. cmd/smpp-sandbox builds it into a standalone
// binary (with a web UI) for non-Go use instead; see that module's
// README for a Testcontainers example of driving the published Docker
// image from a non-Go test suite.
package smppsandbox

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"log/slog"
	"math"
	"math/rand"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// command id
const (
	GENERIC_NACK      = 0x80000000
	BIND_RECEIVER     = 0x00000001
	BIND_TRANSMITTER  = 0x00000002
	BIND_TRANSCEIVER  = 0x00000009
	SUBMIT_SM         = 0x00000004
	SUBMIT_SM_RESP    = 0x80000004
	DELIVER_SM        = 0x00000005
	DELIVER_SM_RESP   = 0x80000005
	UNBIND            = 0x00000006
	UNBIND_RESP       = 0x80000006
	ENQUIRE_LINK      = 0x00000015
	ENQUIRE_LINK_RESP = 0x80000015
)

// command status

const (
	STS_OK            = 0x00000000
	STS_INV_CMD_LEN   = 0x00000002
	STS_INVALID_CMD   = 0x00000003
	STS_INV_BIND_STS  = 0x00000004
	STS_ALREADY_BOUND = 0x00000005
	STS_SYS_ERROR     = 0x00000008
)

// data coding

const (
	CODING_DEFAULT = 0x00
	CODING_UCS2    = 0x08
)

// optional parameters

const (
	TLV_RECEIPTED_MSG_ID = 0x001E
	TLV_MESSAGE_STATE    = 0x0427
)

// Session is one bound SMPP connection, tracked in Smsc.Sessions keyed
// by a random per-connection id. ReceiveMo is true for
// bind_receiver/bind_transceiver sessions -- the only ones
// SendMoMessage can deliver a deliver_sm to.
type Session struct {
	SystemID  string
	Conn      net.Conn
	ReceiveMo bool
}

// TLV is an SMPP optional parameter (tag-length-value), as used in e.g.
// a delivery receipt's receipted_message_id/message_state.
type TLV struct {
	Tag   int
	Len   int
	Value []byte
}

type Smsc struct {
	Sessions      sync.Map
	FailedSubmits bool

	// Outbox captures every submit_sm this Smsc has handled, for the web
	// UI's "sent messages" view (and /api/messages for scripted tests) --
	// the SMPP client's point of view is otherwise invisible once an SMSC
	// accepts a submit, same gap Mailpit fills for outgoing SMTP mail.
	Outbox *Outbox

	// DLRDelay is how long to wait before sending a requested delivery
	// receipt. Zero means the default (2 seconds, same as before this
	// field existed) -- a caller embedding Smsc in a fast-running test
	// can set this lower so the DLR goroutine doesn't outlive the test
	// and log a write error against an already-closed connection.
	DLRDelay time.Duration

	// submitCount is an internal, monotonically increasing counter of
	// submit_sm PDUs this Smsc has seen, used by FailedSubmits instead of
	// the incoming PDU's own sequence_number (see FailedSubmits' doc
	// comment for why).
	submitCount atomic.Int32
}

// NewSmsc creates an Smsc ready for Listen+Serve (or Start). Embed it
// directly in a Go test to drive an SMPP client against a real,
// ephemeral-port server without a separate process -- see Listen's doc
// comment for the ephemeral-port pattern, and SendMoMessage to simulate
// an inbound message to a bound session. failedSubmits sets
// Smsc.FailedSubmits.
func NewSmsc(failedSubmits bool) *Smsc {
	return &Smsc{Sessions: sync.Map{}, FailedSubmits: failedSubmits, DLRDelay: 2 * time.Second, Outbox: NewOutbox()}
}

// Listen opens addr (e.g. ":2775", or "127.0.0.1:0" for an OS-assigned
// ephemeral port) for Serve. Split out of Start so a caller that needs to
// know which port actually got bound -- a test asking for an ephemeral
// one, say -- can read it back from the returned net.Listener's Addr()
// before calling Serve.
func (smsc *Smsc) Listen(addr string) (net.Listener, error) {
	return net.Listen("tcp", addr)
}

// Serve accepts connections on ln, one goroutine per connection, until
// Accept fails (typically because the caller closed ln).
func (smsc *Smsc) Serve(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go handleSmppConnection(smsc, conn)
	}
}

// Start is the original entrypoint: binds port itself and serves until ln
// is closed or the process exits. wg.Done() is called on return. Kept for
// backward compatibility; Listen+Serve is preferred when the caller needs
// to control or inspect the listener (see Listen's doc comment).
func (smsc *Smsc) Start(port int, wg *sync.WaitGroup) {
	defer wg.Done()

	ln, err := smsc.Listen(fmt.Sprint(":", port))
	if err != nil {
		slog.Error("failed to bind SMPP port", "port", port, "error", err)
		panic(err)
	}
	defer ln.Close()

	slog.Info("SMPP server listening", "port", port)
	smsc.Serve(ln)
}

// BoundSystemIds returns the system_id of every currently bound SMPP
// session (nil if none), in no particular order. Each one is a valid
// systemId argument to SendMoMessage.
func (smsc *Smsc) BoundSystemIds() []string {
	var systemIds []string
	smsc.Sessions.Range(func(key, value any) bool {
		sess := value.(Session)
		systemId := sess.SystemID
		systemIds = append(systemIds, systemId)
		return true
	})
	return systemIds
}

// SendMoMessage simulates a handset sending an SMS: it delivers message
// (as one or more deliver_sm PDUs, split and UCS2-encoded if it's too
// long for a single PDU) to the session bound as systemId, from sender
// to recipient. Returns an error if no such session is bound, or if
// it's bound as bind_transmitter (ReceiveMo false, so it can't receive
// anything). Use BoundSystemIds to find a valid systemId.
func (smsc *Smsc) SendMoMessage(sender, recipient, message, systemId string) error {
	var session *Session = nil
	smsc.Sessions.Range(func(key, value any) bool {
		sess := value.(Session)
		if systemId == sess.SystemID {
			session = &sess
			return false
		}
		return true
	})

	if session == nil {
		slog.Warn("cannot send MO message: no bound session found", "system_id", systemId)
		return fmt.Errorf("No session found for systemId: [%s]", systemId)
	}

	if !session.ReceiveMo {
		slog.Warn("cannot send MO message: session cannot receive MO", "system_id", systemId)
		return fmt.Errorf("Only RECEIVER and TRANSCEIVER sessions could receive MO messages")
	}

	udhParts := toUdhParts(toUcs2Coding(message))
	esmClass := byte(0x00)
	if len(udhParts) > 1 {
		esmClass = 0x40
	}
	var tlvs []TLV
	for i := range udhParts {
		pdu := deliverSmPDU(sender, recipient, udhParts[i], CODING_UCS2, newSeqNum(), esmClass, tlvs)
		if _, err := session.Conn.Write(pdu); err != nil {
			slog.Warn("cannot send MO message: network error", "system_id", systemId, "error", err)
			return fmt.Errorf("Cannot send MO message. Network error")
		}
	}
	slog.Info("MO message sent", "system_id", systemId, "sender", sender, "recipient", recipient)
	return nil
}

// how to convert ints to and from bytes https://golang.org/pkg/encoding/binary/

// logConnClosed logs a connection ending: an EOF is just the client
// disconnecting (routine), anything else is a protocol/network error
// worth a louder level.
func logConnClosed(systemId string, err error) {
	if err == io.EOF {
		slog.Info("client disconnected", "system_id", systemId)
		return
	}
	slog.Warn("closing connection: read error", "system_id", systemId, "error", err)
}

func handleSmppConnection(smsc *Smsc, conn net.Conn) {
	sessionId := rand.Int()
	systemId := "anonymous"
	bound := false
	receiver := false

	defer smsc.Sessions.Delete(sessionId)
	defer conn.Close()

	for {
		// read PDU header
		pduHeadBuf := make([]byte, 16)
		if _, err := io.ReadFull(conn, pduHeadBuf); err != nil {
			logConnClosed(systemId, err)
			return
		}
		cmdLen := binary.BigEndian.Uint32(pduHeadBuf[0:])
		cmdId := binary.BigEndian.Uint32(pduHeadBuf[4:])
		if cmdLen < 16 || cmdLen > maxCommandLength {
			// cmdLen-16 below would underflow (uint32) and panic, killing every session
			slog.Warn("invalid command_length, closing connection", "command_length", cmdLen, "system_id", systemId)
			return
		}
		// cmdSts := binary.BigEndian.Uint32(pduHeadBuf[8:])
		seqNum := binary.BigEndian.Uint32(pduHeadBuf[12:])

		var respBytes []byte

		switch cmdId {
		case BIND_RECEIVER, BIND_TRANSMITTER, BIND_TRANSCEIVER: // bind requests
			{
				pduBody := make([]byte, cmdLen-16)
				if _, err := io.ReadFull(conn, pduBody); err != nil {
					logConnClosed(systemId, err)
					return
				}

				// find first null terminator
				sysIdBytes, _, found := bytes.Cut(pduBody, []byte{0})
				if !found {
					slog.Warn("invalid pdu_body: cannot find system_id, closing connection")
					return
				}
				systemId = string(sysIdBytes)
				slog.Info("bind request", "system_id", systemId)

				respCmdId := 2147483648 + cmdId // hack to calc resp cmd id

				if bound {
					respBytes = headerPDU(respCmdId, STS_ALREADY_BOUND, seqNum)
					slog.Warn("already has a bound session", "system_id", systemId)
				} else {
					receiveMo := cmdId == BIND_RECEIVER || cmdId == BIND_TRANSCEIVER
					smsc.Sessions.Store(sessionId, Session{systemId, conn, receiveMo})
					respBytes = stringBodyPDU(respCmdId, STS_OK, seqNum, "smpp-sandbox")
					bound = true
					receiver = cmdId == BIND_RECEIVER
				}
			}
		case UNBIND: // unbind request
			{
				slog.Info("unbind request", "system_id", systemId)
				respBytes = headerPDU(UNBIND_RESP, STS_OK, seqNum)
				bound = false
				systemId = "anonymous"
			}
		case ENQUIRE_LINK: // enquire_link
			{
				slog.Debug("enquire_link", "system_id", systemId)
				respBytes = headerPDU(ENQUIRE_LINK_RESP, STS_OK, seqNum)
			}
		case SUBMIT_SM: // submit_sm
			{
				pduBody := make([]byte, cmdLen-16)
				if _, err := io.ReadFull(conn, pduBody); err != nil {
					slog.Warn("error reading submit_sm body, closing connection", "system_id", systemId, "error", err)
					return
				}
				slog.Info("submit_sm", "system_id", systemId)

				if receiver {
					respBytes = headerPDU(SUBMIT_SM_RESP, STS_INV_BIND_STS, seqNum)
					slog.Warn("submit_sm rejected: RECEIVER sessions cannot send requests", "system_id", systemId)
					break
				}

				idxCounter := 0
				nullTerm := byte(0)

				srvTypeEndIdx := bytes.IndexByte(pduBody, nullTerm)
				if srvTypeEndIdx == -1 {
					respBytes = headerPDU(GENERIC_NACK, STS_INVALID_CMD, seqNum)
					break
				}
				idxCounter = idxCounter + srvTypeEndIdx
				idxCounter = idxCounter + 3 // skip src ton and npi
				if idxCounter >= len(pduBody) {
					respBytes = headerPDU(GENERIC_NACK, STS_INV_CMD_LEN, seqNum)
					break
				}

				srcAddrEndIdx := bytes.IndexByte(pduBody[idxCounter:], nullTerm)
				if srcAddrEndIdx == -1 {
					respBytes = headerPDU(GENERIC_NACK, STS_INVALID_CMD, seqNum)
					break
				}
				srcAddr := string(pduBody[idxCounter : idxCounter+srcAddrEndIdx])
				idxCounter = idxCounter + srcAddrEndIdx
				idxCounter = idxCounter + 3 // skip dest ton and npi
				if idxCounter >= len(pduBody) {
					respBytes = headerPDU(GENERIC_NACK, STS_INV_CMD_LEN, seqNum)
					break
				}

				destAddrEndIdx := bytes.IndexByte(pduBody[idxCounter:], nullTerm)
				if destAddrEndIdx == -1 {
					respBytes = headerPDU(GENERIC_NACK, STS_INVALID_CMD, seqNum)
					break
				}
				destAddr := string(pduBody[idxCounter : idxCounter+destAddrEndIdx])
				idxCounter = idxCounter + destAddrEndIdx
				idxCounter = idxCounter + 4 // skip esm_class, protocol_id, priority_flag
				if idxCounter >= len(pduBody) {
					respBytes = headerPDU(GENERIC_NACK, STS_INV_CMD_LEN, seqNum)
					break
				}

				schedEndIdx := bytes.IndexByte(pduBody[idxCounter:], nullTerm)
				if schedEndIdx == -1 {
					respBytes = headerPDU(GENERIC_NACK, STS_INVALID_CMD, seqNum)
					break
				}
				idxCounter = idxCounter + schedEndIdx
				idxCounter = idxCounter + 1 // next is validity period
				if idxCounter >= len(pduBody) {
					respBytes = headerPDU(GENERIC_NACK, STS_INV_CMD_LEN, seqNum)
					break
				}

				validityEndIdx := bytes.IndexByte(pduBody[idxCounter:], nullTerm)
				if validityEndIdx == -1 {
					respBytes = headerPDU(GENERIC_NACK, STS_INVALID_CMD, seqNum)
					break
				}
				idxCounter = idxCounter + validityEndIdx
				if idxCounter+1 >= len(pduBody) {
					respBytes = headerPDU(GENERIC_NACK, STS_INV_CMD_LEN, seqNum)
					break
				}
				registeredDlr := pduBody[idxCounter+1] // registered_delivery is next field after the validity_period

				// Fields after registered_delivery: replace_if_present_flag
				// (1), data_coding (1), sm_default_msg_id (1), sm_length
				// (1), short_message (sm_length bytes). Parsed leniently
				// (just for the outbox display below) -- a missing or
				// truncated short_message isn't a protocol error worth
				// NACKing over, it just means an empty Text in the outbox.
				var msgText, msgCoding string
				smLengthIdx := idxCounter + 5
				if smLengthIdx < len(pduBody) {
					dataCoding := pduBody[idxCounter+3]
					smLen := int(pduBody[smLengthIdx])
					smStart := smLengthIdx + 1
					if smStart+smLen <= len(pduBody) {
						msgText = decodeShortMessage(pduBody[smStart:smStart+smLen], dataCoding)
					}
					msgCoding = codingLabel(dataCoding)
				}

				// prepare submit_sm_resp
				msgId := strconv.Itoa(rand.Int())

				// rejectThis is based on an internal count of submit_sm
				// PDUs this Smsc has seen, not the incoming PDU's own
				// sequence_number: a client's sequence_number isn't
				// necessarily "one more per submit_sm" -- some SMPP
				// client libraries draw from the same counter for other
				// PDUs too (e.g. the buffer allocated to receive each
				// response), so "every even sequence_number" can end up
				// never true (or always true) for a given client/session,
				// independently of how many times it actually called
				// submit_sm. Counting submits ourselves is deterministic
				// regardless of what the client does with its own
				// sequence numbers.
				submitN := smsc.submitCount.Add(1)
				rejectThis := smsc.FailedSubmits && submitN%2 == 0

				outboxMsg := &SentMessage{
					ID:           msgId,
					Time:         time.Now(),
					SystemID:     systemId,
					Source:       srcAddr,
					Dest:         destAddr,
					Text:         msgText,
					Coding:       msgCoding,
					Rejected:     rejectThis,
					DlrRequested: registeredDlr != 0,
				}
				if !rejectThis && registeredDlr != 0 {
					outboxMsg.DlrStatus = "pending"
				}
				smsc.Outbox.Add(outboxMsg)

				if rejectThis {
					// return error response
					respBytes = headerPDU(SUBMIT_SM_RESP, STS_SYS_ERROR, seqNum)
				} else {
					respBytes = stringBodyPDU(SUBMIT_SM_RESP, STS_OK, seqNum, msgId)
					// send DLR if necessary
					if registeredDlr != 0 {
						dlrDelay := smsc.DLRDelay
						if dlrDelay <= 0 {
							dlrDelay = 2 * time.Second
						}
						go func() {
							time.Sleep(dlrDelay)
							now := time.Now()
							dlr := deliveryReceiptPDU(destAddr, srcAddr, msgId, now, now, smsc.FailedSubmits)
							dlrStatus := "delivered"
							if smsc.FailedSubmits {
								dlrStatus = "undeliverable"
							}
							smsc.Outbox.UpdateDLR(msgId, dlrStatus, now)
							if _, err := conn.Write(dlr); err != nil {
								slog.Warn("error sending delivery receipt", "system_id", systemId, "error", err)
								return
							} else {
								slog.Info("delivery receipt sent", "message_id", msgId, "system_id", systemId, "status", dlrStatus)
							}
						}()
					}
				}
			}
		case DELIVER_SM_RESP: // deliver_sm_resp
			{
				if cmdLen > 16 {
					buf := make([]byte, cmdLen-16)
					if _, err := io.ReadFull(conn, buf); err != nil {
						slog.Warn("error reading deliver_sm_resp, closing connection", "system_id", systemId, "error", err)
						return
					}
				}
				slog.Debug("deliver_sm_resp", "system_id", systemId)
			}
		default:
			{
				if cmdLen > 16 {
					buf := make([]byte, cmdLen-16)
					if _, err := io.ReadFull(conn, buf); err != nil {
						slog.Warn("error reading pdu, closing connection", "system_id", systemId, "error", err)
						return
					}
				}
				slog.Warn("unsupported pdu", "command_id", cmdId, "system_id", systemId)
				// generic nack packet with status "Invalid Command ID"
				respBytes = headerPDU(GENERIC_NACK, STS_INVALID_CMD, seqNum)
			}
		}

		if _, err := conn.Write(respBytes); err != nil {
			slog.Warn("error sending response, closing connection", "system_id", systemId, "error", err)
			return
		}
	}
}

// maxCommandLength is an upper bound for command_length of incoming PDUs
// (a submit_sm with a 64K message_payload fits well below it).
const maxCommandLength = 1 << 17

// newSeqNum returns a sequence_number for PDUs initiated by the SMSC.
// SMPP 3.4 allows 0x00000001 - 0x7FFFFFFF; rand.Int() truncated to
// uint32 could fall outside this range.
func newSeqNum() int {
	return rand.Intn(0x7FFFFFFF) + 1
}

func headerPDU(cmdId, cmdSts, seqNum uint32) []byte {
	buf := make([]byte, 16)
	binary.BigEndian.PutUint32(buf[0:], 16)
	binary.BigEndian.PutUint32(buf[4:], cmdId)
	binary.BigEndian.PutUint32(buf[8:], cmdSts)
	binary.BigEndian.PutUint32(buf[12:], seqNum)
	return buf
}

func stringBodyPDU(cmdId, cmdSts, seqNum uint32, body string) []byte {
	cmdLen := 16 + len(body) + 1 // 16 for header + body length with null terminator
	buf := make([]byte, 16)
	binary.BigEndian.PutUint32(buf[0:], uint32(cmdLen))
	binary.BigEndian.PutUint32(buf[4:], cmdId)
	binary.BigEndian.PutUint32(buf[8:], cmdSts)
	binary.BigEndian.PutUint32(buf[12:], seqNum)
	buf = append(buf, body...)
	buf = append(buf, "\x00"...)
	return buf
}

const DLR_RECEIPT_FORMAT = "id:%s sub:001 dlvrd:001 submit date:%s done date:%s stat:DELIVRD err:000 Text:..."
const DLR_RECEIPT_FORMAT_FAILED = "id:%s sub:001 dlvrd:000 submit date:%s done date:%s stat:UNDELIV err:069 Text:..."

func deliveryReceiptPDU(src, dst, msgId string, submitDate, doneDate time.Time, failedDeliv bool) []byte {
	sbtDateFrmt := submitDate.Format("0601021504")
	doneDateFrmt := doneDate.Format("0601021504")
	dlrFmt := DLR_RECEIPT_FORMAT
	msgState := []byte{2}
	if failedDeliv {
		dlrFmt = DLR_RECEIPT_FORMAT_FAILED
		msgState = []byte{5}
	}
	deliveryReceipt := fmt.Sprintf(dlrFmt, msgId, sbtDateFrmt, doneDateFrmt)
	var tlvs []TLV

	// receipted_msg_id TLV
	var rcptMsgIdBuf bytes.Buffer
	rcptMsgIdBuf.WriteString(msgId)
	rcptMsgIdBuf.WriteByte(0) // null terminator
	receiptMsgId := TLV{TLV_RECEIPTED_MSG_ID, rcptMsgIdBuf.Len(), rcptMsgIdBuf.Bytes()}
	tlvs = append(tlvs, receiptMsgId)

	// message_state TLV
	msgStateTlv := TLV{TLV_MESSAGE_STATE, 1, msgState}
	tlvs = append(tlvs, msgStateTlv)

	return deliverSmPDU(src, dst, []byte(deliveryReceipt), CODING_DEFAULT, newSeqNum(), 0x04, tlvs)
}

func deliverSmPDU(sender, recipient string, shortMessage []byte, coding byte, seqNum int, esmClass byte, tlvs []TLV) []byte {
	// header without cmd_len
	header := make([]byte, 12)
	binary.BigEndian.PutUint32(header[0:], uint32(DELIVER_SM))
	binary.BigEndian.PutUint32(header[4:], uint32(0))
	binary.BigEndian.PutUint32(header[8:], uint32(seqNum)) // rand seq num

	// pdu body buffer
	var buf bytes.Buffer
	buf.Write(header)

	// service_type: empty. SMPP 3.4 (5.2.11) limits it to 6 octets including the NUL terminator;
	// strict clients (e.g. Kannel) mis-parse the rest of the PDU when it is longer.
	buf.WriteByte(0) // null term

	buf.WriteByte(0) // src ton
	buf.WriteByte(0) // src npi
	if sender == "" {
		buf.WriteByte(0)
	} else {
		buf.WriteString(sender)
		buf.WriteByte(0)
	}

	buf.WriteByte(0) // dest ton
	buf.WriteByte(0) // dest npi
	if recipient == "" {
		buf.WriteByte(0)
	} else {
		buf.WriteString(recipient)
		buf.WriteByte(0)
	}

	buf.WriteByte(esmClass) // esm class
	buf.WriteByte(0)        // protocol id
	buf.WriteByte(0)        // priority flag
	buf.WriteByte(0)        // sched delivery time
	buf.WriteByte(0)        // validity period
	buf.WriteByte(0)        // registered delivery
	buf.WriteByte(0)        // replace if present
	buf.WriteByte(coding)   // data coding
	buf.WriteByte(0)        // def msg id

	smLen := len(shortMessage)
	buf.WriteByte(byte(smLen))
	buf.Write(shortMessage)

	for _, t := range tlvs {
		tlvBytes := make([]byte, 4)
		binary.BigEndian.PutUint16(tlvBytes[0:], uint16(t.Tag))
		binary.BigEndian.PutUint16(tlvBytes[2:], uint16(t.Len))
		buf.Write(tlvBytes)
		buf.Write(t.Value)
	}

	// calc cmd lenth and append to the begining
	cmdLen := buf.Len() + 4 // +4 for cmdLen field itself
	cmdLenBytes := make([]byte, 4)
	binary.BigEndian.PutUint32(cmdLenBytes[0:], uint32(cmdLen))

	var deliverSm bytes.Buffer
	deliverSm.Write(cmdLenBytes)
	deliverSm.Write(buf.Bytes())

	return deliverSm.Bytes()
}

// decodeShortMessage decodes a submit_sm's short_message bytes into text
// for the outbox display, based on its data_coding. Only UCS2 and the
// GSM default/ASCII case are handled -- good enough for a "stupid"
// simulator's UI, not a full GSM 03.38 decoder. Note this does not strip
// a leading UDH (present when esm_class signals a concatenated part),
// so concatenated submits will show a few garbled leading characters.
func decodeShortMessage(b []byte, dataCoding byte) string {
	if dataCoding == CODING_UCS2 {
		return decodeUcs2(b)
	}
	return string(b)
}

func decodeUcs2(b []byte) string {
	var sb strings.Builder
	for i := 0; i+1 < len(b); i += 2 {
		sb.WriteRune(rune(binary.BigEndian.Uint16(b[i:])))
	}
	return sb.String()
}

// codingLabel names a data_coding value for the outbox's JSON/UI,
// mirroring the handful of codings this simulator itself produces.
func codingLabel(c byte) string {
	if c == CODING_UCS2 {
		return "ucs2"
	}
	return "default"
}

func toUcs2Coding(input string) []byte {
	// not most elegant implementation, but ok for testing purposes
	l := utf8.RuneCountInString(input)
	buf := make([]byte, l*2) // two bytes per character
	idx := 0
	for len(input) > 0 {
		r, s := utf8.DecodeRuneInString(input)
		if r <= 65536 {
			binary.BigEndian.PutUint16(buf[idx:], uint16(r))
		} else {
			binary.BigEndian.PutUint16(buf[idx:], uint16(63)) // question mark
		}
		input = input[s:]
		idx += 2
	}
	return buf
}

func toUdhParts(longMsg []byte) [][]byte {
	msgLen := len(longMsg)
	if msgLen <= 140 { // max len for message field in pdu
		// one part is enough
		return [][]byte{longMsg}
	}
	maxUdhContentLen := 134
	c := int(math.Ceil(float64(msgLen) / float64(maxUdhContentLen)))
	parts := make([][]byte, c)
	for i := range c {
		si := i * maxUdhContentLen
		ei := int(math.Min(float64(si+maxUdhContentLen), float64(msgLen)))
		partLen := ei - si
		part := make([]byte, partLen+6) // plus 6 for udh headers
		part[0] = 0x05
		part[1] = 0x00
		part[2] = 0x03
		part[3] = 0x01 // maybe accept id as method argument?
		part[4] = byte(c)
		part[5] = byte(i + 1)
		copy(part[6:], longMsg[si:ei])
		parts[i] = part
	}
	return parts
}
