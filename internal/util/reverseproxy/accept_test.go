package reverseproxy

import (
	"net"
	"sync/atomic"
	"testing"
	"time"
)

type failListener struct{ tries atomic.Int64 }

func (l *failListener) Accept() (net.Conn, error) {
	l.tries.Add(1)
	return nil, &net.OpError{Op: "accept", Err: &net.AddrError{Err: "too many open files", Addr: "0.0.0.0:1"}}
}
func (l *failListener) Close() error   { return nil }
func (l *failListener) Addr() net.Addr { return &net.TCPAddr{} }

// A listener that keeps failing must not turn the accept loop into a spin.
func TestAcceptLoopDoesNotSpinOnErrors(t *testing.T) {
	remote, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %s", err)
	}
	defer remote.Close()
	go func() {
		for {
			c, err := remote.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()

	stop := make(chan struct{})
	ls := &failListener{}
	if err := Proxy(Request{Listener: ls, RemoteIP: "127.0.0.1", RemotePort: remote.Addr().(*net.TCPAddr).Port, StopCh: stop, MaxRetry: 1}); err != nil {
		t.Fatalf("proxy: %s", err)
	}
	time.Sleep(500 * time.Millisecond)
	close(stop)

	if n := ls.tries.Load(); n > 20 {
		t.Errorf("the accept loop ran %d times in half a second on a listener that only fails", n)
	}
}
