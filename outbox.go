package smppsandbox

import (
	"sync"
	"time"
)

// SentMessage is a captured submit_sm, kept around so the web UI (and
// anything scripting against /api/messages) can see what an SMPP client
// actually sent -- the "Mailpit for SMS" inbox.
type SentMessage struct {
	ID           string     `json:"id"`
	Time         time.Time  `json:"time"`
	SystemID     string     `json:"system_id"`
	Source       string     `json:"source"`
	Dest         string     `json:"dest"`
	Text         string     `json:"text"`
	Coding       string     `json:"coding"` // "default" or "ucs2"
	Rejected     bool       `json:"rejected"`
	DlrRequested bool       `json:"dlr_requested"`
	DlrStatus    string     `json:"dlr_status"` // "", "pending", "delivered", "expired", "undeliverable", "rejected"
	DlrTime      *time.Time `json:"dlr_time,omitempty"`
}

// Outbox is a bounded, thread-safe log of SentMessage, newest-last
// internally (oldest dropped first once outboxCap is exceeded).
type Outbox struct {
	mu       sync.Mutex
	messages []*SentMessage
	cap      int
}

// outboxCap bounds memory use: this is a test/dev tool, not a message
// store, so only the most recent submissions are kept.
const outboxCap = 500

// NewOutbox creates an empty Outbox. Smsc.Outbox is already one of
// these -- most callers won't need to create their own.
func NewOutbox() *Outbox {
	return &Outbox{cap: outboxCap}
}

// Add records msg as the newest entry, evicting the oldest one first if
// the outbox is already at its cap.
func (o *Outbox) Add(msg *SentMessage) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.messages = append(o.messages, msg)
	if len(o.messages) > o.cap {
		o.messages = o.messages[len(o.messages)-o.cap:]
	}
}

// UpdateDLR records the final delivery outcome for a previously added
// message, matched by id. A no-op if the message isn't found (e.g. it
// already fell off the end of a bounded outbox).
func (o *Outbox) UpdateDLR(id, status string, at time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, m := range o.messages {
		if m.ID == id {
			m.DlrStatus = status
			t := at
			m.DlrTime = &t
			return
		}
	}
}

// List returns a snapshot, newest first. Copies by value so the caller
// (typically JSON-encoding a response) isn't racing a concurrent
// UpdateDLR mutating the same struct.
func (o *Outbox) List() []SentMessage {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]SentMessage, len(o.messages))
	n := len(o.messages)
	for i, m := range o.messages {
		out[n-1-i] = *m
	}
	return out
}

// Clear empties the outbox.
func (o *Outbox) Clear() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.messages = nil
}
