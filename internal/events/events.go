package events

import (
	"sync"
	"time"

	"k8s.io/klog"

	"github.com/joyrex2001/kubedock/internal/util/stringid"
)

// Events is the interface to publish and consume events.
type Events interface {
	Subscribe() (<-chan Message, string)
	Unsubscribe(string)
	Publish(id, typ, action string, attributes map[string]string)
}

// instance is the internal representation of the Events object.
type instance struct {
	mu        sync.Mutex
	observers map[string]*observer
}

// observer is a subscriber; done is closed when it unsubscribes.
type observer struct {
	ch   chan Message
	done chan struct{}
}

// sendWait is how long an event waits for one subscriber that is not reading.
var sendWait = 5 * time.Second

var singleton *instance
var once sync.Once

// New will create return the singleton Events instance.
func New() Events {
	once.Do(func() {
		singleton = &instance{}
		singleton.observers = map[string]*observer{}
	})
	return singleton
}

// Publish will publish an event for given resource id and type for given
// action, with the given attributes.
func (e *instance) Publish(id, typ, action string, attributes map[string]string) {
	msg := Message{ID: id, Type: typ, Action: action, Attributes: attributes}
	msg.Time = time.Now().Unix()
	msg.TimeNano = time.Now().UnixNano()
	e.mu.Lock()
	obs := make([]*observer, 0, len(e.observers))
	for _, ob := range e.observers {
		obs = append(obs, ob)
	}
	e.mu.Unlock()
	for _, ob := range obs {
		select {
		case ob.ch <- msg:
		case <-ob.done:
		case <-time.After(sendWait):
			// the subscriber stopped reading: dropping this event is the only
			// way not to hold up the caller, which is often a request holding
			// the lock of the container this event is about
			klog.Warningf("dropping %s event of %s for a subscriber that does not read", action, id)
		}
	}
}

// Subscribe will subscribe to the events and will return a channel and an
// unique identifier than can be used to unsubscribe when done.
func (e *instance) Subscribe() (<-chan Message, string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	ob := &observer{ch: make(chan Message, 1), done: make(chan struct{})}
	id := stringid.GenerateRandomID()
	e.observers[id] = ob
	klog.V(5).Infof("subscribing %s to events", id)
	return ob.ch, id
}

// Unsubscribe will unsubscribe given subscriber id from the events.
func (e *instance) Unsubscribe(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	klog.V(5).Infof("unsubscribing %s from events", id)
	if ob, ok := e.observers[id]; ok {
		close(ob.done)
		delete(e.observers, id)
	}
}

// Match will match given event filter conditions.
func (m *Message) Match(typ string, key string, val string) (bool, error) {
	klog.V(5).Infof("match %s: %s = %s", typ, key, val)
	if typ == Type {
		return m.Type == key, nil
	}
	if typ == Event {
		return m.Action == key, nil
	}
	if typ == Label {
		v, ok := m.Attributes[key]
		if val == "" {
			return ok, nil
		}
		return ok && v == val, nil
	}
	if m.Type == typ {
		return m.ID == key, nil
	}
	return true, nil
}
