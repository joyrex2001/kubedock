package common

import (
	"context"
	"errors"
	"testing"
	"time"

	"golang.org/x/time/rate"
	kerrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/joyrex2001/kubedock/internal/backend"
	"github.com/joyrex2001/kubedock/internal/events"
	"github.com/joyrex2001/kubedock/internal/model"
	"github.com/joyrex2001/kubedock/internal/model/types"
)

// statusRoundBackend answers GetContainerStatus with what a round of the test
// queued, and fails when a round ran out.
type statusRoundBackend struct {
	backend.Backend
	states []backend.DeployState
	errs   []error
	calls  int
}

func (b *statusRoundBackend) GetContainerStatus(*types.Container) (backend.DeployState, int, error) {
	if b.calls >= len(b.states) {
		return backend.DeployPending, 0, errors.New("no more rounds")
	}
	st := b.states[b.calls]
	var err error
	if b.calls < len(b.errs) {
		err = b.errs[b.calls]
	}
	b.calls++
	return st, 0, err
}

// A check that could not read the pod marks the container failed, and nothing
// else ever cleared that: a container that ran on kept answering Dead in the
// inspect, and a wait on it returned at once, for as long as the server lived.
// The next check that reads the pod running clears it.
func TestAStatusCheckThatReadsThePodClearsAFailedContainer(t *testing.T) {
	db, err := model.New()
	if err != nil {
		t.Fatalf("unexpected error creating database: %s", err)
	}
	tainr := &types.Container{ID: "rc777", ShortID: "aa7777aa7777", Name: "sticky", Running: true}
	if err := db.SaveContainer(tainr); err != nil {
		t.Fatalf("unexpected error saving container: %s", err)
	}
	t.Cleanup(func() {
		if err := db.DeleteContainer(tainr); err != nil {
			t.Errorf("unexpected error deleting container: %s", err)
		}
	})

	be := &statusRoundBackend{
		states: []backend.DeployState{backend.DeployPending, backend.DeployRunning},
		errs:   []error{errors.New("no such pod"), nil},
	}
	cr := &ContextRouter{DB: db, Backend: be, Limiter: rate.NewLimiter(rate.Inf, 1)}

	// a check that cannot read the pod marks the container
	UpdateContainerStatus(context.Background(), cr, tainr)
	if !tainr.Failed {
		t.Fatalf("expected a check that could not read the pod to mark the container failed")
	}

	// the one that reads it running clears it again
	UpdateContainerStatus(context.Background(), cr, tainr)
	if tainr.Failed {
		t.Errorf("expected a check that read the pod running to clear the failed flag, but it stayed set")
	}
	if !tainr.Running || tainr.Completed {
		t.Errorf("expected the container to stay running, got %+v", tainr)
	}

	// and a check that cannot read it again marks it again
	be.states = append(be.states, backend.DeployRunning)
	be.errs = append(be.errs, errors.New("no such pod"))
	UpdateContainerStatus(context.Background(), cr, tainr)
	if !tainr.Failed {
		t.Errorf("expected a check that could not read the pod to mark the container failed again")
	}
}

// A container that the pod says completed is ended whatever a check before it
// could read: the completion is what the clients wait for.
func TestACompletedContainerStaysCompletedAfterAFailedCheck(t *testing.T) {
	db, err := model.New()
	if err != nil {
		t.Fatalf("unexpected error creating database: %s", err)
	}
	tainr := &types.Container{ID: "rc778", ShortID: "bb7787bb7788", Name: "done", Running: true}
	if err := db.SaveContainer(tainr); err != nil {
		t.Fatalf("unexpected error saving container: %s", err)
	}
	t.Cleanup(func() {
		if err := db.DeleteContainer(tainr); err != nil {
			t.Errorf("unexpected error deleting container: %s", err)
		}
	})

	be := &statusRoundBackend{states: []backend.DeployState{backend.DeployCompleted}}
	cr := &ContextRouter{DB: db, Backend: be, Events: &recorder{}, Limiter: rate.NewLimiter(rate.Inf, 1)}

	UpdateContainerStatus(context.Background(), cr, tainr)
	if !tainr.Completed || tainr.Running || tainr.Failed {
		t.Errorf("expected the container to read as completed, got %+v", tainr)
	}
	if tainr.Finished.IsZero() {
		t.Errorf("expected a finish time on a container that completed")
	}
	if d := time.Since(tainr.Finished); d > time.Minute {
		t.Errorf("expected a finish time of now, but got %s ago", d)
	}
}

