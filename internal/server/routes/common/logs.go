package common

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"k8s.io/klog"

	"github.com/joyrex2001/kubedock/internal/backend"
	"github.com/joyrex2001/kubedock/internal/server/httputil"
)

// watchHangup ends a log stream when the client hangs up. The log read blocks,
// and net/http no longer watches a connection that was hijacked, so a client
// that leaves during a quiet stretch of output would keep its goroutine and
// its kubernetes log stream until the container itself stops. Read the input of
// the connection, which a log stream never uses, until it breaks.
// An input that only ends is not a hangup: a client that has no input to send
// shuts down its side of the connection and stays to read the output, as docker
// run without -i does. Ending the stream on that would swallow all output of
// such a run. A client that is really gone breaks a write of the log copy, or
// resets the connection, which is what ends the stream here.
func watchHangup(in io.ReadCloser, cancel func()) {
	go func() {
		buf := make([]byte, 1)
		for {
			if _, err := in.Read(buf); err != nil {
				if err == io.EOF {
					return
				}
				_ = in.Close()
				cancel()
				return
			}
		}
	}()
}

// ContainerLogs - get container logs.
// https://docs.docker.com/engine/api/v1.41/#operation/ContainerLogs
// POST "/containers/:id/logs"
func ContainerLogs(cr *ContextRouter, c *gin.Context) {
	id := c.Param("id")
	// TODO: implement until

	tainr, err := cr.DB.GetContainer(id)
	if err != nil {
		httputil.Error(c, http.StatusNotFound, err)
		return
	}

	// a container that failed to start but has a pod running is only
	// marked running by a check, so one is made before answering
	UpdateContainerStatus(c.Request.Context(), cr, tainr)
	if st := tainr.GetStatus(); !st.Running && !st.Completed {
		httputil.Error(c, http.StatusNotFound, fmt.Errorf("container %s is not running", tainr.ShortID))
		return
	}

	r := c.Request
	w := c.Writer
	w.WriteHeader(http.StatusOK)

	follow, _ := strconv.ParseBool(c.Query("follow"))
	tailLines, _ := parseUint64(c.Query("tail"))
	sinceTime, _ := parseUnix(c.Query("since"))
	timestamps, _ := strconv.ParseBool(c.Query("timestamps"))

	logOpts := backend.LogOptions{
		Follow:     follow,
		SinceTime:  sinceTime,
		Timestamps: timestamps,
		TailLines:  tailLines,
	}

	if !follow {
		stop := make(chan struct{}, 1)
		// not the context of the request either: net/http cancels it when
		// the input of the connection ends, which a client that has
		// nothing to send does right away
		if err := cr.Backend.GetLogs(context.Background(), tainr, &logOpts, stop, w); err != nil {
			httputil.Error(c, http.StatusInternalServerError, err)
			return
		}
		close(stop)
		return
	}

	in, out, err := httputil.HijackConnection(w)
	if err != nil {
		klog.Errorf("error during hijack connection: %s", err)
		return
	}
	defer httputil.CloseStreams(in, out)
	defer in.Close() // net/http forgot this connection when it was hijacked
	httputil.UpgradeConnection(r, out)

	stop := make(chan struct{}, 1)
	tainr.AddStopChannel(stop)
	defer tainr.RemoveStopChannel(stop)

	// not the context of the request: net/http cancels it when the input of
	// the connection ends, and a client that has no input to send ends it and
	// stays to read, as above. What ends the stream is the hangup below.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	watchHangup(in, cancel)

	if err := cr.Backend.GetLogs(ctx, tainr, &logOpts, stop, out); err != nil {
		klog.V(3).Infof("error retrieving logs: %s", err)
		return
	}
}

// Parses the input expecting an uint64 number as a string.
func parseUint64(input string) (*uint64, error) {
	num, err := strconv.ParseUint(input, 10, 32)
	if err != nil {
		return nil, err
	}
	return &num, nil
}

// Parses the input expecting a string representing number of seconds since the Epoch.
func parseUnix(input string) (*time.Time, error) {
	num, err := strconv.ParseInt(input, 10, 32)
	if err != nil {
		return nil, err
	}
	result := time.Unix(num, 0)
	return &result, nil
}
