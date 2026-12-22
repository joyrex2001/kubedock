package common

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/joyrex2001/kubedock/internal/backend"
	"github.com/joyrex2001/kubedock/internal/events"
	"github.com/joyrex2001/kubedock/internal/model"
	"github.com/joyrex2001/kubedock/internal/model/types"
	"github.com/joyrex2001/kubedock/internal/server/httputil"
)

// An abrupt break of the connection ends the log stream. An input that only
// ends does not: a client that has no input to send shuts down its side of the
// connection and stays to read the output, as docker run without -i does.
func TestWatchHangup(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		reset bool
		ends  bool
	}{{reset: true, ends: true}, {reset: false, ends: false}}
	for i, tst := range tests {
		done := make(chan struct{})
		r := gin.New()
		r.GET("/logs", func(c *gin.Context) {
			in, out, err := httputil.HijackConnection(c.Writer)
			if err != nil {
				t.Errorf("hijack: %s", err)
				return
			}
			defer in.Close()
			httputil.UpgradeConnection(c.Request, out)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			watchHangup(in, cancel)
			<-ctx.Done() // what the log read of a request waits for
			close(done)
		})
		srv := httptest.NewServer(r)
		conn, err := net.Dial("tcp", srv.Listener.Addr().String())
		if err != nil {
			t.Fatalf("unexpected error connecting: %s", err)
		}
		if _, err := fmt.Fprint(conn, "GET /logs HTTP/1.1\r\nHost: test\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n"); err != nil {
			t.Fatalf("write: %s", err)
		}
		br := bufio.NewReader(conn)
		for { // read the response, an unread one would turn the close into a reset
			line, err := br.ReadString('\n')
			if err != nil {
				t.Fatalf("unexpected error reading the response headers: %s", err)
			}
			if line == "\r\n" {
				break
			}
		}
		time.Sleep(200 * time.Millisecond) // let the handler get to its blocking read
		tcp := conn.(*net.TCPConn)
		if tst.reset {
			_ = tcp.SetLinger(0) // close with a reset, the peer is gone for good
			conn.Close()
		} else {
			_ = tcp.CloseWrite() // no more input, the output is still wanted
			defer conn.Close()
		}

		select {
		case <-done:
			if !tst.ends {
				t.Errorf("failed test %d - the log stream of a client that only closed its input ended", i)
			}
		case <-time.After(2 * time.Second):
			if tst.ends {
				t.Errorf("failed test %d - the log stream of a client that hung up did not end", i)
			}
		}
	}
}

func TestLogStreamsDoNotKeepTheConnection(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := model.New()
	if err != nil {
		t.Fatalf("unexpected error creating database: %s", err)
	}
	kub := &attachBackend{attached: make(chan attachCall, 1), logs: make(chan *backend.LogOptions, 20)}
	cr := &ContextRouter{DB: db, Backend: kub, Events: events.New()}
	tainr := &types.Container{Name: "logstream", Image: "alpine:3.20", Running: true}
	if err := db.SaveContainer(tainr); err != nil {
		t.Fatalf("unexpected error saving container: %s", err)
	}
	router := gin.New()
	router.GET("/containers/:id/logs", func(c *gin.Context) { ContainerLogs(cr, c) })
	srv := httptest.NewServer(router)
	defer srv.Close()

	followOnce := func() {
		conn, err := net.Dial("tcp", srv.Listener.Addr().String())
		if err != nil {
			t.Fatalf("dial: %s", err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := fmt.Fprintf(conn, "GET /containers/%s/logs?follow=1 HTTP/1.1\r\nHost: kubedock\r\n\r\n", tainr.ID); err != nil {
			t.Fatalf("write: %s", err)
		}
		if _, err := io.ReadAll(conn); err != nil {
			t.Fatalf("read: %s", err)
		}
	}
	followOnce()
	time.Sleep(200 * time.Millisecond)
	before := openFDs(t)
	for i := 0; i < 10; i++ {
		followOnce()
	}
	time.Sleep(500 * time.Millisecond)
	if n := openFDs(t); n > before {
		t.Errorf("%d descriptors are still open after %d followed log streams", n-before, 10)
	}
}

func openFDs(t *testing.T) int {
	fls, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Skipf("no /proc/self/fd: %s", err)
	}
	return len(fls)
}
