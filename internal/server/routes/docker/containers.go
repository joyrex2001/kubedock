package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"k8s.io/klog"

	"github.com/joyrex2001/kubedock/internal/events"
	"github.com/joyrex2001/kubedock/internal/model/types"
	"github.com/joyrex2001/kubedock/internal/server/filter"
	"github.com/joyrex2001/kubedock/internal/server/httputil"
	"github.com/joyrex2001/kubedock/internal/server/routes/common"
)

// ContainerCreate - create a container.
// https://docs.docker.com/engine/api/v1.41/#operation/ContainerCreate
// POST "/containers/create"
func ContainerCreate(cr *common.ContextRouter, c *gin.Context) {
	in, err := getContainerCreateRequest(c, cr)
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, err)
		return
	}

	mounts := []types.Mount{}
	for _, m := range in.HostConfig.Mounts {
		if m.Type != "bind" && m.Type != "volume" {
			klog.Infof("mount '%s:%s' with type '%s' not supported, ignoring", m.Source, m.Target, m.Type)
			continue
		}
		mounts = append(mounts, types.Mount{
			Type:     m.Type,
			Source:   m.Source,
			Target:   m.Target,
			ReadOnly: m.ReadOnly,
		})
	}

	tainr := &types.Container{
		Name:         in.Name,
		Hostname:     in.Hostname,
		Image:        in.Image,
		Entrypoint:   in.Entrypoint,
		Cmd:          in.Cmd,
		Env:          in.Env,
		ExposedPorts: in.ExposedPorts,
		ImagePorts:   map[string]interface{}{},
		Labels:       in.Labels,
		Binds:        in.HostConfig.Binds,
		Mounts:       mounts,
		PreArchives:  []types.PreArchive{},
		Tty:          in.TTY,
		OpenStdin:    in.OpenStdin,
		StdinOnce:    in.StdinOnce,
		AutoRemove:   in.HostConfig.AutoRemove,
	}

	if img, err := cr.DB.GetImageByNameOrID(in.Image); err != nil {
		klog.Warningf("unable to fetch image details: %s", err)
	} else {
		for pp := range img.ExposedPorts {
			tainr.ImagePorts[pp] = pp
		}
	}

	for dst, ports := range in.HostConfig.PortBindings {
		for _, src := range ports {
			if err := tainr.AddHostPort(src.HostPort, dst); err != nil {
				httputil.Error(c, http.StatusInternalServerError, err)
				return
			}
		}
	}

	net := in.HostConfig.NetworkMode
	if net != "" && net != "default" {
		klog.V(5).Infof("NetworkMode != '', connecting container to network: %s", net)
		netw, err := cr.DB.GetNetworkByNameOrID(net)
		if err != nil {
			httputil.Error(c, http.StatusInternalServerError, err)
			return
		}
		tainr.ConnectNetwork(netw.ID)
	}

	for _, endp := range in.NetworkConfig.EndpointsConfig {
		addNetworkAliases(tainr, endp)
		if endp.NetworkID != "" {
			netw, err := cr.DB.GetNetworkByNameOrID(endp.NetworkID)
			if err != nil {
				httputil.Error(c, http.StatusInternalServerError, err)
				return
			}
			tainr.ConnectNetwork(netw.ID)
		}
	}

	if len(tainr.Networks) == 0 {
		netw, err := cr.DB.GetNetworkByName("bridge")
		if err != nil {
			httputil.Error(c, http.StatusInternalServerError, err)
			return
		}
		tainr.ConnectNetwork(netw.ID)
	}

	// docker creates the volumes that a container mounts, so that they can
	// be listed and removed through the volume api
	for _, mount := range tainr.GetNamedVolumes() {
		name := mount.Source
		if name == "" {
			continue
		}
		if _, err := cr.DB.GetVolume(name); err != nil {
			if err := cr.DB.SaveVolume(&types.Volume{Name: name}); err != nil {
				httputil.Error(c, http.StatusInternalServerError, err)
				return
			}
		}
	}

	if err := cr.DB.SaveContainer(tainr); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err)
		return
	}

	common.PublishContainerEvent(cr, tainr, events.Create)

	c.JSON(http.StatusCreated, gin.H{
		"Id":       tainr.ID,
		"Warnings": []string{},
	})
}

