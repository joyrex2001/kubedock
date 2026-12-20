package docker

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"k8s.io/klog"

	"github.com/joyrex2001/kubedock/internal/backend"
	"github.com/joyrex2001/kubedock/internal/model/types"
	"github.com/joyrex2001/kubedock/internal/server/filter"
	"github.com/joyrex2001/kubedock/internal/server/httputil"
	"github.com/joyrex2001/kubedock/internal/server/routes/common"
)

// VolumesList - list volumes.
// https://docs.docker.com/engine/api/v1.44/#tag/Volume/operation/VolumeList
// GET "/volumes"
func VolumesList(cr *common.ContextRouter, c *gin.Context) {
	vols, err := cr.DB.GetVolumes()
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, err)
		return
	}
	filtr, err := filter.New(c.Query("filters"))
	if err != nil {
		klog.V(5).Infof("unsupported filter: %s", err)
	}
	res := []gin.H{}
	for _, vol := range vols {
		if filtr.Match(vol) {
			res = append(res, getVolumeResponse(vol))
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"Volumes":  res,
		"Warnings": []string{},
	})
}

// VolumesInfo - inspect a volume.
// https://docs.docker.com/engine/api/v1.44/#tag/Volume/operation/VolumeInspect
// GET "/volumes/:name"
func VolumesInfo(cr *common.ContextRouter, c *gin.Context) {
	vol, err := cr.DB.GetVolume(c.Param("name"))
	if err != nil {
		httputil.Error(c, http.StatusNotFound, err)
		return
	}
	c.JSON(http.StatusOK, getVolumeResponse(vol))
}

// VolumesCreate - create a volume. Creating a volume that already exists
// returns the existing volume, as docker does.
// https://docs.docker.com/engine/api/v1.44/#tag/Volume/operation/VolumeCreate
// POST "/volumes/create"
func VolumesCreate(cr *common.ContextRouter, c *gin.Context) {
	in := &VolumeCreateRequest{}
	if err := json.NewDecoder(c.Request.Body).Decode(&in); err != nil {
		httputil.Error(c, http.StatusBadRequest, err)
		return
	}
	if in.Name != "" {
		if vol, err := cr.DB.GetVolume(in.Name); err == nil {
			// the record can exist without its storage, as a container that
			// mounts a volume creates the record before it starts
			if err := cr.Backend.CreateVolume(vol.Name); err != nil {
				httputil.Error(c, http.StatusInternalServerError, err)
				return
			}
			c.JSON(http.StatusCreated, getVolumeResponse(vol))
			return
		}
	}
	vol := &types.Volume{
		Name:   in.Name,
		Labels: in.Labels,
	}
	// saved before the storage is created, as an anonymous volume gets the
	// name of its claim from here, and every one of them would otherwise ask
	// for the storage of the same nameless volume
	if err := cr.DB.SaveVolume(vol); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err)
		return
	}
	if err := cr.Backend.CreateVolume(vol.Name); err != nil {
		// do not leave a record behind for storage that was not created
		if derr := cr.DB.DeleteVolume(vol); derr != nil {
			klog.Warningf("error removing the record of volume %s: %s", vol.Name, derr)
		}
		httputil.Error(c, http.StatusInternalServerError, err)
		return
	}
	c.JSON(http.StatusCreated, getVolumeResponse(vol))
}

// VolumesDelete - remove a volume.
// https://docs.docker.com/engine/api/v1.44/#tag/Volume/operation/VolumeDelete
// DELETE "/volumes/:name"
func VolumesDelete(cr *common.ContextRouter, c *gin.Context) {
	vol, err := cr.DB.GetVolume(c.Param("name"))
	if err != nil {
		httputil.Error(c, http.StatusNotFound, err)
		return
	}
	if volumeInUse(cr, vol.Name) {
		httputil.Error(c, http.StatusConflict, fmt.Errorf("volume %s is mounted by a container", vol.Name))
		return
	}
	if err := cr.Backend.DeleteVolume(vol.Name); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err)
		return
	}
	if err := cr.DB.DeleteVolume(vol); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err)
		return
	}
	c.Writer.WriteHeader(http.StatusNoContent)
}

// VolumesPrune - Delete unused volumes. A volume that a container of this
// kubedock instance mounts counts as in use; after a restart, when the
// containers are forgotten, no volume counts as in use.
// https://docs.docker.com/engine/api/v1.44/#tag/Volume/operation/VolumePrune
// POST "/volumes/prune"
func VolumesPrune(cr *common.ContextRouter, c *gin.Context) {
	vols, err := cr.DB.GetVolumes()
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, err)
		return
	}
	filtr, err := filter.New(c.Query("filters"))
	if err != nil {
		klog.V(5).Infof("unsupported filter: %s", err)
	}
	deleted := []string{}
	for _, vol := range vols {
		if !filtr.Match(vol) {
			continue
		}
		if volumeInUse(cr, vol.Name) {
			continue
		}
		if err := cr.Backend.DeleteVolume(vol.Name); err != nil {
			klog.Warningf("error deleting storage of volume %s: %s", vol.Name, err)
			continue
		}
		if err := cr.DB.DeleteVolume(vol); err != nil {
			klog.Warningf("error deleting volume %s: %s", vol.Name, err)
			continue
		}
		deleted = append(deleted, vol.Name)
	}
	c.JSON(http.StatusOK, gin.H{
		"VolumesDeleted": deleted,
		"SpaceReclaimed": 0,
	})
}

// volumeInUse will return true if a container that this kubedock knows about
// mounts given volume. Failing to look the containers up counts as in use,
// as deleting the storage of a running container cannot be undone.
func volumeInUse(cr *common.ContextRouter, name string) bool {
	tainrs, err := cr.DB.GetContainers()
	if err != nil {
		klog.Warningf("error getting containers to check volume %s: %s", name, err)
		return true
	}
	// compare by the claim the volume is backed by, not by the name asked
	// for: names that only differ in case or in characters kubernetes drops
	// share one claim, and removing one of them would remove the storage of
	// a container mounting the other
	claim := backend.VolumeClaimName(name)
	for _, tainr := range tainrs {
		// Removed is written with the container locked, so it cannot be read
		// here without it: a remove of a container running at the same time
		// is otherwise a race on that bool
		tainr.Lock()
		removed := tainr.Removed
		mounts := tainr.GetNamedVolumes()
		tainr.Unlock()
		if removed {
			continue
		}
		for _, mount := range mounts {
			if backend.VolumeClaimName(mount.Source) == claim {
				return true
			}
		}
	}
	return false
}

// getVolumeResponse will return the docker api representation of a volume.
func getVolumeResponse(vol *types.Volume) gin.H {
	labels := vol.Labels
	if labels == nil {
		labels = map[string]string{}
	}
	return gin.H{
		"Name":       vol.Name,
		"Driver":     "local",
		"Mountpoint": "",
		"CreatedAt":  vol.Created.Format(time.RFC3339),
		"Labels":     labels,
		"Scope":      "local",
		"Options":    map[string]string{},
	}
}
