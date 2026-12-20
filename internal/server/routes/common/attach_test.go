package common

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"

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

func (b *attachBackend) GetLogs(tainr *types.Container, opts *backend.LogOptions, stop chan struct{}, w io.Writer) error {
	b.logs <- opts
	_, _ = w.Write([]byte("from-logs\n"))
	return nil
}

func (b *attachBackend) GetLogsRaw(tainr *types.Container, opts *backend.LogOptions, stop chan struct{}, w io.Writer) error {
	return b.GetLogs(tainr, opts, stop, w)
}

// attach posts an attach request like the docker client: it sends stdin
// after the response headers, then closes its side, and returns what it
// read until the server closed its side.
func attach(t *testing.T, srv *httptest.Server, id, query, stdin string) string {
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
	_ = conn.(*net.TCPConn).CloseWrite()
	out, err := io.ReadAll(br)
	if err != nil {
		t.Fatalf("unexpected error reading the output: %s", err)
	}
	return string(out)
}

// An attach that starts the container reads its output from the logs, from
// the start, also with stdin; without a tty, the stdin goes through an
// attach of stdin only. With a tty, one attach carries both.
func TestContainerAttachStartsContainer(t *testing.T) {
	tests := []struct {
		openStdin bool
		tty       bool
		attach    *attachCall
		logs      bool
	}{
		{openStdin: true, tty: false, attach: &attachCall{stdin: "hello"}, logs: true},
		{openStdin: true, tty: true, attach: &attachCall{stdin: "hello", stdout: true, stderr: true}, logs: false},
		{openStdin: false, tty: false, attach: nil, logs: true},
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
		out := attach(t, srv, tainr.ID, query, "hello")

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
			} else if !opts.Follow || opts.TailLines != nil {
				t.Errorf("failed test %d - expected the logs followed from the start, but got follow=%t tail=%v", i, opts.Follow, opts.TailLines)
			}
			if !strings.Contains(out, "from-logs") {
				t.Errorf("failed test %d - expected the output from the logs, but got %q", i, out)
			}
		default:
			if tst.logs {
				t.Errorf("failed test %d - expected the output from the logs, but got %q", i, out)
			}
		}
		srv.Close()
	}
}

// A container that exited after it was started is gone for an attach:
// kubernetes answers an attach of a terminated container with an error and
// no output, so what it produced has to come from its logs.
func TestContainerAttachAfterExit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := model.New()
	if err != nil {
		t.Fatalf("unexpected error creating database: %s", err)
	}
	kub := &attachBackend{attached: make(chan attachCall, 1), logs: make(chan *backend.LogOptions, 1)}
	cr := &ContextRouter{DB: db, Backend: kub, Events: events.New(), Limiter: rate.NewLimiter(rate.Inf, 1)}
	router := gin.New()
	router.POST("/containers/:id/attach", func(c *gin.Context) { ContainerAttach(cr, c) })
	srv := httptest.NewServer(router)
	defer srv.Close()

	tainr := &types.Container{Name: "exited", Image: "alpine:3.20", Running: true}
	if err := db.SaveContainer(tainr); err != nil {
		t.Fatalf("unexpected error saving container: %s", err)
	}
	out := attach(t, srv, tainr.ID, "stream=1&stdout=1&stderr=1", "")
	if !strings.Contains(out, "from-logs") {
		t.Errorf("expected the output of the exited container from its logs, but got %q", out)
	}
	select {
	case call := <-kub.attached:
		t.Errorf("expected no attach of a terminated container, but got %+v", call)
	default:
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