// getContainerCreateRequest converts the request body into a ContainerCreateRequest
func getContainerCreateRequest(c *gin.Context, cr *common.ContextRouter) (*ContainerCreateRequest, error) {
	in := &ContainerCreateRequest{}
	if err := json.NewDecoder(c.Request.Body).Decode(&in); err != nil {
		return nil, err
	}

	if in.Name == "" {
		in.Name = c.Query("name")
	}

	if in.Labels == nil {
		in.Labels = map[string]string{}
	}

	if _, ok := in.Labels[types.LabelRunasUser]; !ok && cr.Config.RunasUser != "" {
		in.Labels[types.LabelRunasUser] = cr.Config.RunasUser
	}
	if in.User != "" {
		// The User defined in HTTP request takes precedence over the cli and label.
		in.Labels[types.LabelRunasUser] = in.User
	}
	if _, ok := in.Labels[types.LabelNamePrefix]; !ok && cr.Config.NamePrefix != "" {
		in.Labels[types.LabelNamePrefix] = cr.Config.NamePrefix
	}
	if _, ok := in.Labels[types.LabelRequestCPU]; !ok && cr.Config.RequestCPU != "" {
		in.Labels[types.LabelRequestCPU] = cr.Config.RequestCPU
	}
	if _, ok := in.Labels[types.LabelRequestMemory]; !ok && cr.Config.RequestMemory != "" {
		in.Labels[types.LabelRequestMemory] = cr.Config.RequestMemory
	}
	if _, ok := in.Labels[types.LabelRequestEphemeralStorage]; !ok && cr.Config.RequestEphemeralStorage != "" {
		in.Labels[types.LabelRequestEphemeralStorage] = cr.Config.RequestEphemeralStorage
	}
	if _, ok := in.Labels[types.LabelPullPolicy]; !ok && cr.Config.PullPolicy != "" {
		in.Labels[types.LabelPullPolicy] = cr.Config.PullPolicy
	}
	if _, ok := in.Labels[types.LabelNodeSelector]; !ok && cr.Config.NodeSelector != "" {
		in.Labels[types.LabelNodeSelector] = cr.Config.NodeSelector
	}
	if _, ok := in.Labels[types.LabelActiveDeadlineSeconds]; !ok && cr.Config.ActiveDeadlineSeconds >= 0 {
		in.Labels[types.LabelActiveDeadlineSeconds] = fmt.Sprintf("%d", cr.Config.ActiveDeadlineSeconds)
	}
	if in.HostConfig.Memory != 0 && !cr.Config.IgnoreContainerMemory {
		mem := fmt.Sprintf("%d", in.HostConfig.Memory)
		if cr.Config.MemoryAsLimit {
			// what the container asked for becomes its cap as well, so that it
			// can not grow past the memory it declared
			mem = mem + "," + mem
		}
		in.Labels[types.LabelRequestMemory] = mem
	}
	if in.HostConfig.NanoCpus != 0 {
		in.Labels[types.LabelRequestCPU] = fmt.Sprintf("%dn", in.HostConfig.NanoCpus)
	}
	in.Labels[types.LabelServiceAccount] = cr.Config.ServiceAccount
	return in, nil
}

var (
	// waitInterval is the interval at which ContainerWait polls the container state.
	waitInterval = time.Second
	// autoRemoveAttachGrace is how long an exited container with AutoRemove
	// set is kept while a client is still attached and reading its output.
	autoRemoveAttachGrace = 10 * time.Second
)

// ContainerWait - Block until a container stops, then returns the exit code.
// The status and headers are sent immediately; the body follows when the
// wait condition is met.
// https://docs.docker.com/engine/api/v1.44/#tag/Container/operation/ContainerWait
// POST "/containers/:id/wait"
func ContainerWait(cr *common.ContextRouter, c *gin.Context) {
	id := c.Param("id")
	tainr, err := cr.DB.GetContainerByNameOrID(id)
	if err != nil {
		httputil.Error(c, http.StatusNotFound, err)
		return
	}
	cond := c.DefaultQuery("condition", "not-running")
	if cond != "not-running" && cond != "next-exit" && cond != "removed" {
		httputil.Error(c, http.StatusBadRequest, fmt.Errorf("invalid condition: %s", cond))
		return
	}

	w := c.Writer
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	w.Flush()

	ticker := time.NewTicker(waitInterval)
	defer ticker.Stop()
	for {
		cur, err := cr.DB.GetContainer(tainr.ID)
		if err != nil {
			break
		}
		tainr = cur
		common.UpdateContainerStatus(c.Request.Context(), cr, tainr)
		if waitConditionMet(cr, tainr, cond) {
			break
		}
		select {
		case <-c.Request.Context().Done():
			return
		case <-ticker.C:
		}
	}

	st := tainr.GetStatus()
	res := gin.H{"StatusCode": st.ExitCode}
	if st.Failed {
		res["Error"] = gin.H{"Message": "container failed"}
	}
	if err := json.NewEncoder(w).Encode(res); err != nil {
		klog.Warningf("error writing wait response: %s", err)
	}
}

