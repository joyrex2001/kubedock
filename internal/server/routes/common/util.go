package common

import (
	"context"
	"fmt"
	"time"

	kerrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/klog"

	"github.com/joyrex2001/kubedock/internal/backend"
	"github.com/joyrex2001/kubedock/internal/model/types"
)

// StartContainer will start given container and saves the appropriate state
// in the database.
func StartContainer(cr *ContextRouter, tainr *types.Container) error {
	// a new run begins here, so a status check that read the pod of the
	// previous run drops what it read instead of applying it to this one,
	// and the flags that ended the previous run do not carry over: a
	// Completed from it would keep every check from looking at this run,
	// and a new run has not ended, so the time its predecessor ended is
	// neither the age of this one nor a finish time (docker answers the
	// zero time for a container that runs). The pod of this run is not
	// known yet either: a change of the pod that a restart replaced must
	// not be applied to it, so the uid of the old pod is dropped and the
	// watch only applies changes once the new pod is recorded
	tainr.LockStatus()
	tainr.Run++
	tainr.ExitCode = 0
	tainr.Finished = time.Time{}
	tainr.Completed = false
	tainr.Stopped = false
	tainr.Killed = false
	tainr.Failed = false
	tainr.PodUID = ""
	tainr.UnlockStatus()
	tainr.ResetDied()
	state, err := cr.Backend.StartContainer(tainr)
	if err != nil {
		// the start did not succeed, so the container does not run: a pod
		// that a watch saw running during the start must not leave it
		// marked running with a Failed set, which no wait would ever end.
		// A pod that keeps running is picked up by the next check
		tainr.LockStatus()
		tainr.Running = false
		tainr.Failed = true
		tainr.UnlockStatus()
		return err
	}

	// the start did succeed, so the state follows it even when the
	// address of the pod cannot be read below
	tainr.LockStatus()
	tainr.Failed = (state == backend.DeployFailed)
	tainr.Completed = (state == backend.DeployCompleted)
	tainr.Running = (state == backend.DeployRunning)
	if tainr.Completed {
		tainr.Finished = time.Now()
	}
	tainr.UnlockStatus()
	if tainr.GetStatus().Completed {
		// the run ended during the start, before any status check or
		// attach could see it, so no die event is published for it
		scheduleAutoRemove(cr, tainr)
	}

	tainr.SetHostIP("0.0.0.0")
	if cr.Config.PortForward {
		cr.Backend.CreatePortForwards(tainr)
	} else {
		if len(tainr.GetServicePorts()) > 0 {
			ip, err := cr.Backend.GetPodIP(tainr)
			if err != nil {
				return err
			}
			tainr.SetHostIP(ip)
			if cr.Config.ReverseProxy {
				cr.Backend.CreateReverseProxies(tainr)
			}
		}
	}

	return cr.DB.SaveContainer(tainr)
}

// UpdateContainerStatus will check if the started container is finished and will
// update the container database record accordingly. Polling towards kubernetes
// is capped for the whole server: a check that does not fit the cap waits for
// its turn instead of being dropped, because a dropped check leaves the
// container running until the clients that poll harder leave a turn over,
// which a wait for its exit can wait for longer than its client waits.
func UpdateContainerStatus(ctx context.Context, cr *ContextRouter, tainr *types.Container) {
	st := tainr.GetStatus()
	// a container that failed to start may still have a pod running, so
	// it is checked as well: a check that sees the pod running picks it
	// up again, and one that finds the pod gone ends it. Only a
	// container that neither runs nor failed has nothing to check
	if st.Completed || (!st.Running && !st.Failed) {
		return
	}
	run := st.Run
	// a router built by hand, as in tests, has no limiter: an uncapped
	// check is better than a panic on the nil one
	if cr.Limiter != nil {
		if err := cr.Limiter.Wait(ctx); err != nil {
			klog.V(2).Infof("rate-limited status request for container: %s", tainr.ID)
			return
		}
	}
	// the status lock is not held while the pod is read: it is not reentrant.
	// The exit code comes back with the state, so the read leaves the
	// container alone and a restart during it cannot be given the old
	// run's code
	status, code, err := cr.Backend.GetContainerStatus(tainr)
	if err != nil {
		klog.Warningf("container status error: %s", err)
	}
	completed := status == backend.DeployCompleted
	tainr.LockStatus()
	// the check above does not hold until here: another check, or a stop, may
	// have ended the container while the pod was read, and a restart may
	// have started a new run, and this one must not then mark a container
	// that exited 0 as failed, or a fresh run as completed. A stop or a
	// kill that landed while the pod was read ends the container too, so
	// the check must not then mark it running again
	if tainr.Completed || tainr.Stopped || tainr.Killed || (!tainr.Running && !tainr.Failed) || tainr.Run != run {
		// the read returned the code with the state and stored nothing,
		// so the new run keeps whatever its own checks set
		tainr.UnlockStatus()
		return
	}
	if err != nil {
		tainr.Failed = true
		if kerrors.IsNotFound(err) || status == backend.DeployFailed {
			// the pod is gone, or it is in a state that will never
			// start, so the run is over: a Failed that still runs
			// would hang every wait on it, as no check would end it.
			// A transient read error keeps Running, so the next
			// check can still see the run going
			tainr.Running = false
		}
	} else if status == backend.DeployRunning {
		// the pod answered that its container runs, so what marked it failed
		// before was a check that could not read the pod, not the container.
		// Nothing else clears the flag: a container that stayed failed kept
		// answering Dead in the inspect and made a wait return at once
		tainr.Failed = false
	}
	if err == nil && status == backend.DeployRunning {
		// the pod runs, so what marked the container failed was a
		// check that could not read the pod, or a start that did not
		// wait for it: the run goes on. A read that errored does not
		// trust the state it came with
		tainr.Failed = false
		tainr.Running = true
	}
	if completed {
		// the run ended, so what marked it failed was a check that could
		// not read the pod, not the run itself
		tainr.Failed = false
		tainr.ExitCode = code
		tainr.Finished = time.Now()
		tainr.Completed = true
		tainr.Running = false
	}
	tainr.UnlockStatus()
	if completed {
		PublishDie(cr, tainr)
	}
}

// StatusText is the status of a container as a list spells it to a human: what
// happened to it, and how long it has been that way. The state on its own is
// the machine readable word clients filter on. It reads the status of the
// container as GetStatus read it, and the time it was created, which does not
// change after that.
func StatusText(st types.ContainerStatus, created time.Time) string {
	state := st.StateString()
	at := st.Finished
	if at.IsZero() {
		at = created
	}
	ago := time.Since(at).Truncate(time.Second)
	switch state {
	case "running":
		return fmt.Sprintf("Up %s", ago)
	case "exited":
		return fmt.Sprintf("Exited (%d) %s ago", st.ExitCode, ago)
	}
	return state
}