// A container that ran, ended and started again has no finish time until this
// run ends. Keeping the one of its predecessor made a list say `Up` for as
// long as the container had been alive across its runs, and gave the inspect
// of a running container a FinishedAt in the past.
func TestStartContainerForgetsTheFinishOfTheRunBefore(t *testing.T) {
	db, err := model.New()
	if err != nil {
		t.Fatalf("unexpected error creating database: %s", err)
	}
	tainr := &types.Container{
		ID: "rc555", ShortID: "cd555555555a", Name: "again",
		Created: time.Now().Add(-time.Hour),
		Running: false, Completed: true, ExitCode: 7,
		Finished: time.Now().Add(-10 * time.Second),
	}
	if err := db.SaveContainer(tainr); err != nil {
		t.Fatalf("unexpected error saving container: %s", err)
	}
	cr := &ContextRouter{DB: db, Backend: &startBackend{}}

	if err := StartContainer(cr, tainr); err != nil {
		t.Fatalf("unexpected error starting the container: %s", err)
	}
	if !tainr.Finished.IsZero() {
		t.Errorf("expected a started container to have no finish time, but got %v", tainr.Finished)
	}
	if !tainr.Running || tainr.ExitCode != 0 {
		t.Errorf("expected the container to be seen running, got %+v", tainr)
	}
}

type startBackend struct {
	backend.Backend
}

func (b *startBackend) StartContainer(*types.Container) (backend.DeployState, error) {
	return backend.DeployRunning, nil
}

// A status check that does not fit the cap of polls towards kubernetes waits
// for its turn. Dropping it leaves the container running until the clients
// that poll harder leave a turn over, and a client waiting for the exit of the
// container waits for that too.
func TestUpdateContainerStatusWaitsForItsTurn(t *testing.T) {
	be := &statusBackend{states: []backend.DeployState{backend.DeployCompleted}}
	cr := &ContextRouter{Backend: be, Events: events.New(), Limiter: rate.NewLimiter(rate.Limit(1), 1)}
	cr.Limiter.Allow() // spend the turn the limiter starts with
	tainr := &types.Container{ID: "1234", Running: true}
	blocked := time.Now()
	UpdateContainerStatus(context.Background(), cr, tainr)
	if !tainr.Completed {
		t.Errorf("expected the container to be seen as completed, but it is running=%t", tainr.Running)
	}
	if d := time.Since(blocked); d < 100*time.Millisecond {
		t.Errorf("expected the check to wait for its turn, but it ran after %s", d)
	}
}

// A client that left does not leave a check queued for a turn it no longer needs.
func TestUpdateContainerStatusEndsWithTheRequest(t *testing.T) {
	be := &statusBackend{states: []backend.DeployState{backend.DeployCompleted}}
	cr := &ContextRouter{Backend: be, Events: events.New(), Limiter: rate.NewLimiter(rate.Limit(1), 1)}
	cr.Limiter.Allow()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	tainr := &types.Container{ID: "1234", Running: true}
	UpdateContainerStatus(ctx, cr, tainr)
	if tainr.Completed {
		t.Errorf("expected a request that ended not to poll kubernetes")
	}
}

// blockedStatusBackend reads the pod when the test lets it, then reports an
// error, so a check of the status of a container that ended in the meantime
// has something to overwrite it with.
type blockedStatusBackend struct {
	backend.Backend
	started chan struct{}
	read    chan struct{}
}

func (b *blockedStatusBackend) GetContainerStatus(*types.Container) (backend.DeployState, int, error) {
	close(b.started)
	<-b.read
	return backend.DeployRunning, 0, errors.New("no contact with the pod")
}

// completedStatusBackend reads the pod when the test lets it, then reports
// the container as completed, as a pod of a run that has since ended would.
type completedStatusBackend struct {
	backend.Backend
	started chan struct{}
	read    chan struct{}
}

func (b *completedStatusBackend) GetContainerStatus(*types.Container) (backend.DeployState, int, error) {
	close(b.started)
	<-b.read
	return backend.DeployCompleted, 0, nil
}

