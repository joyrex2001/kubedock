package common

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"strconv"

	"github.com/gin-gonic/gin"
	"k8s.io/klog"

	"github.com/joyrex2001/kubedock/internal/model/types"
	"github.com/joyrex2001/kubedock/internal/server/httputil"
	"github.com/joyrex2001/kubedock/internal/util/tar"
)

// archiveBufferSize is the buffer between a copy's request or response and
// the exec that carries it into or out of the container.
const archiveBufferSize = 64 * 1024

// PutArchive - extract an archive of files or folders to a directory in a container.
// https://docs.docker.com/engine/api/v1.41/#operation/PutContainerArchive
// https://docs.podman.io/en/latest/_static/api.html?version=v4.2#tag/containers/operation/PutContainerArchiveLibpod
// PUT "/containers/:id/archive"
// PUT "/libpod/containers/:id/archive"
func PutArchive(cr *ContextRouter, c *gin.Context) {
	id := c.Param("id")

	path := c.Query("path")
	if path == "" {
		httputil.Error(c, http.StatusBadRequest, fmt.Errorf("missing required path parameter"))
		return
	}

	ovw, _ := strconv.ParseBool(c.Query("noOverwriteDirNonDir"))
	if ovw {
		klog.Warning("noOverwriteDirNonDir is not supported, ignoring setting.")
	}

	cgid, _ := strconv.ParseBool(c.Query("copyUIDGID"))
	if cgid {
		klog.Warning("copyUIDGID is not supported, ignoring setting.")
	}

	tainr, err := cr.DB.GetContainer(id)
	if err != nil {
		httputil.Error(c, http.StatusNotFound, err)
		return
	}

	// The archive streams from the request into the container, so that a
	// copy can be larger than kubedock's memory. Only its first bytes are
	// needed up front, to tell whether it is compressed.
	body := bufio.NewReaderSize(c.Request.Body, archiveBufferSize)
	head, err := body.Peek(5)
	if err != nil && err != io.EOF {
		httputil.Error(c, http.StatusNotFound, err)
		return
	}
	compressed := tar.IsCompressed(head)
	var archive io.Reader = body

	if !LockContainer(c, tainr) {
		return
	}
	if st := tainr.GetStatus(); !st.Running && !st.Completed && cr.Config.PreArchive {
		// A pre-archive is kept whole until the container starts, so with
		// --pre-archive a copy to a container that has not started is still
		// read into memory.
		dat, err := io.ReadAll(body)
		if err != nil {
			tainr.Unlock()
			httputil.Error(c, http.StatusNotFound, err)
			return
		}
		if tar.IsSingleFileArchive(dat) {
			tainr.PreArchives = append(tainr.PreArchives, types.PreArchive{Path: path, Archive: dat})
			klog.V(2).Infof("adding prearchive: %v", tainr.PreArchives)
			err := cr.DB.SaveContainer(tainr)
			tainr.Unlock()
			if err != nil {
				httputil.Error(c, http.StatusInternalServerError, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{
				"message": "planned archive to be copied to container",
			})
			return
		}
		archive = bytes.NewReader(dat)
	}

	if st := tainr.GetStatus(); !st.Running && !st.Completed && !cr.Config.PreArchive {
		if err := StartContainer(cr, tainr); err != nil {
			tainr.Unlock()
			httputil.Error(c, http.StatusInternalServerError, err)
			return
		}
	}
	tainr.Unlock()

	if err := cr.Backend.CopyToContainer(tainr, archive, path, compressed); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err)
		return
	}

	c.Status(http.StatusOK)
}

// HeadArchive - get information about files in a container.
// https://docs.docker.com/engine/api/v1.41/#operation/ContainerArchiveInfo
// HEAD "/containers/:id/archive"
// HEAD "/libpod/containers/:id/archive"
func HeadArchive(cr *ContextRouter, c *gin.Context) {
	id := c.Param("id")
	tainr, err := cr.DB.GetContainer(id)
	if err != nil {
		httputil.Error(c, http.StatusNotFound, err)
		return
	}

	path := c.Query("path")
	if path == "" {
		httputil.Error(c, http.StatusBadRequest, fmt.Errorf("missing required path parameter"))
		return
	}

	exists, err := cr.Backend.FileExistsInContainer(tainr, path)
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, err)
		return
	}

	if !exists {
		httputil.Error(c, http.StatusNotFound, fmt.Errorf("file not found"))
		return
	}

	mode, err := cr.Backend.GetFileModeInContainer(tainr, path)
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, err)
		return
	}

	stat, _ := json.Marshal(gin.H{"name": path, "linkTarget": path, "mode": mode})

	// the header has to be set before the status is written: a header set
	// after the response is written is never sent
	c.Writer.Header().Set("X-Docker-Container-Path-Stat", base64.StdEncoding.EncodeToString(stat))
	c.Writer.WriteHeader(http.StatusOK)
}

// GetArchive - get a tar archive of a resource in the filesystem of container id.
// https://docs.docker.com/engine/api/v1.41/#operation/ContainerArchive
// GET "/containers/:id/archive"
// GET "/libpod/containers/:id/archive"
func GetArchive(cr *ContextRouter, c *gin.Context) {
	id := c.Param("id")
	tainr, err := cr.DB.GetContainer(id)
	if err != nil {
		httputil.Error(c, http.StatusNotFound, err)
		return
	}

	path := c.Query("path")
	if path == "" {
		httputil.Error(c, http.StatusBadRequest, fmt.Errorf("missing required path parameter"))
		return
	}

	exists, err := cr.Backend.FileExistsInContainer(tainr, path)
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, err)
		return
	}

	if !exists {
		httputil.Error(c, http.StatusNotFound, fmt.Errorf("file not found"))
		return
	}

	// The archive goes to a temporary file (in $TMPDIR) rather than memory:
	// the stat header carries its size, which is known only once it is
	// complete, and a copy can be larger than kubedock's memory.
	f, err := os.CreateTemp("", "kubedock-archive-*.tar")
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, err)
		return
	}
	defer func() {
		f.Close()
		os.Remove(f.Name())
	}()

	w := bufio.NewWriterSize(f, archiveBufferSize)
	if err := cr.Backend.CopyFromContainer(tainr, path, w); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err)
		return
	}
	if err := w.Flush(); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err)
		return
	}

	if _, err := f.Seek(0, io.SeekStart); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err)
		return
	}
	size, err := tar.GetTarSizeOf(bufio.NewReaderSize(f, archiveBufferSize))
	if err != nil {
		httputil.Error(c, http.StatusInternalServerError, err)
		return
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		httputil.Error(c, http.StatusInternalServerError, err)
		return
	}

	stat, _ := json.Marshal(gin.H{"name": path, "size": size, "mode": fs.ModePerm, "linkTarget": path, "mtime": "2021-01-01T20:00:00Z"})

	c.Writer.Header().Set("Content-Type", "application/x-tar")
	c.Writer.Header().Set("X-Docker-Container-Path-Stat", base64.StdEncoding.EncodeToString(stat))
	c.Writer.WriteHeader(http.StatusOK)
	if _, err := io.CopyN(c.Writer, f, int64(size)); err != nil {
		klog.Warningf("error writing archive of %s:%s: %s", tainr.ShortID, path, err)
	}
}
