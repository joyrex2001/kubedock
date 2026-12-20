package common

import (
	"context"
	"sync"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"github.com/joyrex2001/kubedock/internal/backend"
	"github.com/joyrex2001/kubedock/internal/events"
	"github.com/joyrex2001/kubedock/internal/model/types"
)

// recorder records the published events.
type recorder struct {
	mu   sync.Mutex
	msgs []events.Message
}

func (r *recorder) Subscribe() (<-chan events.Message, string) { return nil, "" }
func (r *recorder) Unsubscribe(string)                         {}
func (r *recorder) Publish(id, typ, action string, attrs map[string]string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.msgs = append(r.msgs, events.Message{ID: id, Type: typ, Action: action, Attributes: attrs})
}

func (r *recorder) actions() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	res := []string{}
	for _, m := range r.msgs {
		res = append(res, m.Action)
	}
	return res
}

// statusBackend reports the states in turn, then the last one.
type statusBackend struct {
	backend.Backend
	mu     sync.Mutex
	states []backend.DeployState
}

func (b *statusBackend) GetContainerStatus(tainr *types.Container) (backend.DeployState, int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	st := b.states[0]
	if len(b.states) > 1 {
		b.states = b.states[1:]
	}
	if st == backend.DeployCompleted {
		return st, 4, nil
	}
	return st, 0, nil
}

func TestPublishContainerEvent(t *testing.T) {
	rec := &recorder{}
	cr := &ContextRouter{Events: rec}
	tainr := &types.Container{ID: "1234", Name: "/t348-client-1", Image: "busybox:1.37", ExitCode: 4,
		Labels: map[string]string{"com.docker.compose.project": "t348", "name": "label"}}
	PublishContainerEvent(cr, tainr, events.Die)
	attrs := rec.msgs[0].Attributes
	for k, want := range map[string]string{"name": "t348-client-1", "image": "busybox:1.37", "exitCode": "4", "com.docker.compose.project": "t348"} {
		if attrs[k] != want {
			t.Errorf("attribute %s = %q, want %q", k, attrs[k], want)
		}
	}
	PublishContainerEvent(cr, tainr, events.Start)
	if _, ok := rec.msgs[1].Attributes["exitCode"]; ok {
		t.Errorf("unexpected exitCode in a start event")
	}
}

func TestPublishDieOncePerRun(t *testing.T) {
	rec := &recorder{}
	cr := &ContextRouter{Events: rec}
	tainr := &types.Container{ID: "1234"}
	PublishDie(cr, tainr)
	PublishDie(cr, tainr)
	tainr.ResetDied()
	PublishDie(cr, tainr)
	if got := rec.actions(); len(got) != 2 {
		t.Errorf("expected a die event for each of the two runs, got %v", got)
	}
}

func TestUpdateContainerStatusPublishesDie(t *testing.T) {
	rec := &recorder{}
	be := &statusBackend{states: []backend.DeployState{backend.DeployCompleted}}
	cr := &ContextRouter{Events: rec, Backend: be, Limiter: rate.NewLimiter(rate.Inf, 1)}
	tainr := &types.Container{ID: "1234", Running: true}
	UpdateContainerStatus(context.Background(), cr, tainr)
	UpdateContainerStatus(context.Background(), cr, tainr)
	if got := rec.actions(); len(got) != 1 || got[0] != events.Die {
		t.Errorf("expected one die event, got %v", got)
	}
	if !tainr.Completed || tainr.Running {
		t.Errorf("expected the container to be completed")
	}
}

func TestWaitExit(t *testing.T) {
	waitExitInterval = 10 * time.Millisecond
	rec := &recorder{}
	be := &statusBackend{states: []backend.DeployState{backend.DeployRunning, backend.DeployRunning, backend.DeployCompleted}}
	cr := &ContextRouter{Events: rec, Backend: be}
	tainr := &types.Container{ID: "1234", Running: true}
	waitExit(cr, tainr)
	if got := rec.actions(); len(got) != 1 || got[0] != events.Die {
		t.Errorf("expected one die event, got %v", got)
	}
	if rec.msgs[0].Attributes["exitCode"] != "4" {
		t.Errorf("expected exitCode 4, got %q", rec.msgs[0].Attributes["exitCode"])
	}

	// a container that keeps running: no die
	rec = &recorder{}
	cr = &ContextRouter{Events: rec, Backend: &statusBackend{states: []backend.DeployState{backend.DeployRunning}}}
	waitExit(cr, &types.Container{ID: "5678", Running: true})
	if got := rec.actions(); len(got) != 0 {
		t.Errorf("expected no event for a running container, got %v", got)
	}
}

// The exit watch of an attach and the status updates of wait and inspect
// requests change the status of the same container at the same time: no
// data race, and one die event.
func TestWaitExitConcurrentStatusUpdates(t *testing.T) {
	defer func(d time.Duration) { waitExitInterval = d }(waitExitInterval)
	waitExitInterval = time.Millisecond
	rec := &recorder{}
	states := []backend.DeployState{}
	for i := 0; i < 10; i++ {
		states = append(states, backend.DeployRunning)
	}
	kub := &statusBackend{states: append(states, backend.DeployCompleted)}
	cr := &ContextRouter{Events: rec, Backend: kub, Limiter: rate.NewLimiter(rate.Inf, 0)}
	tainr := &types.Container{ID: "1234", Running: true}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); waitExit(cr, tainr) }()
	go func() {
		defer wg.Done()
		for i := 0; i < 30; i++ {
			UpdateContainerStatus(context.Background(), cr, tainr)
			time.Sleep(time.Millisecond)
		}
	}()
	wg.Wait()
	tainr.LockStatus()
	completed, running := tainr.Completed, tainr.Running
	tainr.UnlockStatus()
	if !completed || running {
		t.Errorf("expected the container completed, but got completed=%t running=%t", completed, running)
	}
	if got := rec.actions(); len(got) != 1 || got[0] != events.Die {
		t.Errorf("expected one die event, but got %v", got)
	}
}
