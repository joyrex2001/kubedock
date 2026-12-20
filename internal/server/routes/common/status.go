package common

import (
	"context"
	"time"

	"k8s.io/klog"

	"github.com/joyrex2001/kubedock/internal/backend"
)

// WatchContainerStatus keeps the state of the containers in the database in
// step with the pods that run them. Without it, the state of a container moves
// only when a request for that container polls for it, and a request that does
// not poll, like a list of all containers, then reports a container that exited
// an hour ago as running. It returns when the given context ends, and warns
// when the pods cannot be watched at all: the requests keep polling then.
func WatchContainerStatus(ctx context.Context, cr *ContextRouter) {
	// the watch blocks until the context ends, so it is recorded as
	// running before the call and dropped again if it did not come up
	cr.SetWatching(true)
	err := cr.Backend.WatchContainers(ctx.Done(), func(id string, state backend.DeployState, exitCode int, podUID string) {
		ApplyContainerStatus(cr, id, state, exitCode, podUID)
	})
	cr.SetWatching(false)
	if err != nil {
		klog.Warningf("cannot watch the pods of containers: %s; the state of a container will follow its pod only when a request asks for it", err)
	}
}

// ApplyContainerStatus records what the pod of a container says about the
// container. It is called for every change of every pod, so it only touches
// what moved: the requests that start, stop and remove a container report its
// state themselves, and are not overruled by a pod that arrives later. A
// change of a pod that a restart already replaced is dropped: the pod name
// does not tell the two apart, the uid does.
func ApplyContainerStatus(cr *ContextRouter, id string, state backend.DeployState, exitCode int, podUID string) {
	tainr, err := cr.DB.GetContainer(id)
	if err != nil {
		return // a pod of a container this server does not know
	}
	died := func() bool {
		tainr.LockStatus()
		defer tainr.UnlockStatus()
		// a change of a pod that is not the one recorded for the current
		// run, or of a run whose pod is not recorded yet, is dropped: the
		// start itself reports the state of the pod it created
		if podUID != "" && podUID != tainr.PodUID {
			return false
		}
		// a Failed that still runs was set by a check that could not read
		// the pod, not by the run, so it does not end the container and a
		// later change of the pod still applies. The same goes for a
		// Failed that does not run: a start that failed after the pod was
		// created leaves the container exactly in that state, and the
		// pod may still exit, in which case its exit code and die event
		// must not be dropped. Only a container the requests themselves
		// ended is left alone
		ended := tainr.Completed || tainr.Stopped || tainr.Killed
		switch state {
		case backend.DeployCompleted, backend.DeployFailed:
			if ended {
				return false
			}
			tainr.ExitCode = exitCode
			tainr.Finished = time.Now()
			tainr.Completed = state == backend.DeployCompleted
			tainr.Failed = state == backend.DeployFailed
			tainr.Running = false
			return true
		case backend.DeployRunning:
			// the pod runs, so what marked it failed was a check that
			// could not read the pod, not the container, whether or not
			// the container already ran. The ended check above counts a
			// Failed that does not run as ended, so it is not used here:
			// a start that failed after the pod was created leaves the
			// container exactly in that state, and the first change of
			// the pod must be the one to pick it up again
			tainr.Failed = false
			if tainr.Completed || tainr.Stopped || tainr.Killed || tainr.Running {
				return false
			}
			tainr.Running = true
		}
		return false
	}()
	if died {
		// published outside of the handler of the informer: publishing waits
		// for every reader of the events, so one client that does not read
		// them would otherwise stop the state of every container
		go PublishDie(cr, tainr)
	}
}
