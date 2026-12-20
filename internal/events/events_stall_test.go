package events

import (
	"testing"
	"time"
)

// A subscriber that stopped reading (a stalled /events client) must not hold
// up the publisher: the callers publish while they hold the lock of the
// container the event is about.
func TestPublishDoesNotWaitForASlowSubscriber(t *testing.T) {
	defer func(d time.Duration) { sendWait = d }(sendWait)
	sendWait = 50 * time.Millisecond

	ev := New()
	_, stalled := ev.Subscribe()
	defer ev.Unsubscribe(stalled)

	ev.Publish("id", Container, Create, nil) // fills the buffer nobody reads
	done := make(chan struct{})
	go func() {
		ev.Publish("id", Container, Die, nil)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Error("a subscriber that does not read holds up the publisher")
	}
}
