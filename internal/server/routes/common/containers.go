package common

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"k8s.io/klog"

	"github.com/joyrex2001/kubedock/internal/backend"
	"github.com/joyrex2001/kubedock/internal/events"
	"github.com/joyrex2001/kubedock/internal/model/types"
	"github.com/joyrex2001/kubedock/internal/server/httputil"
)

// LockContainer locks the given container (see types.Container.Lock). If the
// container was removed while the request waited for the lock, it responds
// with a 404 and returns false; otherwise the caller must Unlock it.
func LockContainer(c *gin.Context, tainr *types.Container) bool {
	tainr.Lock()
	if tainr.Removed {
		tainr.Unlock()
		httputil.Error(c, http.StatusNotFound, fmt.Errorf("container %s not found", tainr.ID))
		return false
	}
	return true
}

// ContainerStart - start a container.
// https://docs.docker.com/engine/api/v1.41/#operation/ContainerStart
// https://docs.podman.io/en/latest/_static/api.html?version=v4.2#tag/containers/operation/ContainerStartLibpod
// POST "/containers/:id/start"
// POST "/libpod/containers/:id/start"
func ContainerStart(cr *ContextRouter, c *gin.Context) {
	id := c.Param("id")
	tainr, err := cr.DB.GetContainer(id)
	if err != nil {
		httputil.Error(c, http.StatusNotFound, err)
		return
	}
	if !LockContainer(c, tainr) {
		return
	}
	defer tainr.Unlock()
	if st := tainr.GetStatus(); !st.Running && !st.Completed {
		if err := StartContainer(cr, tainr); err != nil {
			httputil.Error(c, http.StatusInternalServerError, err)
			return
		}
	} else {
		klog.Warningf("container %s already running", id)
	}

	PublishContainerEvent(cr, tainr, events.Start)

	c.Writer.WriteHeader(http.StatusNoContent)
}

// ContainerRestart - restart a container.
// https://docs.docker.com/engine/api/v1.41/#operation/ContainerRestart
// https://docs.podman.io/en/latest/_static/api.html?version=v4.2#tag/containers/operation/ContainerRestartLibpod
// POST "/containers/:id/restart"
// POST "/libpod/containers/:id/restart"
func ContainerRestart(cr *ContextRouter, c *gin.Context) {
	id := c.Param("id")
	tainr, err := cr.DB.GetContainer(id)
	if err != nil {
		httputil.Error(c, http.StatusNotFound, err)
		return
	}
	if !LockContainer(c, tainr) {
		return
	}
	defer tainr.Unlock()

	ts := c.Query("t")
	t, _ := strconv.Atoi(ts)
	if t > 0 {
		time.Sleep(time.Duration(t) * time.Second)
	}

	deleted, err := cr.Backend.WatchDeleteContainer(tainr)
	if err != nil {
		klog.Warningf("error while watching k8s container delete: %s", err)
	}

	if err := cr.Backend.DeleteContainer(tainr); err != nil {
		klog.Warningf("error while deleting k8s container: %s", err)
	}
	tainr.SignalDetach()
	tainr.SignalStop()

	tainr.LockStatus()
	tainr.Running = false
	tainr.Completed = false
	tainr.Stopped = true
	tainr.UnlockStatus()

	if err := cr.DB.SaveContainer(tainr); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err)
		return
	}

	// without a watch, the start still waits for a pod that is being
	// deleted (createPod)
	if deleted != nil {
		<-deleted
	}

	if err := StartContainer(cr, tainr); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err)
		return
	}

	c.Writer.WriteHeader(http.StatusNoContent)
}

// ContainerStop - stop a container.
// https://docs.docker.com/engine/api/v1.41/#operation/ContainerStop
// https://docs.podman.io/en/latest/_static/api.html?version=v4.2#tag/containers/operation/ContainerStopLibpod
// POST "/containers/:id/stop"
// POST "/libpod/containers/:id/stop"
func ContainerStop(cr *ContextRouter, c *gin.Context) {
	id := c.Param("id")
	tainr, err := cr.DB.GetContainer(id)
	if err != nil {
		httputil.Error(c, http.StatusNotFound, err)
		return
	}
	if !LockContainer(c, tainr) {
		return
	}
	defer tainr.Unlock()

	tainr.SignalDetach()
	tainr.SignalStop()

	if st := tainr.GetStatus(); !st.Stopped && !st.Killed {
		if err := cr.Backend.DeleteContainer(tainr); err != nil {
			klog.Warningf("error while deleting k8s container: %s", err)
		}
	}

	tainr.LockStatus()
	tainr.Running = false
	tainr.Completed = false
	tainr.Stopped = true
	tainr.UnlockStatus()

	if err := cr.DB.SaveContainer(tainr); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err)
		return
	}

	PublishDie(cr, tainr)

	c.Writer.WriteHeader(http.StatusNoContent)
}

