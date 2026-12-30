package backend

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/klog"

	"github.com/joyrex2001/kubedock/internal/copyhelper"
	"github.com/joyrex2001/kubedock/internal/model/types"
	"github.com/joyrex2001/kubedock/internal/util/exec"
)

// CopyToContainer will copy given (tar) archive to given path of the container.
func (in *instance) CopyToContainer(tainr *types.Container, reader io.Reader, target string, compressed bool) error {
	pod, err := in.cli.CoreV1().Pods(in.namespace).Get(context.Background(), tainr.GetPodName(), metav1.GetOptions{})
	if err != nil {
		return err
	}

	if target != "/" && strings.HasSuffix(string(target[len(target)-1]), "/") {
		target = target[:len(target)-1]
	}

	klog.Infof("copy archive to %s:%s", tainr.ShortID, target)

	var cmd []string
	if in.hasCopyHelper(pod) {
		cmd = []string{copyhelper.Binary, "copy-helper", "extract", target}
	} else {
		if err := exec.RemoteCmd(exec.Request{
			Client:     in.cli,
			RestConfig: in.cfg,
			Pod:        *pod,
			Container:  "main",
			Cmd:        []string{"mkdir", "-p", target},
			Stdout:     io.Discard,
		}); err != nil {
			klog.V(5).Infof("unable to create archive target %q: %v; continuing with archive extraction", target, err)
		}
		cmpflag := ""
		if compressed {
			cmpflag = "z"
		}
		cmd = []string{"tar", "-x" + cmpflag + "f", "-", "-C", target}
	}

	return in.copyCmd(exec.Request{
		Client:     in.cli,
		RestConfig: in.cfg,
		Pod:        *pod,
		Container:  "main",
		Cmd:        cmd,
		Stdin:      reader,
	})
}

// CopyFromContainer will copy given path from the container and return the
// contents as a tar archive through the given writer. Note that this requires
// tar to be present on the container, unless the copy helper is enabled.
func (in *instance) CopyFromContainer(tainr *types.Container, target string, writer io.Writer) error {
	pod, err := in.cli.CoreV1().Pods(in.namespace).Get(context.Background(), tainr.GetPodName(), metav1.GetOptions{})
	if err != nil {
		return err
	}

	klog.Infof("copy archive from %s to %s", tainr.ShortID, target)

	var cmd []string
	if in.hasCopyHelper(pod) {
		cmd = []string{copyhelper.Binary, "copy-helper", "archive", path.Dir(target), path.Base(target)}
	} else {
		cmd = []string{"tar", "-cf", "-", "-C", path.Dir(target), path.Base(target)}
	}

	return in.copyCmd(exec.Request{
		Client:     in.cli,
		RestConfig: in.cfg,
		Pod:        *pod,
		Container:  "main",
		Cmd:        cmd,
		Stdout:     writer,
	})
}

// GetFileModeInContainer will return the file mode (directory or file) of a given path
// inside the container.
func (in *instance) GetFileModeInContainer(tainr *types.Container, target string) (fs.FileMode, error) {
	pod, err := in.cli.CoreV1().Pods(in.namespace).Get(context.Background(), tainr.GetPodName(), metav1.GetOptions{})
	if err != nil {
		return 0, err
	}

	var b bytes.Buffer
	writer := bufio.NewWriter(&b)

	var cmd []string
	if in.hasCopyHelper(pod) {
		cmd = []string{copyhelper.Binary, "copy-helper", "stat", target}
	} else {
		cmd = []string{"sh", "-c", "if [ -d \"" + sanitizeFilename(target) + "\" ]; then echo folder; else echo file; fi"}
	}

	err = in.copyCmd(exec.Request{
		Client:     in.cli,
		RestConfig: in.cfg,
		Pod:        *pod,
		Container:  "main",
		Cmd:        cmd,
		Stdout:     writer,
	})
	if err != nil {
		return 0, err
	}
	writer.Flush()

	mode := fs.FileMode(fs.ModePerm)
	if strings.Contains(b.String(), copyhelper.StatFolder) {
		mode |= fs.ModeDir
	}

	return mode, nil
}

// FileExistsInContainer will check if the file exists in the container.
func (in *instance) FileExistsInContainer(tainr *types.Container, target string) (bool, error) {
	pod, err := in.cli.CoreV1().Pods(in.namespace).Get(context.Background(), tainr.GetPodName(), metav1.GetOptions{})
	if err != nil {
		return false, err
	}

	var b bytes.Buffer
	writer := bufio.NewWriter(&b)

	if in.hasCopyHelper(pod) {
		err = in.copyCmd(exec.Request{
			Client:     in.cli,
			RestConfig: in.cfg,
			Pod:        *pod,
			Container:  "main",
			Cmd:        []string{copyhelper.Binary, "copy-helper", "stat", target},
			Stdout:     writer,
		})
		if err != nil {
			return false, err
		}
		writer.Flush()
		return !strings.Contains(b.String(), copyhelper.StatMissing), nil
	}

	err = in.copyCmd(exec.Request{
		Client:     in.cli,
		RestConfig: in.cfg,
		Pod:        *pod,
		Container:  "main",
		Cmd:        []string{"sh", "-c", "if [ -e \"" + sanitizeFilename(target) + "\" ]; then echo true; else echo false; fi"},
		Stdout:     writer,
	})

	if err != nil {
		return false, err
	}
	writer.Flush()

	exists := strings.Contains(b.String(), "true")

	return exists, nil
}

// hasCopyHelper returns true if the copy helper is enabled, and installed
// in given pod. Pods created before the copy helper was enabled don't have
// it, and fall back to tar and sh in the image.
func (in *instance) hasCopyHelper(pod *corev1.Pod) bool {
	if !in.copyHelper {
		return false
	}
	for _, vol := range pod.Spec.Volumes {
		if vol.Name == copyhelper.VolumeName {
			return true
		}
	}
	return false
}

// copyCmd executes given copy related command in the container. If it
// fails, the error includes the stderr output of the command. If the command
// doesn't exist in the image, the error explains how to fix this.
func (in *instance) copyCmd(req exec.Request) error {
	var stderr bytes.Buffer
	if req.Stderr == nil {
		req.Stderr = &stderr
	}
	err := exec.RemoteCmd(req)
	if err == nil {
		return nil
	}
	if msg := strings.TrimSpace(stderr.String()); msg != "" {
		err = fmt.Errorf("%w: %s", err, msg)
	}
	if len(req.Cmd) > 0 && req.Cmd[0] != copyhelper.Binary && strings.Contains(err.Error(), "executable file not found") {
		return fmt.Errorf("%w (the image of this container has no %s, which kubedock needs to copy files; start kubedock with --enable-copy-helper to copy files without depending on tools in the image)", err, req.Cmd[0])
	}
	return err
}

// sanitizeFilename will clean up unwanted characters from the filename to
// prevent injection attacks.
func sanitizeFilename(file string) string {
	file = strings.ReplaceAll(file, "`", "")
	file = strings.ReplaceAll(file, "$", "")
	file = strings.ReplaceAll(file, "\"", "\\\"")
	return file
}
