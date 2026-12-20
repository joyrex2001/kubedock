package common

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/joyrex2001/kubedock/internal/backend"
	"github.com/joyrex2001/kubedock/internal/events"
	"github.com/joyrex2001/kubedock/internal/model"
	"github.com/joyrex2001/kubedock/internal/model/types"
)

type attachCall struct {
	stdin          string
	stdout, stderr bool
}

// attachBackend starts a container and records the attach and logs calls.
type attachBackend struct {
	backend.Backend
	attached chan attachCall
	logs     chan *backend.LogOptions
}

func (b *attachBackend) StartContainer(*types.Container) (backend.DeployState, error) {
	return backend.DeployRunning, nil
}

func (b *attachBackend) GetContainerStatus(*types.Container) (backend.DeployState, int, error) {
	return backend.DeployCompleted, 0, nil
}

func (b *attachBackend) AttachContainer(tainr *types.Container, stdin io.Reader, stdout, stderr io.Writer, tty bool) error {
	call := attachCall{stdout: stdout != nil, stderr: stderr != nil}
	if stdin != nil {
		in, _ := io.ReadAll(stdin)
		call.stdin = string(in)
	}
	if stdout != nil {
		_, _ = stdout.Write([]byte("from-attach\n"))
	}
	b.attached <- call
	return nil
}

func (b *attachBackend) GetLogs(ctx context.Context, tainr *types.Container, opts *backend.LogOptions, stop chan struct{}, w io.Writer) error {
	b.logs <- opts
	_, _ = w.Write([]byte("from-logs\n"))
	return nil
}

func (b *attachBackend) GetLogsRaw(ctx context.Context, tainr *types.Container, opts *backend.LogOptions, stop chan struct{}, w io.Writer) error {
	return b.GetLogs(ctx, tainr, opts, stop, w)
}

// attach posts an attach request like the docker client: it sends stdin
// after the response headers, then closes its side, and returns what it
// read until the server closed its side.
func attach(t *testing.T, srv *httptest.Server, id, query, stdin string, closeStdin bool) string {
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatalf("unexpected error connecting: %s", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprintf(conn, "POST /containers/%s/attach?%s HTTP/1.1\r\nHost: kubedock\r\nConnection: Upgrade\r\nUpgrade: tcp\r\nContent-Length: 0\r\n\r\n", id, query)
	br := bufio.NewReader(conn)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("unexpected error reading the response headers: %s", err)
		}
		if line == "\r\n" {
			break
		}
	}
	_, _ = conn.Write([]byte(stdin))
	if closeStdin {
		_ = conn.(*net.TCPConn).CloseWrite()
	}
	out, err := io.ReadAll(br)
	if err != nil {
		t.Fatalf("unexpected error reading the output: %s", err)
	}
	return string(out)
}

// An attach that starts the container first reads what the container already
// wrote from its logs, then attaches for the rest, which is the only thing
// that can tell stdout from stderr. With a tty, one attach carries both and
// the logs would only read the same bytes twice, so there is no preamble.
func TestContainerAttachStartsContainer(t *testing.T) {
	tests := []struct {
		openStdin bool
		tty       bool
		attach    *attachCall
		logs      bool
	}{
		{openStdin: true, tty: false, attach: &attachCall{stdin: "hello", stdout: true, stderr: true}, logs: true},
		{openStdin: true, tty: true, attach: &attachCall{stdin: "hello", stdout: true, stderr: true}, logs: false},
		{openStdin: false, tty: false, attach: &attachCall{stdout: true, stderr: true}, logs: true},
	}
	gin.SetMode(gin.TestMode)
	for i, tst := range tests {
		db, err := model.New()
		if err != nil {
			t.Fatalf("unexpected error creating database: %s", err)
		}
		kub := &attachBackend{attached: make(chan attachCall, 1), logs: make(chan *backend.LogOptions, 1)}
		cr := &ContextRouter{DB: db, Backend: kub, Events: events.New()}
		router := gin.New()
		router.POST("/containers/:id/attach", func(c *gin.Context) { ContainerAttach(cr, c) })
		srv := httptest.NewServer(router)

		tainr := &types.Container{Name: "attach", Image: "alpine:3.20", OpenStdin: tst.openStdin, Tty: tst.tty}
		if err := db.SaveContainer(tainr); err != nil {
			t.Fatalf("unexpected error saving container: %s", err)
		}
		query := "stream=1&stdout=1&stderr=1"
		if tst.openStdin {
			query += "&stdin=1"
		}
		out := attach(t, srv, tainr.ID, query, "hello", true)

		select {
		case call := <-kub.attached:
			if tst.attach == nil {
				t.Errorf("failed test %d - unexpected attach %+v", i, call)
			} else if call != *tst.attach {
				t.Errorf("failed test %d - expected attach %+v, but got %+v", i, *tst.attach, call)
			}
		case <-time.After(2 * time.Second):
			if tst.attach != nil {
				t.Errorf("failed test %d - expected attach %+v, but got none", i, *tst.attach)
			}
		}
		select {
		case opts := <-kub.logs:
			if !tst.logs {
				t.Errorf("failed test %d - unexpected logs request", i)
			} else if opts.Follow || opts.TailLines != nil {
				t.Errorf("failed test %d - expected the logs read once from the start, but got follow=%t tail=%v", i, opts.Follow, opts.TailLines)
			}
			if !strings.Contains(out, "from-logs") {
				t.Errorf("failed test %d - expected the output from the logs, but got %q", i, out)
			}
			if !strings.Contains(out, "from-attach") {
				t.Errorf("failed test %d - expected the output of the attach after the logs, but got %q", i, out)
			}
		default:
			if tst.logs {
				t.Errorf("failed test %d - expected the output from the logs, but got %q", i, out)
			}
		}
		srv.Close()
	}
}