// ContainerKill - kill a container.
// https://docs.docker.com/engine/api/v1.41/#operation/ContainerKill
// https://docs.podman.io/en/latest/_static/api.html?version=v4.2#tag/containers/operation/ContainerKillLibpod
// POST "/containers/:id/kill"
// POST "/libpod/containers/:id/kill"
func ContainerKill(cr *ContextRouter, c *gin.Context) {
	id := c.Param("id")
	tainr, err := cr.DB.GetContainerByNameOrID(id)
	if err != nil {
		httputil.Error(c, http.StatusNotFound, err)
		return
	}

	signal := strings.ToLower(c.Query("signal"))

	valid := map[string]bool{
		"kil":  true,
		"term": true,
		"quit": true,
		"int":  true,
	}

	if signal != "" && !valid[signal] {
		klog.Infof("ignoring signal %s", signal)
		c.Writer.WriteHeader(http.StatusNoContent)
		return
	}

	if !LockContainer(c, tainr) {
		return
	}
	defer tainr.Unlock()

	tainr.SignalDetach()
	tainr.SignalStop()

	if st := tainr.GetStatus(); !st.Stopped && !st.Killed {
		if err := cr.Backend.DeleteContainer(tainr); err != nil {
			klog.Warningf("error while deleting k8s container: %s", err)
		}
	}

	tainr.LockStatus()
	tainr.Killed = true
	tainr.Running = false
	tainr.Completed = false
	tainr.UnlockStatus()

	if err := cr.DB.SaveContainer(tainr); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err)
		return
	}

	PublishDie(cr, tainr)

	c.Writer.WriteHeader(http.StatusNoContent)
}

// ContainerAttach - attach to a container to read its output or send input.
// https://docs.docker.com/engine/api/v1.41/#operation/ContainerAttach
// https://docs.podman.io/en/latest/_static/api.html?version=v4.2#tag/containers/operation/ContainerAttachLibpod
// POST "/containers/:id/attach"
// POST "/libpod/containers/:id/attach"
func ContainerAttach(cr *ContextRouter, c *gin.Context) {
	id := c.Param("id")
	tainr, err := cr.DB.GetContainerByNameOrID(id)
	if err != nil {
		httputil.Error(c, http.StatusNotFound, err)
		return
	}

	// Fallback on settings when container is created
	stdinParam, _ := strconv.ParseBool(c.Query("stdin"))
	stdin := tainr.OpenStdin || stdinParam
	stdout, _ := strconv.ParseBool(c.Query("stdout"))
	stderr, _ := strconv.ParseBool(c.Query("stderr"))
	stream, _ := strconv.ParseBool(c.Query("stream"))
	// TTY is not a query param available in the containerAttachRequest so it is retrieved from the containerCreate req
	tty := tainr.Tty

	if !stream {
		c.Writer.WriteHeader(http.StatusNoContent)
		return
	}

	if !LockContainer(c, tainr) {
		return
	}
	started := false
	if st := tainr.GetStatus(); !st.Running && !st.Completed {
		if err := StartContainer(cr, tainr); err != nil {
			tainr.Unlock()
			httputil.Error(c, http.StatusInternalServerError, err)
			return
		}
		started = true
	}
	tainr.Unlock()

	r := c.Request
	w := c.Writer
	w.WriteHeader(http.StatusOK)

	in, out, err := httputil.HijackConnection(w)
	if err != nil {
		klog.Errorf("error during hijack connection: %s", err)
		return
	}
	// net/http forgot this connection when it was hijacked: this request is
	// the only thing that can release it, and closing it also ends the stdin
	// copy. Half-close first so the client reads what is already written,
	// then drain what was sent but never read: a full close with unread
	// input resets the connection and discards that output.
	defer func() {
		httputil.CloseStreams(in, out)
		if d, ok := in.(interface{ SetReadDeadline(time.Time) error }); ok {
			_ = d.SetReadDeadline(time.Now().Add(time.Second))
		}
		_, _ = io.Copy(io.Discard, in)
		_ = in.Close()
	}()
	httputil.UpgradeConnection(r, out)

	stop := make(chan struct{}, 1)
	tainr.AddAttachChannel(stop)
	defer tainr.RemoveAttachChannel(stop)

	defer PublishContainerEvent(cr, tainr, events.Detach)
	// unless a detach, stop or remove ended the stream, it ended because the
	// container exited: publish its die event
	stopped := false
	defer func() {
		if !stopped {
			go waitExit(cr, tainr)
		}
	}()

	// The output of an attach does not live and die with its request: net/http
	// cancels the context of a request as soon as the input of its connection
	// ends, and a client that has nothing to send ends its input right away, so
	// inheriting that context would drop the output of every docker run without
	// -i. What ends these reads is a detach, a stop, a broken connection, or the
	// end of this handler.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// A container that was already running when this request came in can have
	// exited before the attach: kubernetes does not attach to a container that
	// has terminated, it answers with an error and no output, so what the
	// container produced is read from its logs instead. A container started by
	// this request is not read: it did not exist a moment ago.
	if !started {
		// the request context above would already be cancelled by the
		// time this runs, and the check would be skipped with it
		UpdateContainerStatus(ctx, cr, tainr)
	}
	// A container that has ended cannot be attached to: kubernetes refuses an
	// attach of a container that has terminated, answering with an error and no
	// output, so what it did produce is read from its logs. A Failed that
	// still runs was set by a check that could not read the pod, not by the
	// run, so the container is still live and the attach goes to it.
	if st := tainr.GetStatus(); st.Completed || st.Stopped || (st.Failed && !st.Running) || st.Killed {
		// nothing here reads the input of the connection, so it can as well
		// watch the client leave; where the input goes to the container, as in
		// the attach below, reading it would steal that input
		watchHangup(in, cancel)
		logOpts := backend.LogOptions{Follow: true}
		if !started {
			// of a container this request did not start, only the tail is of
			// interest; a container it did start is new and cannot have much
			count := uint64(100)
			logOpts.TailLines = &count
		}
		if tty {
			if err := cr.Backend.GetLogsRaw(ctx, tainr, &logOpts, stop, out); err != nil {
				klog.V(3).Infof("error retrieving logs: %s", err)
			}
		} else {
			if err := cr.Backend.GetLogs(ctx, tainr, &logOpts, stop, out); err != nil {
				klog.V(3).Infof("error retrieving logs: %s", err)
			}
		}
		select {
		case <-stop:
			stopped = true
		default:
		}
		return
	}

	// A kubernetes attach only streams the output that is written after it
	// connects, so the output of a container that this request started is read
	// from its logs first, as a preamble. The logs of a container are one
	// stream, so those frames cannot tell stdout from stderr: the attach below
	// carries the two apart, which is why the logs are only the preamble and
	// not the stream. What a container writes between the preamble and the
	// attach is the price of the two, and is a window of one request.
	if started && (!stdin || !tty) {
		logOpts := backend.LogOptions{}
		var err error
		if tty {
			err = cr.Backend.GetLogsRaw(ctx, tainr, &logOpts, stop, out)
		} else {
			err = cr.Backend.GetLogs(ctx, tainr, &logOpts, stop, out)
		}
		if err != nil {
			klog.V(3).Infof("error retrieving the output before the attach: %s", err)
		}
	}

	attachDone := make(chan struct{}, 1)

	// Start streaming to/from the container
	go func() {
		defer close(attachDone)
		err := cr.Backend.AttachContainer(
			tainr,
			func() io.Reader {
				if stdin {
					return in
				}
				return nil
			}(),
			func() io.Writer {
				if stdout {
					return out
				}
				return nil
			}(),
			func() io.Writer {
				if stderr {
					// Docker expects stderr merged if TTY is enabled
					if tty {
						return out
					}
					return out // or multiplex if you implement it separately
				}
				return nil
			}(),
			tty,
		)
		if err != nil {
			// a container that ended before this attach connected refuses it,
			// which is ordinary here: its output was already read as the
			// preamble, so this is not worth an error of its own
			klog.V(3).Infof("attach error: %v", err)
		}
	}()

	// Wait until container detach or attach completes
	select {
	case <-stop:
		stopped = true
		klog.Infof("detach signal received for container %s", tainr.ID)
	case <-attachDone:
		klog.Infof("attach session finished for container %s", tainr.ID)
	}
}

