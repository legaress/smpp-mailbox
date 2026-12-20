package smppsandbox

import (
	"testing"
	"time"
)

func TestOutboxListNewestFirstAndClear(t *testing.T) {
	o := NewOutbox()
	o.Add(&SentMessage{ID: "1", Time: time.Now()})
	o.Add(&SentMessage{ID: "2", Time: time.Now()})

	list := o.List()
	if len(list) != 2 || list[0].ID != "2" || list[1].ID != "1" {
		t.Fatalf("expected newest-first [2,1], got %+v", list)
	}

	o.Clear()
	if got := o.List(); len(got) != 0 {
		t.Fatalf("expected empty outbox after Clear, got %+v", got)
	}
}

func TestOutboxCapEvictsOldest(t *testing.T) {
	o := &Outbox{cap: 2}
	o.Add(&SentMessage{ID: "1"})
	o.Add(&SentMessage{ID: "2"})
	o.Add(&SentMessage{ID: "3"})

	list := o.List()
	if len(list) != 2 || list[0].ID != "3" || list[1].ID != "2" {
		t.Fatalf("expected cap-bounded newest-first [3,2], got %+v", list)
	}
}

func TestOutboxUpdateDLR(t *testing.T) {
	o := NewOutbox()
	o.Add(&SentMessage{ID: "1"})

	now := time.Now()
	o.UpdateDLR("1", "delivered", now)

	got := o.List()[0]
	if got.DlrStatus != "delivered" || got.DlrTime == nil || !got.DlrTime.Equal(now) {
		t.Fatalf("UpdateDLR did not apply as expected: %+v", got)
	}

	// Updating an id that isn't present is a silent no-op, not an error --
	// it can legitimately happen if the message already fell off a
	// cap-bounded outbox.
	o.UpdateDLR("missing", "delivered", now)
}
