package common

import (
	"fmt"
	"time"

	"k8s.io/klog"

	"github.com/joyrex2001/kubedock/internal/model/types"
)

// AutoRemoveAttachGrace is how long an exited container with AutoRemove
// set is kept while a client is still attached and reading its output.
var AutoRemoveAttachGrace = 10 * time.Second

// RemoveContainer deletes the container from kubernetes and the database.
func RemoveContainer(cr *ContextRouter, tainr *types.Container) error {
	tainr.Lock()
	defer tainr.Unlock()
	if tainr.Removed {
		return fmt.Errorf("container %s not found", tainr.ID)
	}

	tainr.SignalDetach()
	tainr.SignalStop()

	// also for a container that was stopped or killed: the request that ended
	// it deletes its kubernetes objects, but when that failed it only warned,
	// and a remove is the last chance to take them with the container
	if err := cr.Backend.DeleteContainer(tainr); err != nil {
		klog.Warningf("error while deleting k8s container: %s", err)
	}
	PublishDie(cr, tainr)

	if err := cr.DB.DeleteContainer(tainr); err != nil {
		return err
	}
	tainr.Removed = true
	return nil
}

// scheduleAutoRemove removes an AutoRemove container once its run has
// ended, after the attach grace, without waiting for a wait with
// condition removed: a client that never calls it, or leaves before it,
// would otherwise leave the container behind until the reaper runs.
// Called when the end of a run is first seen, so the run is captured and
// a restart during the grace keeps the new run.
func scheduleAutoRemove(cr *ContextRouter, tainr *types.Container) {
	if !tainr.AutoRemove || cr == nil || cr.DB == nil || cr.Backend == nil {
		return
	}
	st := tainr.GetStatus()
	run := st.Run
	id := tainr.ID
	go func() {
		if !st.Finished.IsZero() {
			if d := time.Until(st.Finished.Add(AutoRemoveAttachGrace)); d > 0 {
				time.Sleep(d)
			}
		} else {
			time.Sleep(AutoRemoveAttachGrace)
		}
		cur, err := cr.DB.GetContainer(id)
		if err != nil {
			return
		}
		if !cur.AutoRemove {
			return
		}
		st := cur.GetStatus()
		exited := st.Completed || st.Stopped || st.Killed || (st.Failed && !st.Running)
		if st.Run != run || st.Running || !exited {
			return
		}
		if err := RemoveContainer(cr, cur); err != nil {
			klog.Warningf("error auto-removing container %s: %s", cur.ShortID, err)
		}
	}()
}
