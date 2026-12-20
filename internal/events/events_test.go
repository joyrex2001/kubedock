package events

import (
	"testing"
	"time"

	"github.com/joyrex2001/kubedock/internal/server/filter"
)

func TestEvents(t *testing.T) {
	events := New()
	msgid := "1234-5678"
	events.Publish(msgid, Container, Create, nil)
	el, id := events.Subscribe()
	events.Publish(msgid, Container, Start, nil)
	msg := <-el
	if msg.ID != msgid {
		t.Errorf("invalid msg-id %s - expected %s", msg.ID, msgid)
	}
	if msg.Type != Container {
		t.Errorf("invalid type %s - expected %s", msg.Type, Container)
	}
	if msg.Action != Start {
		t.Errorf("invalid type %s - expected %s", msg.Action, Start)
	}
	events.Unsubscribe(id)
	events.Publish(msgid, Container, Die, nil)
}

func TestMatch(t *testing.T) {
	tests := []struct {
		filter string
		msg    Message
		match  bool
	}{
		{
			filter: `{"type":{"image":true}}`,
			msg:    Message{ID: "1234-5678", Type: "image", Action: "pull"},
			match:  true,
		},
		{
			filter: `{"type":{"image":false}}`,
			msg:    Message{ID: "1234-5678", Type: "image", Action: "pull"},
			match:  false,
		},
		{
			filter: `{"type":{"container":true},"container":{"1234-5678":true}}`,
			msg:    Message{ID: "1234-5678", Type: "container", Action: "create"},
			match:  true,
		},
		{
			filter: `{"type":{"container":true},"container":{"1234-5678":true}}`,
			msg:    Message{ID: "5678-1234", Type: "container", Action: "create"},
			match:  false,
		},
		{
			filter: `{"event":{"die":true}}`,
			msg:    Message{ID: "1234-5678", Type: "container", Action: "die"},
			match:  true,
		},
		{
			filter: `{"event":{"die":true}}`,
			msg:    Message{ID: "1234-5678", Type: "container", Action: "create"},
			match:  false,
		},
		{
			filter: `{"event":{"die":false}}`,
			msg:    Message{ID: "1234-5678", Type: "container", Action: "create"},
			match:  true,
		},
		{
			filter: `{"type":{"container":true},"label":{"com.docker.compose.project=t348":true}}`,
			msg:    Message{ID: "1234-5678", Type: "container", Action: "die", Attributes: map[string]string{"com.docker.compose.project": "t348"}},
			match:  true,
		},
		{
			filter: `{"type":{"container":true},"label":{"com.docker.compose.project=t348":true}}`,
			msg:    Message{ID: "1234-5678", Type: "container", Action: "die", Attributes: map[string]string{"com.docker.compose.project": "other"}},
			match:  false,
		},
		{
			filter: `{"label":{"com.docker.compose.project":true}}`,
			msg:    Message{ID: "1234-5678", Type: "container", Action: "die", Attributes: map[string]string{"com.docker.compose.project": "t348"}},
			match:  true,
		},
		{
			filter: `{"label":["com.docker.compose.project=t348"]}`,
			msg:    Message{ID: "1234-5678", Type: "container", Action: "die"},
			match:  false,
		},
	}
	for i, tst := range tests {
		filtr, _ := filter.New(tst.filter)
		if filtr.Match(&tst.msg) != tst.match {
			t.Errorf("failed test %d - unexpected match", i)
		}
	}
}

// A repeated event filter is an alternative, not a conjunction: what
// docker events --filter event=die --filter event=start sends matches
// either action, and the other filters still have to match.
func TestMatchEventAlternatives(t *testing.T) {
	tests := []struct {
		filter string
		msg    Message
		match  bool
	}{
		{
			filter: `{"event":{"die":true,"start":true}}`,
			msg:    Message{ID: "1234-5678", Type: "container", Action: "die"},
			match:  true,
		},
		{
			filter: `{"event":{"die":true,"start":true}}`,
			msg:    Message{ID: "1234-5678", Type: "container", Action: "start"},
			match:  true,
		},
		{
			filter: `{"event":{"die":true,"start":true}}`,
			msg:    Message{ID: "1234-5678", Type: "container", Action: "create"},
			match:  false,
		},
		{
			filter: `{"type":{"container":true},"event":{"die":true,"start":true}}`,
			msg:    Message{ID: "1234-5678", Type: "image", Action: "die"},
			match:  false,
		},
	}
	for i, tst := range tests {
		filtr, _ := filter.New(tst.filter)
		if filtr.MatchOr(&tst.msg, Event) != tst.match {
			t.Errorf("failed test %d - unexpected match", i)
		}
	}
}

// TestPublishWhileSubscribing publishes while clients subscribe and leave,
// as /events requests do while containers are created and started.
func TestPublishWhileSubscribing(t *testing.T) {
	events := New()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 1000; i++ {
			el, id := events.Subscribe()
			select {
			case <-el:
			default:
			}
			events.Unsubscribe(id)
		}
	}()
	for {
		select {
		case <-done:
			return
		default:
			events.Publish("1234-5678", Container, Start, nil)
		}
	}
}

// TestPublishAfterSubscriberLeft checks that a publish does not block on a
// subscriber that left without reading its pending message.
func TestPublishAfterSubscriberLeft(t *testing.T) {
	events := New()
	_, id := events.Subscribe()
	events.Publish("1234-5678", Container, Create, nil) // fills its buffer
	published := make(chan struct{})
	go func() {
		events.Publish("1234-5678", Container, Start, nil) // blocks on the full buffer
		close(published)
	}()
	time.Sleep(100 * time.Millisecond)
	events.Unsubscribe(id)
	select {
	case <-published:
	case <-time.After(2 * time.Second):
		t.Fatalf("publish blocked on a subscriber that left")
	}
}
