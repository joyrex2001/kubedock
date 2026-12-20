package common

import (
	"testing"
	"time"

	"github.com/joyrex2001/kubedock/internal/backend"
	"github.com/joyrex2001/kubedock/internal/model"
	"github.com/joyrex2001/kubedock/internal/model/types"
)

// The state a pod reports is recorded without any request asking for it, so a
// list of all containers, which reads the database and never kubernetes, can
// tell a container that exited from one that runs.
func TestApplyContainerStatusFollowsThePod(t *testing.T) {
	db, err := model.New()
	if err != nil {
		t.Fatalf("unexpected error creating database: %s", err)
	}
	rec := &recorder{}
	cr := &ContextRouter{DB: db, Events: rec}
	tainr := &types.Container{ID: "rc900", ShortID: "ab900900900a", Name: "pod"}
	tainr.SetPodUID("pod-1")
	if err := db.SaveContainer(tainr); err != nil {
		t.Fatalf("unexpected error saving container: %s", err)
	}
	state := func() (bool, bool, bool, int, int) {
		tainr.LockStatus()
		defer tainr.UnlockStatus()
		return tainr.Running, tainr.Completed, tainr.Failed, tainr.ExitCode, len(rec.actions())
	}
	// the die event is published outside of the call, as a client that does
	// not read its events must not stop the state of the containers
	waitState := func(want int) (bool, bool, bool, int, int) {
		for i := 0; i < 400; i++ {
			r, c, f, e, n := state()
			if n >= want {
				return r, c, f, e, n
			}
			time.Sleep(5 * time.Millisecond)
		}
		return state()
	}

	ApplyContainerStatus(cr, "ab0000000000", backend.DeployCompleted, 1, "pod-1")
	if r, c, f, e, n := state(); r || c || f || e != 0 || n != 0 {
		t.Errorf("expected a pod of an unknown container to be ignored, got %+v", []any{r, c, f, e, n})
	}

	ApplyContainerStatus(cr, tainr.ShortID, backend.DeployRunning, 0, "pod-1")
	if r, c, f, e, n := state(); !r || c || f || e != 0 || n != 0 {
		t.Errorf("expected the container to be seen running, got %+v", []any{r, c, f, e, n})
	}

	ApplyContainerStatus(cr, tainr.ShortID, backend.DeployCompleted, 7, "pod-1")
	if r, c, f, e, n := waitState(1); r || !c || f || e != 7 || n != 1 {
		t.Errorf("expected the container to be seen exited with 7 and one die event, got %+v", []any{r, c, f, e, n})
	}

	ApplyContainerStatus(cr, tainr.ShortID, backend.DeployCompleted, 7, "pod-1")
	ApplyContainerStatus(cr, tainr.ShortID, backend.DeployRunning, 0, "pod-1")
	if r, c, f, e, n := state(); r || !c || f || e != 7 || n != 1 {
		t.Errorf("expected a container that ended to stay ended, got %+v", []any{r, c, f, e, n})
	}

	other := &types.Container{ID: "rc901", ShortID: "ab901901901b", Name: "killed", Stopped: true}
	if err := db.SaveContainer(other); err != nil {
		t.Fatalf("unexpected error saving container: %s", err)
	}
	ApplyContainerStatus(cr, other.ShortID, backend.DeployCompleted, 137, "pod-2")
	other.LockStatus()
	defer other.UnlockStatus()
	if !other.Stopped || other.Completed {
		t.Errorf("expected the state a request reported for a stopped container to stand, got %+v", []any{other.Stopped, other.Completed})
	}
	if _, _, _, _, n := state(); n != 1 {
		t.Errorf("expected no die event for a container a request already ended, got %d", n)
	}
}

// A change of the pod a restart replaced is not a change of the pod that
// runs now, even though both carry the same name.
func TestApplyContainerStatusIgnoresAReplacedPod(t *testing.T) {
	db, err := model.New()
	if err != nil {
		t.Fatalf("unexpected error creating database: %s", err)
	}
	cr := &ContextRouter{DB: db, Events: &recorder{}}
	tainr := &types.Container{ID: "rc902", ShortID: "ab902902902c", Name: "replaced", Running: true}
	if err := db.SaveContainer(tainr); err != nil {
		t.Fatalf("unexpected error saving container: %s", err)
	}
	tainr.SetPodUID("new-pod")

	ApplyContainerStatus(cr, tainr.ShortID, backend.DeployCompleted, 137, "old-pod")
	st := tainr.GetStatus()
	if !st.Running || st.Completed || st.ExitCode != 0 {
		t.Errorf("expected the new run to stay running, got %+v", st)
	}

	ApplyContainerStatus(cr, tainr.ShortID, backend.DeployCompleted, 137, "new-pod")
	st = tainr.GetStatus()
	if st.Running || !st.Completed || st.ExitCode != 137 {
		t.Errorf("expected the new run to end with 137, got %+v", st)
	}
}
