package common

import (
	"strconv"
	"strings"
	"time"

	"github.com/joyrex2001/kubedock/internal/backend"
	"github.com/joyrex2001/kubedock/internal/events"
	"github.com/joyrex2001/kubedock/internal/model/types"
)

// waitExitTries and waitExitInterval bound how long waitExit looks for the
// exit of a container; the pod status follows the end of the stream after
// a moment.
var (
	waitExitTries    = 20
	waitExitInterval = 500 * time.Millisecond
)

// PublishContainerEvent publishes an event of the container with the
// attributes that docker clients read: the labels of the container, its
// name and image, and for die its exit code. Docker Compose, for example,
// finds the service of an event in its labels.
func PublishContainerEvent(cr *ContextRouter, tainr *types.Container, action string) {
	attrs := map[string]string{}
	for k, v := range tainr.Labels {
		attrs[k] = v
	}
	attrs["name"] = strings.TrimPrefix(tainr.Name, "/")
	attrs["image"] = tainr.Image
	if action == events.Die {
		attrs["exitCode"] = strconv.Itoa(tainr.GetStatus().ExitCode)
	}
	cr.Events.Publish(tainr.ID, events.Container, action, attrs)
}

// PublishDie publishes the die event of the current run of the container,
// once: a stop, a kill, a remove and a status update can all see the end
// of the same run.
func PublishDie(cr *ContextRouter, tainr *types.Container) {
	if tainr.MarkDied() {
		PublishContainerEvent(cr, tainr, events.Die)
		scheduleAutoRemove(cr, tainr)
	}
}

// waitExit is called when an attach or log stream of the container ended
// without a detach, stop or remove: the container exited, or the client
// left. Wait until the pod says that the container exited, for a while,
// and publish its die event.
func waitExit(cr *ContextRouter, tainr *types.Container) {
	for i := 0; i < waitExitTries; i++ {
		tainr.Lock()
		st := tainr.GetStatus()
		if tainr.Removed || !st.Running || st.Completed {
			tainr.Unlock()
			return
		}
		// the status lock is not held while the pod is read: it is not
		// reentrant. The exit code comes back with the state, so the read
		// leaves the container alone
		state, code, err := cr.Backend.GetContainerStatus(tainr)
		exited := err == nil && state == backend.DeployCompleted
		if exited {
			tainr.LockStatus()
			// the run ended, so what marked it failed was a check that
			// could not read the pod, not the run itself; a status check
			// that ran during the read above may have set it
			tainr.Failed = false
			tainr.ExitCode = code
			tainr.Finished = time.Now()
			tainr.Completed = true
			tainr.Running = false
			tainr.UnlockStatus()
		}
		tainr.Unlock()
		if exited {
			PublishDie(cr, tainr)
			return
		}
		if err != nil {
			return
		}
		time.Sleep(waitExitInterval)
	}
}