// A restart during the pod read starts a new run, and the old run's result
// must not be applied to it: the check must not mark the fresh run completed.
func TestUpdateContainerStatusLeavesANewRunAlone(t *testing.T) {
	db, err := model.New()
	if err != nil {
		t.Fatalf("unexpected error creating database: %s", err)
	}
	kub := &completedStatusBackend{started: make(chan struct{}), read: make(chan struct{})}
	cr := &ContextRouter{
		DB: db, Backend: kub, Events: events.New(), Config: Config{},
		Limiter: rate.NewLimiter(rate.Limit(10), 1),
	}
	tainr := &types.Container{Name: "restarted", Image: "alpine:3.20", Running: true}
	if err := db.SaveContainer(tainr); err != nil {
		t.Fatalf("unexpected error saving container: %s", err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		UpdateContainerStatus(context.Background(), cr, tainr)
	}()
	<-kub.started
	// a restart starts a new run while the pod of the old one is read
	tainr.LockStatus()
	tainr.Run++
	tainr.Completed = false
	tainr.Running = true
	tainr.UnlockStatus()
	close(kub.read)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("expected the check to come back")
	}
	st := tainr.GetStatus()
	if st.Completed || !st.Running {
		t.Errorf("expected the new run to stay running, got %+v", st)
	}
}

// A restart during the pod read, followed by the new run ending before the
// old check returns, must keep the new run's exit code: the old check may
// clear a stale code on a run still going, not one that has already ended.
func TestUpdateContainerStatusKeepsANewRunsExitCode(t *testing.T) {
	db, err := model.New()
	if err != nil {
		t.Fatalf("unexpected error creating database: %s", err)
	}
	kub := &completedStatusBackend{started: make(chan struct{}), read: make(chan struct{})}
	cr := &ContextRouter{
		DB: db, Backend: kub, Events: events.New(), Config: Config{},
		Limiter: rate.NewLimiter(rate.Limit(10), 1),
	}
	tainr := &types.Container{Name: "restarted-then-ended", Image: "alpine:3.20", Running: true}
	if err := db.SaveContainer(tainr); err != nil {
		t.Fatalf("unexpected error saving container: %s", err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		UpdateContainerStatus(context.Background(), cr, tainr)
	}()
	<-kub.started
	// a restart starts a new run, which ends with code 3 while the old
	// run's pod is still being read
	tainr.LockStatus()
	tainr.Run++
	tainr.Completed = true
	tainr.Running = false
	tainr.ExitCode = 3
	tainr.UnlockStatus()
	close(kub.read)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("expected the check to come back")
	}
	if st := tainr.GetStatus(); st.ExitCode != 3 {
		t.Errorf("expected the new run's exit code 3 to survive, got %d", st.ExitCode)
	}
}

// A check of the status reads the pod without the lock of the status, so the
// container may have ended while it waited: the check must not then mark a
// container that another check ended as failed.
func TestUpdateContainerStatusLeavesAContainerAnotherCheckEnded(t *testing.T) {
	db, err := model.New()
	if err != nil {
		t.Fatalf("unexpected error creating database: %s", err)
	}
	kub := &blockedStatusBackend{started: make(chan struct{}), read: make(chan struct{})}
	cr := &ContextRouter{
		DB: db, Backend: kub, Events: events.New(), Config: Config{},
		Limiter: rate.NewLimiter(rate.Limit(10), 1),
	}
	tainr := &types.Container{Name: "ended", Image: "alpine:3.20", Running: true}
	if err := db.SaveContainer(tainr); err != nil {
		t.Fatalf("unexpected error saving container: %s", err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		UpdateContainerStatus(context.Background(), cr, tainr)
	}()
	<-kub.started
	// another check, or a stop, ends the container while the pod is read
	tainr.LockStatus()
	tainr.Completed = true
	tainr.Running = false
	tainr.Finished = time.Now()
	tainr.UnlockStatus()
	close(kub.read)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("expected the check to come back")
	}
	st := tainr.GetStatus()
	if st.Failed {
		t.Error("expected a container that ended to stay out of the failed state")
	}
	if !st.Completed || st.Running {
		t.Errorf("expected the container to stay ended, got %+v", st)
	}
}

// gonePodBackend reports the pod of a container as gone, as a read of a pod
// that was deleted would.
type gonePodBackend struct {
	backend.Backend
}

func (b *gonePodBackend) GetContainerStatus(*types.Container) (backend.DeployState, int, error) {
	return backend.DeployFailed, 0, kerrors.NewNotFound(schema.GroupResource{Resource: "pods"}, "kubedock-gone")
}

// failedStartBackend reports the start of a container as failed.
type failedStartBackend struct {
	backend.Backend
}

func (b *failedStartBackend) StartContainer(*types.Container) (backend.DeployState, error) {
	return backend.DeployFailed, errors.New("cannot create the pod")
}