// waitConditionMet will return true if the given wait condition is met for
// the container. A container that already exited also meets next-exit, as
// kubedock starts the container on attach, before the client calls wait.
// With condition removed, an exited container with AutoRemove set is removed
// once attached clients have read its output.
func waitConditionMet(cr *common.ContextRouter, tainr *types.Container, cond string) bool {
	st := tainr.GetStatus()
	// a Failed that still runs was set by a check that could not read the
	// pod, not by the run, so it does not end the container yet
	exited := st.Completed || st.Stopped || st.Killed || (st.Failed && !st.Running)
	running := st.Running
	finished := st.Finished
	switch cond {
	case "not-running":
		return exited || !running
	case "next-exit":
		return exited
	}
	attached := tainr.HasAttachChannels() && time.Since(finished) < autoRemoveAttachGrace
	if exited && tainr.AutoRemove && !attached {
		if err := removeContainer(cr, tainr); err != nil {
			klog.Warningf("error auto-removing container %s: %s", tainr.ShortID, err)
		}
	}
	return false
}

// ContainerDelete - remove a container.
// https://docs.docker.com/engine/api/v1.41/#operation/ContainerDelete
// DELETE "/containers/:id"
func ContainerDelete(cr *common.ContextRouter, c *gin.Context) {
	id := c.Param("id")
	tainr, err := cr.DB.GetContainerByNameOrID(id)
	if err != nil {
		httputil.Error(c, http.StatusNotFound, err)
		return
	}

	if err := removeContainer(cr, tainr); err != nil {
		httputil.Error(c, http.StatusNotFound, err)
		return
	}

	c.Writer.WriteHeader(http.StatusNoContent)
}

// removeContainer will delete the container from kubernetes and the database.
func removeContainer(cr *common.ContextRouter, tainr *types.Container) error {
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
	common.PublishDie(cr, tainr)

	if err := cr.DB.DeleteContainer(tainr); err != nil {
		return err
	}
	tainr.Removed = true
	return nil
}

// ContainerInfo - return low-level information about a container.
// https://docs.docker.com/engine/api/v1.41/#operation/ContainerInspect
// GET "/containers/:id/json"
func ContainerInfo(cr *common.ContextRouter, c *gin.Context) {
	id := c.Param("id")
	tainr, err := cr.DB.GetContainerByNameOrID(id)
	if err != nil {
		httputil.Error(c, http.StatusNotFound, err)
		return
	}
	c.JSON(http.StatusOK, getContainerInfo(c.Request.Context(), cr, tainr, true))
}

// ContainerList - returns a list of containers.
// https://docs.docker.com/engine/api/v1.41/#operation/ContainerList
// GET "/containers/json"
func ContainerList(cr *common.ContextRouter, c *gin.Context) {
	filtr, err := filter.New(c.Query("filters"))
	if err != nil {
		klog.V(5).Infof("unsupported filter: %s", err)
	}

	tainrs, err := cr.DB.GetContainers()
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, err)
		return
	}

	res := []gin.H{}
	for _, tainr := range tainrs {
		if filtr.Match(tainr) {
			res = append(res, getContainerInfo(c.Request.Context(), cr, tainr, false))
		}
	}
	c.JSON(http.StatusOK, res)
}

// getContainerInfo will return a gin.H containing the details of the
// given container.
func getContainerInfo(ctx context.Context, cr *common.ContextRouter, tainr *types.Container, detail bool) gin.H {
	errstr := ""
	netws, err := cr.DB.GetNetworksByIDs(tainr.GetNetworks())
	if err != nil {
		errstr += err.Error()
	}
	netdtl := gin.H{}
	for _, netw := range netws {
		netdtl[netw.Name] = gin.H{
			"NetworkID": netw.ID,
			"Aliases":   tainr.NetworkAliases,
			"IPAddress": "127.0.0.1",
		}
	}
	mounts := []gin.H{}
	for _, m := range tainr.Mounts {
		mounts = append(mounts, gin.H{
			"Source":   m.Source,
			"Target":   m.Target,
			"Type":     m.Type,
			"ReadOnly": m.ReadOnly,
		})
	}
	names := getContainerNames(tainr)
	res := gin.H{
		"Id":    tainr.ID,
		"Name":  names[0],
		"Image": tainr.Image,
		"Names": names,
		"NetworkSettings": gin.H{
			"IPAddress": "127.0.0.1",
			"Networks":  netdtl,
			"Ports":     getNetworkSettingsPorts(cr, tainr),
		},
		"HostConfig": gin.H{
			"NetworkMode": "bridge",
			"LogConfig": gin.H{
				"Type":   "json-file",
				"Config": gin.H{},
			},
			"Mounts": mounts,
		},
	}
	// without the watch, nothing else keeps the status of a container
	// current, so a list polls it like the libpod one does
	if detail || !cr.Watching() {
		common.UpdateContainerStatus(ctx, cr, tainr)
	}
	st := tainr.GetStatus()
	if detail {
		res["State"] = gin.H{
			"Health": gin.H{
				"Status": st.StatusString(),
			},
			"Running":    st.Running,
			"Status":     st.StateString(),
			"Paused":     false,
			"Restarting": false,
			"OOMKilled":  false,
			"Dead":       st.Failed,
			"StartedAt":  tainr.Created.Format("2006-01-02T15:04:05Z"),
			"FinishedAt": st.Finished.Format("2006-01-02T15:04:05Z"),
			"ExitCode":   st.ExitCode,
			"Error":      errstr,
		}
		res["Config"] = gin.H{
			"Image":        tainr.Image,
			"Labels":       tainr.Labels,
			"Env":          tainr.Env,
			"Cmd":          tainr.Cmd,
			"Hostname":     "localhost",
			"ExposedPorts": getConfigExposedPorts(cr, tainr),
			"Tty":          false,
			"OpenStdin":    tainr.OpenStdin,
			"StdinOnce":    tainr.StdinOnce,
		}
		res["Created"] = tainr.Created.Format("2006-01-02T15:04:05Z")
	} else {
		res["Labels"] = tainr.Labels
		res["State"] = st.StateString()
		res["Status"] = common.StatusText(st, tainr.Created)
		res["Created"] = tainr.Created.Unix()
		res["Ports"] = getContainerPorts(cr, tainr)
	}
	return res
}

