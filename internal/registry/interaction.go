package registry

import (
	"log"
	"time"

	"github.com/lucascaro/hive/internal/wire"
)

// Spec 609: the user's last interaction with each session, which the
// GUI's Recent sidebar sorts by. Only user input counts — typing,
// pasting, a delivered message, a prompt, a permission or plan-review
// answer. Focus, attach, resize and agent output never stamp.

// interactRepeatWindow coalesces continuous typing: a stamp on the
// session that is already the newest, less than this long after its
// last stamp, is dropped. It also bounds the durable write to one per
// window per session.
var interactRepeatWindow = time.Second

// NoteInteraction stamps session id as interacted-with now. It returns
// ErrNotFound for an unknown id. Callers already holding r.mu use
// noteInteractionLocked.
func (r *Registry) NoteInteraction(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[id]
	if !ok {
		return ErrNotFound
	}
	r.noteInteractionLocked(e)
	return nil
}

// noteInteractionLocked is the only writer of Entry.lastInteraction.
// Stamps come from the daemon's clock and are strictly increasing
// across sessions, so the Recent order is total. Every accepted stamp
// is broadcast at once; the durable write is rate-limited to one per
// interactRepeatWindow per session, with a timer flushing the last one.
func (r *Registry) noteInteractionLocked(e *Entry) {
	now := nowMillis()
	window := interactRepeatWindow.Milliseconds()
	if r.lastInteractID == e.ID && now-r.lastInteractAt < window {
		return
	}
	if now <= r.lastInteractAt {
		now = r.lastInteractAt + 1
	}
	e.lastInteraction = now
	r.lastInteractID, r.lastInteractAt = e.ID, now
	r.broadcastLocked(wire.SessionEventInteraction, e.Info())

	if wait := e.interactSavedAt + window - now; wait > 0 {
		e.interactDirty = true
		if e.interactTimer == nil {
			e.interactTimer = time.AfterFunc(time.Duration(wait)*time.Millisecond, func() {
				r.mu.Lock()
				defer r.mu.Unlock()
				e.interactTimer = nil
				// Close may have flushed it while this timer waited on
				// the lock; a clean entry has nothing to write.
				if e.interactDirty && r.entries[e.ID] == e {
					r.saveInteractionLocked(e)
				}
			})
		}
		return
	}
	r.saveInteractionLocked(e)
}

// saveInteractionLocked writes a pending interaction stamp to
// session.json. A failure is logged: the stamp is a sort key, and
// losing one costs only position in the Recent list.
func (r *Registry) saveInteractionLocked(e *Entry) {
	e.interactDirty = false
	// The window runs from the write itself: a timer flush happens after
	// the stamp it writes, and measuring from the stamp would let the
	// next write follow too soon.
	e.interactSavedAt = nowMillis()
	if err := r.persistEntryLocked(e); err != nil {
		log.Printf("registry: persist interaction for %s: %v", e.ID, err)
	}
}

// flushInteractionsLocked writes every pending stamp and stops the
// timers. Close calls it so a daemon exit loses no recency.
func (r *Registry) flushInteractionsLocked() {
	for _, e := range r.entries {
		if e.interactTimer != nil {
			e.interactTimer.Stop()
			e.interactTimer = nil
		}
		if e.interactDirty {
			r.saveInteractionLocked(e)
		}
	}
}

// seedInteractionLocked makes the strictly-increasing floor survive a
// restart: a new stamp must sort above every persisted one.
func (r *Registry) seedInteractionLocked() {
	for id, e := range r.entries {
		if e.lastInteraction > r.lastInteractAt {
			r.lastInteractID, r.lastInteractAt = id, e.lastInteraction
		}
	}
}