// A start that fails must not leave the flags that ended the previous
// run: a Completed from it would keep every check from looking at the
// new run, and the container could not be started again.
func TestStartContainerFailureDropsThePreviousRun(t *testing.T) {
	db, err := model.New()
	if err != nil {
		t.Fatalf("unexpected error creating database: %s", err)
	}
	cr := &ContextRouter{
		DB: db, Backend: &failedStartBackend{}, Events: events.New(), Config: Config{},
		Limiter: rate.NewLimiter(rate.Limit(10), 1),
	}
	tainr := &types.Container{Name: "restarted", Image: "alpine:3.20", Completed: true, Stopped: true}
	if err := db.SaveContainer(tainr); err != nil {
		t.Fatalf("unexpected error saving container: %s", err)
	}

	if err := StartContainer(cr, tainr); err == nil {
		t.Fatal("expected the start to fail")
	}

	st := tainr.GetStatus()
	if st.Completed || st.Stopped || st.Killed {
		t.Errorf("expected the flags of the previous run to be dropped, got %+v", st)
	}
	if !st.Failed || st.Running {
		t.Errorf("expected a failed start to mark the container failed and not running, got %+v", st)
	}
}

// runningStatusBackend reports the pod of a container as running.
type runningStatusBackend struct {
	backend.Backend
}

func (b *runningStatusBackend) GetContainerStatus(*types.Container) (backend.DeployState, int, error) {
	return backend.DeployRunning, 0, nil
}

// terminalStatusBackend reports the pod of a container in a state that will
// never start, as a read of a pod with a StartError would.
type terminalStatusBackend struct {
	backend.Backend
}

func (b *terminalStatusBackend) GetContainerStatus(*types.Container) (backend.DeployState, int, error) {
	return backend.DeployFailed, 0, errors.New("failed to start container")
}

// A container that failed to start but has a pod running is picked up by
// the next check, as only the watch could revive it before.
func TestUpdateContainerStatusRevivesAFailedContainer(t *testing.T) {
	db, err := model.New()
	if err != nil {
		t.Fatalf("unexpected error creating database: %s", err)
	}
	cr := &ContextRouter{
		DB: db, Backend: &runningStatusBackend{}, Events: events.New(), Config: Config{},
		Limiter: rate.NewLimiter(rate.Limit(10), 1),
	}
	tainr := &types.Container{Name: "revived", Image: "alpine:3.20", Failed: true}
	if err := db.SaveContainer(tainr); err != nil {
		t.Fatalf("unexpected error saving container: %s", err)
	}

	UpdateContainerStatus(context.Background(), cr, tainr)

	st := tainr.GetStatus()
	if st.Failed || !st.Running {
		t.Errorf("expected a running pod to revive the container, got %+v", st)
	}
}

// A check that reads a pod in a state that will never start ends the
// container, as a Failed that still runs would hang every wait on it.
func TestUpdateContainerStatusEndsATerminalFailure(t *testing.T) {
	db, err := model.New()
	if err != nil {
		t.Fatalf("unexpected error creating database: %s", err)
	}
	cr := &ContextRouter{
		DB: db, Backend: &terminalStatusBackend{}, Events: events.New(), Config: Config{},
		Limiter: rate.NewLimiter(rate.Limit(10), 1),
	}
	tainr := &types.Container{Name: "terminal", Image: "alpine:3.20", Running: true}
	if err := db.SaveContainer(tainr); err != nil {
		t.Fatalf("unexpected error saving container: %s", err)
	}

	UpdateContainerStatus(context.Background(), cr, tainr)

	st := tainr.GetStatus()
	if !st.Failed || st.Running {
		t.Errorf("expected a terminal pod state to end the container as failed, got %+v", st)
	}
}

// A check that finds the pod gone ends the container, so a wait on it
// returns; a check that only fails to read the pod leaves it running, so
// the next check can still see the run going.
func TestUpdateContainerStatusEndsAGonePod(t *testing.T) {
	db, err := model.New()
	if err != nil {
		t.Fatalf("unexpected error creating database: %s", err)
	}
	cr := &ContextRouter{
		DB: db, Backend: &gonePodBackend{}, Events: events.New(), Config: Config{},
		Limiter: rate.NewLimiter(rate.Limit(10), 1),
	}
	tainr := &types.Container{Name: "gone-pod", Image: "alpine:3.20", Running: true}
	if err := db.SaveContainer(tainr); err != nil {
		t.Fatalf("unexpected error saving container: %s", err)
	}

	UpdateContainerStatus(context.Background(), cr, tainr)

	st := tainr.GetStatus()
	if !st.Failed || st.Running {
		t.Errorf("expected a gone pod to end the container as failed, got %+v", st)
	}
}