// getNetworkSettingsPorts will return the available ports of the container
// as a gin.H json structure to be used in container details.
func getNetworkSettingsPorts(cr *common.ContextRouter, tainr *types.Container) gin.H {
	ports := getAvailablePorts(cr, tainr)
	res := gin.H{}
	ip := tainr.GetHostIP()
	if ip == "" {
		return res
	}
	for dst, prts := range ports {
		pp := []map[string]string{}
		done := map[int]int{}
		for _, src := range prts {
			if _, ok := done[src]; ok {
				continue
			}
			pp = append(pp, map[string]string{
				"HostIp":   ip,
				"HostPort": fmt.Sprintf("%d", src),
			})
			done[src] = 1
		}
		res[fmt.Sprintf("%d/tcp", dst)] = pp
	}
	return res
}

// getConfigExposedPorts will return the available ports of the container
// as a gin.H json structure to be used in container config details.
func getConfigExposedPorts(cr *common.ContextRouter, tainr *types.Container) gin.H {
	res := gin.H{}
	ip := tainr.GetHostIP()
	if ip == "" {
		return res
	}
	for dst := range getAvailablePorts(cr, tainr) {
		res[fmt.Sprintf("%d/tcp", dst)] = gin.H{}
	}
	return res
}

// getContainerPorts will return the available ports of the container as
// a gin.H json structure to be used in container list.
func getContainerPorts(cr *common.ContextRouter, tainr *types.Container) []map[string]interface{} {
	ports := getAvailablePorts(cr, tainr)
	res := []map[string]interface{}{}
	ip := tainr.GetHostIP()
	if ip == "" {
		return res
	}
	for dst, prts := range ports {
		done := map[int]int{}
		for _, src := range prts {
			if _, ok := done[src]; ok {
				continue
			}
			pp := map[string]interface{}{
				"IP":          ip,
				"PrivatePort": dst,
				"Type":        "tcp",
			}
			if src > 0 {
				pp["PublicPort"] = src
			}
			res = append(res, pp)
			done[src] = 1
		}
	}
	return res
}

// getAvailablePorts will return all ports that are currently available on
// the running container.
func getAvailablePorts(cr *common.ContextRouter, tainr *types.Container) map[int][]int {
	ports := map[int][]int{}
	add := func(prts map[int]int) {
		for src, dst := range prts {
			if src < 0 {
				continue
			}
			if _, ok := ports[dst]; !ok {
				ports[dst] = []int{}
			}
			ports[dst] = append(ports[dst], src)
		}
	}
	if cr.Config.PortForward || cr.Config.ReverseProxy {
		add(tainr.GetHostPorts())
		add(tainr.GetMappedPorts())
	} else {
		add(tainr.GetServicePorts())
	}
	return ports
}

// getContainerNames will list of possible names to identify the container.
func getContainerNames(tainr *types.Container) []string {
	names := []string{}
	if tainr.Name != "" {
		names = append(names, "/"+tainr.Name)
	}
	names = append(names, "/"+tainr.ID)
	names = append(names, "/"+tainr.ShortID)
	for _, alias := range tainr.NetworkAliases {
		if alias != tainr.Name {
			names = append(names, "/"+alias)
		}
	}
	return names
}
