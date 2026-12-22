package common

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/joyrex2001/kubedock/internal/backend"
	"github.com/joyrex2001/kubedock/internal/model"
	"github.com/joyrex2001/kubedock/internal/model/types"
)

// archiveBackend records what PutArchive hands to CopyToContainer, and
// serves a fixed archive to GetArchive.
type archiveBackend struct {
	backend.Backend
	// firstChunk, when set, receives once the first bytes CopyToContainer
	// read, before it reads the rest.
	firstChunk chan []byte
	received   []byte
	compressed bool
	out        []byte
	// spoolDir, when set, is where GetArchive's temporary file must be
	// while CopyFromContainer writes to it.
	spoolDir string
	spooled  int64
}

func (b *archiveBackend) CopyToContainer(_ *types.Container, reader io.Reader, _ string, compressed bool) error {
	b.compressed = compressed
	if b.firstChunk != nil {
		buf := make([]byte, 1024)
		n, err := io.ReadFull(reader, buf)
		if err != nil {
			return err
		}
		b.firstChunk <- buf[:n]
		b.received = append(b.received, buf[:n]...)
	}
	rest, err := io.ReadAll(reader)
	b.received = append(b.received, rest...)
	return err
}

func (b *archiveBackend) FileExistsInContainer(*types.Container, string) (bool, error) {
	return true, nil
}

func (b *archiveBackend) GetFileModeInContainer(*types.Container, string) (fs.FileMode, error) {
	return 0o644, nil
}

func (b *archiveBackend) CopyFromContainer(_ *types.Container, _ string, writer io.Writer) error {
	if _, err := writer.Write(b.out); err != nil {
		return err
	}
	if b.spoolDir != "" {
		files, err := os.ReadDir(b.spoolDir)
		if err != nil {
			return err
		}
		for _, f := range files {
			if info, err := f.Info(); err == nil {
				b.spooled += info.Size()
			}
		}
	}
	return nil
}

func archiveRouter(t *testing.T, be backend.Backend) (*gin.Engine, *types.Container) {
	t.Helper()
	db, err := model.New()
	if err != nil {
		t.Fatalf("unexpected error creating database: %s", err)
	}
	cr := &ContextRouter{DB: db, Backend: be}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.PUT("/containers/:id/archive", func(c *gin.Context) { PutArchive(cr, c) })
	router.GET("/containers/:id/archive", func(c *gin.Context) { GetArchive(cr, c) })
	router.HEAD("/containers/:id/archive", func(c *gin.Context) { HeadArchive(cr, c) })
	tainr := &types.Container{Name: "archive", Running: true}
	if err := db.SaveContainer(tainr); err != nil {
		t.Fatalf("unexpected error saving container: %s", err)
	}
	return router, tainr
}

