// Package copyhelper implements the file operations kubedock needs inside a
// container to copy files to and from it (the docker archive api). It runs
// as `kubedock copy-helper` inside the target container, so copying works
// for images that don't ship tar or a shell (e.g. distroless images).
package copyhelper

import (
	"io"
	"os"
	"path/filepath"

	"k8s.io/klog/v2"

	"go.podman.io/storage/pkg/archive"
	"go.podman.io/storage/pkg/idtools"
)

const (
	// VolumeName is the name of the volume that holds the helper binary.
	VolumeName = "kubedock-copy-helper"
	// MountPath is the path where the helper volume is mounted.
	MountPath = "/.kubedock"
	// Binary is the path of the helper binary inside the container.
	Binary = MountPath + "/kubedock"
	// InitContainerName is the name of the init container that installs
	// the helper binary into the helper volume.
	InitContainerName = "copy-helper"
)

// Stat results, as printed by the stat command.
const (
	StatFolder  = "folder"
	StatFile    = "file"
	StatMissing = "missing"
)

// Install copies the currently running executable to dst, so it can be
// used as copy helper in other containers that mount the same volume.
func Install(dst string) error {
	src, err := os.Executable()
	if err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	// the umask may have removed permission bits for other users, which
	// would make the helper unusable if the main container runs as a
	// different user.
	if err := os.Chmod(tmp, 0o755); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

// Stat returns StatFolder if given path is a directory, StatFile if it
// exists but isn't a directory, and StatMissing otherwise. Symlinks are
// followed.
func Stat(p string) string {
	fi, err := os.Stat(p)
	if err != nil {
		return StatMissing
	}
	if fi.IsDir() {
		return StatFolder
	}
	return StatFile
}

// Archive writes a tar archive of name, relative to dir, to w. This is the
// equivalent of `tar -cf - -C dir name`. Symlinks are archived as symlinks.
func Archive(w io.Writer, dir, name string) error {
	// TarWithOptions only logs files it can't stat, and returns an empty
	// archive rather than an error.
	if _, err := os.Lstat(filepath.Join(dir, name)); err != nil {
		return err
	}
	rc, err := archive.TarWithOptions(dir, &archive.TarOptions{
		IncludeFiles: []string{name},
		Compression:  archive.Uncompressed,
	})
	if err != nil {
		return err
	}
	defer rc.Close()
	_, err = io.Copy(w, rc)
	return err
}

// Extract extracts the tar archive read from r into dir, the equivalent of
// `tar -xf - -C dir`. Compressed archives (gzip, bzip2, xz) are detected
// automatically. Entries can't be written outside dir, also not through
// symlinks. Ownership from the archive is only restored when running as
// root; otherwise the files are owned by the current user.
func Extract(r io.Reader, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		klog.V(5).Infof("unable to create archive target %q: %v; continuing with archive extraction", dir, err)
	}

	opts := &archive.TarOptions{}
	if os.Geteuid() != 0 {
		// Untar chowns parent directories it creates implicitly to the
		// root of the id mapping, also with NoLchown, so map root to the
		// current user, and all files in the archive to root.
		opts.NoLchown = true
		opts.ChownOpts = &idtools.IDPair{UID: 0, GID: 0}
		opts.UIDMaps = []idtools.IDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}}
		opts.GIDMaps = []idtools.IDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}}
	}
	return archive.Untar(r, dir, opts)
}
