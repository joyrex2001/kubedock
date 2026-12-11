package reaper

import (
	"time"

	"k8s.io/klog"

	"github.com/joyrex2001/kubedock/internal/model/types"
)

// CleanContainers will clean all lingering containers that are
// older than the configured keepMax duration, and stored locally
// in the in memory database.
func (in *Reaper) CleanContainers() error {
	tainrs, err := in.db.GetContainers()
	if err != nil {
		return err
	}
	for _, tainr := range tainrs {
		if tainr.Created.Before(time.Now().Add(-in.keepMax)) {
			if err := in.cleanContainer(tainr); err != nil {
				return err
			}
		}
	}
	return nil
}

// cleanContainer deletes the given container, unless a request removed it
// while the reaper waited for the lock of the container.
func (in *Reaper) cleanContainer(tainr *types.Container) error {
	tainr.Lock()
	defer tainr.Unlock()
	if tainr.Removed {
		return nil
	}
	klog.V(3).Infof("deleting container: %s", tainr.ID)
	if err := in.kub.DeleteContainer(tainr); err != nil {
		// inform only, if deleting somehow failed, the
		// CleanContainersKubernetes will pick it up anyways
		klog.Warningf("error deleting deployment: %s", err)
	}
	if err := in.db.DeleteContainer(tainr); err != nil {
		return err
	}
	tainr.Removed = true
	return nil
}

// CleanContainersKubernetes will clean all lingering containers
// that are older than the configured keepMax duration, and stored
// not stored in the local in memory database.
func (in *Reaper) CleanContainersKubernetes() error {
	return in.kub.DeleteOlderThan(in.keepMax + 15*time.Minute)
}