// tarOf returns a tar archive with one file of the given size, followed by
// the trailing zero blocks a tar writer pads with.
func tarOf(t *testing.T, size int) []byte {
	t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	data := bytes.Repeat([]byte("kubedock"), size/8+1)[:size]
	if err := tw.WriteHeader(&tar.Header{Name: "file", Mode: 0o644, Size: int64(size), Typeflag: tar.TypeReg}); err != nil {
		t.Fatalf("unexpected error writing tar header: %s", err)
	}
	if _, err := tw.Write(data); err != nil {
		t.Fatalf("unexpected error writing tar data: %s", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("unexpected error closing tar: %s", err)
	}
	return b.Bytes()
}

// TestPutArchiveStreams checks that the archive reaches the container while
// the client is still sending it: the body does not end until the backend
// has received its first bytes, so a handler that reads the whole body first
// never returns.
func TestPutArchiveStreams(t *testing.T) {
	be := &archiveBackend{firstChunk: make(chan []byte, 1)}
	router, tainr := archiveRouter(t, be)
	archive := tarOf(t, 256*1024)

	pr, pw := io.Pipe()
	done := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/containers/"+tainr.ID+"/archive?path=/tmp", pr))
		done <- w.Code
	}()

	if _, err := pw.Write(archive[:4096]); err != nil {
		t.Fatalf("unexpected error writing the first part: %s", err)
	}
	select {
	case first := <-be.firstChunk:
		if !bytes.Equal(first, archive[:len(first)]) {
			t.Errorf("the first bytes the container got differ from the archive's")
		}
	case <-time.After(5 * time.Second):
		pw.CloseWithError(io.ErrUnexpectedEOF)
		<-done
		t.Fatalf("nothing reached the container before the client finished sending: the archive is buffered")
	}
	if _, err := pw.Write(archive[4096:]); err != nil {
		t.Fatalf("unexpected error writing the rest: %s", err)
	}
	pw.Close()

	select {
	case code := <-done:
		if code != http.StatusOK {
			t.Errorf("expected 200, but got %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("put archive did not return")
	}
	if !bytes.Equal(be.received, archive) {
		t.Errorf("the container got %d bytes that differ from the %d byte archive", len(be.received), len(archive))
	}
	if be.compressed {
		t.Errorf("an uncompressed archive was passed on as compressed")
	}
}

func TestPutArchiveCompressed(t *testing.T) {
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	if _, err := zw.Write(tarOf(t, 100)); err != nil {
		t.Fatalf("unexpected error compressing: %s", err)
	}
	zw.Close()

	tests := []struct {
		name       string
		body       []byte
		compressed bool
	}{
		{name: "gzip", body: gz.Bytes(), compressed: true},
		{name: "plain tar", body: tarOf(t, 100), compressed: false},
		// shorter than the 5 bytes the compression check looks at
		{name: "3 bytes", body: []byte{1, 2, 3}, compressed: false},
		{name: "empty", body: []byte{}, compressed: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			be := &archiveBackend{}
			router, tainr := archiveRouter(t, be)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/containers/"+tainr.ID+"/archive?path=/tmp", bytes.NewReader(tc.body)))
			if w.Code != http.StatusOK {
				t.Fatalf("expected 200, but got %d", w.Code)
			}
			if be.compressed != tc.compressed {
				t.Errorf("expected compressed=%t, but got %t", tc.compressed, be.compressed)
			}
			if !bytes.Equal(be.received, tc.body) {
				t.Errorf("the container got %d bytes instead of the %d sent", len(be.received), len(tc.body))
			}
		})
	}
}

// TestGetArchive checks that the archive is served without its padding,
// with its size in the stat header, and that the temporary file it went
// through is removed.
func TestGetArchive(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)

	archive := tarOf(t, 300*1024)
	be := &archiveBackend{out: append(append([]byte{}, archive...), make([]byte, 10240)...), spoolDir: tmp}
	router, tainr := archiveRouter(t, be)

	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/containers/"+tainr.ID+"/archive?path=/tmp/file", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, but got %d", w.Code)
	}
	if !bytes.Equal(w.Body.Bytes(), archive) {
		t.Errorf("got %d bytes that differ from the %d byte archive", w.Body.Len(), len(archive))
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/x-tar" {
		t.Errorf("expected content type application/x-tar, but got %q", ct)
	}

	raw, err := base64.StdEncoding.DecodeString(w.Header().Get("X-Docker-Container-Path-Stat"))
	if err != nil {
		t.Fatalf("unexpected error decoding the stat header: %s", err)
	}
	var stat struct {
		Size int `json:"size"`
	}
	if err := json.Unmarshal(raw, &stat); err != nil {
		t.Fatalf("unexpected error parsing the stat header: %s", err)
	}
	if stat.Size != len(archive) {
		t.Errorf("expected size %d in the stat header, but got %d", len(archive), stat.Size)
	}

	// all but the last buffer's worth went to the temporary file while
	// the copy ran, not to memory
	if be.spooled < int64(len(be.out)-archiveBufferSize) {
		t.Errorf("only %d of %d bytes were in a temporary file in %s during the copy", be.spooled, len(be.out), tmp)
	}

	left, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatalf("unexpected error reading %s: %s", tmp, err)
	}
	if len(left) != 0 {
		t.Errorf("the temporary archive was left behind: %v", left)
	}
}

// TestHeadArchiveStatHeader checks that a request for the stat of a path in a
// container answers with that stat in the X-Docker-Container-Path-Stat
// header, over a real connection. This proves the header is on the wire, not
// the ordering of setting it: gin records the status in WriteHeader and
// only flushes the headers at the end of ServeHTTP, so the header reaches
// the client whether it is set before or after WriteHeader.
func TestHeadArchiveStatHeader(t *testing.T) {
	router, tainr := archiveRouter(t, &archiveBackend{})
	srv := httptest.NewServer(router)
	defer srv.Close()

	res, err := http.Head(srv.URL + "/containers/" + tainr.ID + "/archive?path=/tmp/file")
	if err != nil {
		t.Fatalf("unexpected error requesting the stat: %s", err)
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d instead of %d", res.StatusCode, http.StatusOK)
	}
	hdr := res.Header.Get("X-Docker-Container-Path-Stat")
	if hdr == "" {
		t.Fatal("no X-Docker-Container-Path-Stat header on the wire")
	}
	dat, err := base64.StdEncoding.DecodeString(hdr)
	if err != nil {
		t.Fatalf("X-Docker-Container-Path-Stat is not base64: %s", err)
	}
	stat := map[string]interface{}{}
	if err := json.Unmarshal(dat, &stat); err != nil {
		t.Fatalf("X-Docker-Container-Path-Stat is not json: %s", err)
	}
	if stat["name"] != "/tmp/file" {
		t.Errorf("stat names %v instead of /tmp/file", stat["name"])
	}
	if mode, ok := stat["mode"].(float64); !ok || mode != 0o644 {
		t.Errorf("stat has mode %v instead of 420", stat["mode"])
	}
}
