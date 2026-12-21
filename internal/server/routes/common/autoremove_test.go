package common

import (
	"context"
	"sync"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"github.com/joyrex2001/kubedock/internal/backend"
	"github.com/joyrex2001/kubedock/internal/model"
	"github.com/joyrex2001/kubedock/internal/model/types"
)

// autoRemoveBackend reports the container completed and counts deletes.
type autoRemoveBackend struct {
	backend.Backend
	mu      sync.Mutex
	deletes int
}

func (b *autoRemoveBackend) GetContainerStatus(*types.Container) (backend.DeployState, int, error) {
	return backend.DeployCompleted, 0, nil
}

func (b *autoRemoveBackend) DeleteContainer(*types.Container) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.deletes++
	return nil
}

func (b *autoRemoveBackend) taken() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.deletes
}

func autoRemoveServer(t *testing.T, autoRemove bool) (*ContextRouter, *model.Database, *autoRemoveBackend, *types.Container) {
	t.Helper()
	origGrace := AutoRemoveAttachGrace
	AutoRemoveAttachGrace = 10 * time.Millisecond
	t.Cleanup(func() { AutoRemoveAttachGrace = origGrace })
	db, err := model.New()
	if err != nil {
		t.Fatalf("unexpected error creating database: %s", err)
	}
	be := &autoRemoveBackend{}
	cr := &ContextRouter{DB: db, Backend: be, Events: &recorder{}, Limiter: rate.NewLimiter(rate.Inf, 1)}
	tainr := &types.Container{Name: "autorm", Running: true, AutoRemove: autoRemove}
	if err := db.SaveContainer(tainr); err != nil {
		t.Fatalf("unexpected error saving container: %s", err)
	}
	return cr, db, be, tainr
}

func waitGone(t *testing.T, db *model.Database, id string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := db.GetContainer(id); err != nil {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("expected container %s to be auto-removed", id)
}

func TestAutoRemoveOnExitWithoutWait(t *testing.T) {
	cr, db, be, tainr := autoRemoveServer(t, true)
	UpdateContainerStatus(context.Background(), cr, tainr)
	waitGone(t, db, tainr.ID)
	if be.taken() != 1 {
		t.Errorf("expected one kubernetes delete, got %d", be.taken())
	}
}

func TestNoAutoRemoveWithoutFlag(t *testing.T) {
	cr, db, be, tainr := autoRemoveServer(t, false)
	UpdateContainerStatus(context.Background(), cr, tainr)
	time.Sleep(100 * time.Millisecond)
	if _, err := db.GetContainer(tainr.ID); err != nil {
		t.Errorf("expected container without AutoRemove to be kept: %s", err)
	}
	if be.taken() != 0 {
		t.Errorf("expected no kubernetes delete, got %d", be.taken())
	}
}

func TestAutoRemoveKeepsNewRun(t *testing.T) {
	cr, db, be, tainr := autoRemoveServer(t, true)
	tainr.LockStatus()
	tainr.Completed = true
	tainr.Running = false
	tainr.Finished = time.Now()
	tainr.UnlockStatus()
	scheduleAutoRemove(cr, tainr)
	// a restart during the grace: the new run must not be removed
	tainr.LockStatus()
	tainr.Run++
	tainr.Completed = false
	tainr.Running = true
	tainr.Finished = time.Time{}
	tainr.UnlockStatus()
	time.Sleep(100 * time.Millisecond)
	if _, err := db.GetContainer(tainr.ID); err != nil {
		t.Errorf("expected the new run to be kept: %s", err)
	}
	if be.taken() != 0 {
		t.Errorf("expected no kubernetes delete, got %d", be.taken())
	}
}
