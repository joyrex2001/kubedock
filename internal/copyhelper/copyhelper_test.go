package copyhelper

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type entry struct {
	name     string
	typ      byte
	mode     int64
	body     string
	linkname string
}

func makeArchive(t *testing.T, entries []entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	mtime := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Typeflag: e.typ, Mode: e.mode, Size: int64(len(e.body)), Linkname: e.linkname, ModTime: mtime}
		if e.typ != tar.TypeReg {
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if e.typ == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestExtract(t *testing.T) {
	dir := t.TempDir()
	archive := makeArchive(t, []entry{
		{name: "/etc/app/", typ: tar.TypeDir, mode: 0o750},
		{name: "/etc/app/config.yml", typ: tar.TypeReg, mode: 0o640, body: "key: value"},
		{name: "etc/app/run.sh", typ: tar.TypeReg, mode: 0o755, body: "#!/bin/sh"},
		// symlinks are 0777 in a real archive; on macOS Untar sets the mode
		// of the link itself, and a link with mode 0 cannot be read
		{name: "etc/app/link", typ: tar.TypeSymlink, mode: 0o777, linkname: "config.yml"},
		{name: "etc/app/hard", typ: tar.TypeLink, mode: 0o640, linkname: "etc/app/config.yml"},
		{name: "deep/nested/file", typ: tar.TypeReg, mode: 0o644, body: "nested"},
	})
	if err := Extract(bytes.NewReader(archive), dir); err != nil {
		t.Fatal(err)
	}

	if got := readFile(t, filepath.Join(dir, "etc/app/config.yml")); got != "key: value" {
		t.Errorf("config.yml = %q", got)
	}
	if got := readFile(t, filepath.Join(dir, "deep/nested/file")); got != "nested" {
		t.Errorf("nested file = %q", got)
	}
	if got := readFile(t, filepath.Join(dir, "etc/app/hard")); got != "key: value" {
		t.Errorf("hard link = %q", got)
	}
	if l, err := os.Readlink(filepath.Join(dir, "etc/app/link")); err != nil || l != "config.yml" {
		t.Errorf("symlink = %q, %v", l, err)
	}
	for p, want := range map[string]os.FileMode{
		"etc/app":            0o750,
		"etc/app/config.yml": 0o640,
		"etc/app/run.sh":     0o755,
	} {
		fi, err := os.Stat(filepath.Join(dir, p))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != want {
			t.Errorf("mode of %s = %o, want %o", p, fi.Mode().Perm(), want)
		}
	}
}

func TestExtractCreatesMissingTarget(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "missing", "target")
	archive := makeArchive(t, []entry{{name: "hello.txt", typ: tar.TypeReg, mode: 0o644, body: "hello"}})

	if err := Extract(bytes.NewReader(archive), target); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(target, "hello.txt")); got != "hello" {
		t.Errorf("hello.txt = %q", got)
	}
}

func TestExtractGzipAndOverwrite(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "file"), []byte("old content that is longer"), 0o444); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	gz.Write(makeArchive(t, []entry{{name: "file", typ: tar.TypeReg, mode: 0o644, body: "new"}}))
	gz.Close()

	if err := Extract(&buf, dir); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(dir, "file")); got != "new" {
		t.Errorf("file = %q", got)
	}
}

func TestExtractStaysInsideTarget(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "target")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{dir, outside} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// entries outside the target are rejected, like docker does
	archive := makeArchive(t, []entry{{name: "../escape", typ: tar.TypeReg, mode: 0o644, body: "x"}})
	if err := Extract(bytes.NewReader(archive), dir); err == nil {
		t.Errorf("expected an error for an entry outside the target directory")
	}
	if _, err := os.Stat(filepath.Join(base, "escape")); err == nil {
		t.Errorf("file was written outside the target directory")
	}

	// symlinks are resolved within the target, so writing through a
	// symlink pointing outside the target stays inside the target
	archive = makeArchive(t, []entry{
		{name: "out", typ: tar.TypeSymlink, linkname: outside},
		{name: "out/pwned", typ: tar.TypeReg, mode: 0o644, body: "x"},
	})
	_ = Extract(bytes.NewReader(archive), dir)
	if _, err := os.Stat(filepath.Join(outside, "pwned")); err == nil {
		t.Errorf("file was written outside the target directory through a symlink")
	}
}

func TestArchiveRoundTrip(t *testing.T) {
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "data/sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "data/sub/a.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("sub/a.txt", filepath.Join(src, "data/link")); err != nil {
		t.Fatal(err)
	}

	// directory
	var buf bytes.Buffer
	if err := Archive(&buf, src, "data"); err != nil {
		t.Fatal(err)
	}
	names := []string{}
	tr := tar.NewReader(bytes.NewReader(buf.Bytes()))
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, hdr.Name)
	}
	want := []string{"data/", "data/link", "data/sub/", "data/sub/a.txt"}
	if len(names) != len(want) {
		t.Fatalf("names = %v, want %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("names = %v, want %v", names, want)
		}
	}

	dst := t.TempDir()
	if err := Extract(&buf, dst); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(dst, "data/link")); got != "hello" {
		t.Errorf("round tripped file = %q", got)
	}
	if fi, _ := os.Stat(filepath.Join(dst, "data/sub/a.txt")); fi.Mode().Perm() != 0o600 {
		t.Errorf("round tripped mode = %o", fi.Mode().Perm())
	}

	// single file
	buf.Reset()
	if err := Archive(&buf, filepath.Join(src, "data/sub"), "a.txt"); err != nil {
		t.Fatal(err)
	}
	hdr, err := tar.NewReader(&buf).Next()
	if err != nil {
		t.Fatal(err)
	}
	if hdr.Name != "a.txt" || hdr.Size != 5 {
		t.Errorf("single file header = %s (%d bytes)", hdr.Name, hdr.Size)
	}

	// missing
	if err := Archive(io.Discard, src, "missing"); err == nil {
		t.Errorf("expected an error for a missing path")
	}
}

func TestStat(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, filepath.Join(dir, "dirlink")); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]string{
		dir:                           StatFolder,
		file:                          StatFile,
		filepath.Join(dir, "dirlink"): StatFolder,
		filepath.Join(dir, "nope"):    StatMissing,
	} {
		if got := Stat(p); got != want {
			t.Errorf("Stat(%s) = %s, want %s", p, got, want)
		}
	}
}

func TestInstall(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "kubedock")
	if err := Install(dst); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o755 || fi.Size() == 0 {
		t.Errorf("installed binary mode=%o size=%d", fi.Mode().Perm(), fi.Size())
	}
}