// ContainerResize - resize the tty for a container.
// https://docs.docker.com/engine/api/v1.41/#operation/ContainerResize
// https://docs.podman.io/en/latest/_static/api.html?version=v4.2#tag/containers/operation/ContainerResizeLibpod
// POST "/containers/:id/rezise"
// POST "/libpod/containers/:id/rezise"
func ContainerResize(cr *ContextRouter, c *gin.Context) {
	id := c.Param("id")
	_, err := cr.DB.GetContainerByNameOrID(id)
	if err != nil {
		httputil.Error(c, http.StatusNotFound, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{})
}

// ContainerRename - rename a container.
// https://docs.docker.com/engine/api/v1.41/#tag/Container/operation/ContainerRename
// https://docs.podman.io/en/latest/_static/api.html?version=v4.2#tag/containers/operation/ContainerRenameLibpod
// GET "/containers/:id/rename"
// GET "/libpod/containers/:id/rename"
func ContainerRename(cr *ContextRouter, c *gin.Context) {
	id := c.Param("id")
	tainr, err := cr.DB.GetContainerByNameOrID(id)
	if err != nil {
		httputil.Error(c, http.StatusNotFound, err)
		return
	}
	if !LockContainer(c, tainr) {
		return
	}
	defer tainr.Unlock()
	name := c.Query("name")
	if _, err := cr.DB.GetContainerByName(name); err == nil {
		httputil.Error(c, http.StatusConflict, fmt.Errorf("name `%s` already in used", name))
		return
	}
	tainr.Name = name
	if err := cr.DB.SaveContainer(tainr); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err)
		return
	}
	c.Writer.WriteHeader(http.StatusNoContent)
}