// goneBackend refuses the attach of a container that is already gone and is
// slow with its logs, as a container that exits while it is attached to.
type goneBackend struct {
	backend.Backend
}

func (b *goneBackend) StartContainer(*types.Container) (backend.DeployState, error) {
	return backend.DeployRunning, nil
}

func (b *goneBackend) GetContainerStatus(*types.Container) (backend.DeployState, int, error) {
	return backend.DeployCompleted, 0, nil
}

func (b *goneBackend) AttachContainer(*types.Container, io.Reader, io.Writer, io.Writer, bool) error {
	return fmt.Errorf("container is already terminated")
}

func (b *goneBackend) GetLogs(ctx context.Context, tainr *types.Container, opts *backend.LogOptions, stop chan struct{}, w io.Writer) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-stop:
	case <-time.After(1 * time.Second): // as slow as a container that keeps running
	}
	_, _ = w.Write([]byte("from-logs\n"))
	return nil
}

// A container that exits during an attach of its start refuses the attach of
// the stdin. That is no reason to drop the output it did write: the client is
// still connected and expects to read it.
func TestContainerAttachOfExitedContainerStillStreamsLogs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, closeStdin := range []bool{false, true} {
		db, err := model.New()
		if err != nil {
			t.Fatalf("unexpected error creating database: %s", err)
		}
		cr := &ContextRouter{DB: db, Backend: &goneBackend{}, Events: events.New()}
		router := gin.New()
		router.POST("/containers/:id/attach", func(c *gin.Context) { ContainerAttach(cr, c) })
		srv := httptest.NewServer(router)

		tainr := &types.Container{Name: "gone", Image: "alpine:3.20", OpenStdin: true}
		if err := db.SaveContainer(tainr); err != nil {
			t.Fatalf("unexpected error saving container: %s", err)
		}
		out := attach(t, srv, tainr.ID, "stream=1&stdout=1&stderr=1&stdin=1", "", closeStdin)
		if !strings.Contains(out, "from-logs") {
			t.Errorf("expected the output of the exited container of a client whose stdin is closed=%t, but got %q", closeStdin, out)
		}
		srv.Close()
	}
}

// A client that has nothing to send ends its input right away, before it has
// read the response, as docker run without -i does. That is not a hangup and
// it must not cost the output of the container: net/http cancels the context
// of the request when the input of its connection ends, so the output of an
// attach may not be read under that context.
func TestContainerAttachAfterTheClientClosedItsInput(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := model.New()
	if err != nil {
		t.Fatalf("unexpected error creating database: %s", err)
	}
	cr := &ContextRouter{DB: db, Backend: &goneBackend{}, Events: events.New()}
	router := gin.New()
	router.POST("/containers/:id/attach", func(c *gin.Context) { ContainerAttach(cr, c) })
	srv := httptest.NewServer(router)
	defer srv.Close()

	tainr := &types.Container{Name: "gone", Image: "alpine:3.20", Completed: true}
	if err := db.SaveContainer(tainr); err != nil {
		t.Fatalf("unexpected error saving container: %s", err)
	}
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatalf("unexpected error connecting: %s", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprintf(conn, "POST /containers/%s/attach?stream=1&stdout=1&stderr=1 HTTP/1.1\r\nHost: kubedock\r\nConnection: Upgrade\r\nUpgrade: tcp\r\nContent-Length: 0\r\n\r\n", tainr.ID)
	if err := conn.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatalf("unexpected error closing the input: %s", err)
	}
	out, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("unexpected error reading the output: %s", err)
	}
	if !strings.Contains(string(out), "from-logs") {
		t.Errorf("expected the output of the container after the client closed its input, but got %q", string(out))
	}
}

func (b *attachBackend) GetPodIP(*types.Container) (string, error) { return "10.0.0.1", nil }

// The address a container is reachable on is written by a start of the
// container while the requests that list or inspect it read it.
func TestStartContainerDoesNotRaceTheHostIP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := model.New()
	if err != nil {
		t.Fatalf("unexpected error creating database: %s", err)
	}
	kub := &attachBackend{attached: make(chan attachCall, 1), logs: make(chan *backend.LogOptions, 1)}
	cr := &ContextRouter{DB: db, Backend: kub, Events: events.New(), Config: Config{}}
	// a port, so that a start also reads the address of the pod
	tainr := &types.Container{Name: "hostip", Image: "alpine:3.20", HostPorts: map[int]int{8080: 8080}}
	if err := db.SaveContainer(tainr); err != nil {
		t.Fatalf("unexpected error saving container: %s", err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 50; i++ {
			if err := StartContainer(cr, tainr); err != nil {
				t.Errorf("start: %s", err)
				return
			}
		}
	}()
	for i := 0; i < 50; i++ {
		// during the starts the address is either of the two a start writes;
		// these reads check that they do not tear it, which only -race shows
		tainr.GetHostIP()
	}
	<-done
	if ip := tainr.GetHostIP(); ip != "10.0.0.1" {
		t.Errorf("expected the address of the pod, got %q", ip)
	}
}
