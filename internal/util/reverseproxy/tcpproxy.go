package reverseproxy

import (
	"errors"
	"fmt"
	"io"
	"net"
	"sync/atomic"
	"syscall"
	"time"

	"k8s.io/klog"
)

const retryRate = 5             // number of tries per second for retry scenarios
const initialConnectTimeOut = 5 // number of seconds to try to wait before actually listening

// Request is the structure used as argument for Proxy
type Request struct {
	// LocalPort is the local port that will be selected for the reverse proxy
	LocalPort int
	// PodPort is the target port for the reverse proxy
	RemotePort int
	// RemoteIP is the target ip for the reverse proxy
	RemoteIP string
	// StopCh is the channel used to manage the reverse proxy lifecycle
	StopCh <-chan struct{}
	// MaxRetry is the maximum number of retries (equals to seconds) upon error
	// and initial connection.
	MaxRetry int
	// Listener is an optional listener that is already bound to LocalPort. When
	// set, the proxy uses it instead of binding LocalPort itself.
	Listener net.Listener
}

// Proxy will open a reverse tcp proxy, listening to the provided
// local port and proxies this to the given remote ip and destination port.
// based on: https://gist.github.com/vmihailenco/1380352
func Proxy(req Request) error {
	local := fmt.Sprintf("0.0.0.0:%d", req.LocalPort)
	remote := net.JoinHostPort(req.RemoteIP, fmt.Sprintf("%d", req.RemotePort))

	klog.Infof("start reverse-proxy %s->%s", local, remote)

	// this is a workaround to make sure that healthchecks based on log output, rather than
	// end-to-end connectivity, have a bit more slack setting up this connectivity; this
	// fixes liquibase read-timeouts whe using quarkus + postgres + liquibase.
	waitUntilRemoteAcceptsConnection(remote, initialConnectTimeOut)

	listener := req.Listener
	if listener == nil {
		var err error
		listener, err = net.Listen("tcp", local)
		if err != nil {
			return err
		}
	}

	var done atomic.Bool
	go func() {
		<-req.StopCh
		klog.Infof("stopped reverse-proxy %s->%s", local, remote)
		done.Store(true)
		listener.Close()
	}()

	go func() {
		for try := 0; try < req.MaxRetry*retryRate && !done.Load(); try++ {
			if remoteAcceptsConnection(remote) {
				klog.V(3).Infof("proxying from 127.0.0.1:%s -> %s", local, remote)
				break
			} else {
				time.Sleep(time.Second / retryRate)
			}
		}
		for !done.Load() {
			conn, err := listener.Accept()
			if err != nil {
				if !done.Load() {
					klog.Errorf("error accepting connection: %s", err)
					// a failing accept does not fix itself, and it does not
					// block either: without a pause this loops at full speed
					time.Sleep(time.Second / retryRate)
				}
				continue
			}
			klog.V(3).Infof("accepted connection for %s to %s", local, remote)
			go handleConnection(conn, local, remote, req.MaxRetry)
		}
	}()

	return nil
}

// handleConnection will proxy a single connection towards the given endpoint. If the initial
// connection fails, it will retry with a maximum of 30 tries (equal to 30 seconds). It will
// close the given connection when returned.
func handleConnection(conn net.Conn, local, remote string, maxRetry int) {
	var err error
	var conn2 net.Conn
	for try := 0; try < maxRetry*retryRate; try++ {
		conn2, err = net.DialTimeout("tcp", remote, time.Second/retryRate)
		if err == nil {
			klog.V(3).Infof("handling connection for %s", local)
			go func() {
				copyData(conn2, conn, local+"->"+remote)
				// the client is done: half-close the connection to the
				// container, so that it sees the end of its input, and its
				// replies still reach the client
				if tcp, ok := conn2.(*net.TCPConn); ok {
					tcp.CloseWrite()
				} else {
					conn2.Close()
				}
			}()
			copyData(conn, conn2, remote+"->"+local)
			conn2.Close()
			conn.Close()
			return
		}
		klog.Warningf("error dialing %s: %s (attempt: %d)", remote, err, try)
	}
	klog.Errorf("error dialing %s: max retry attempts reached", remote)
	conn.Close()
}

// copyData copies src to dst through user space. A plain io.Copy would use
// splice(2) between TCP connections, which some Linux kernels fail with EIO,
// losing the data that is already in the pipe.
func copyData(dst io.Writer, src io.Reader, direction string) {
	_, err := io.Copy(struct{ io.Writer }{dst}, struct{ io.Reader }{src})
	switch {
	case err == nil:
	case errors.Is(err, net.ErrClosed), errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE):
		klog.V(3).Infof("connection %s closed: %s", direction, err)
	default:
		klog.Warningf("error proxying %s: %s", direction, err)
	}
}

// waitUntilAcceptConnection will wait until the given remote is accepting connections,
// if given timeout seconds is passed, it will return a timeout error.
func waitUntilRemoteAcceptsConnection(remote string, timeout int) error {
	for try := 0; try < timeout*retryRate; try++ {
		if !remoteAcceptsConnection(remote) {
			time.Sleep(time.Second / retryRate)
			continue
		} else {
			return nil
		}
	}
	return fmt.Errorf("timeout connecting to %s", remote)
}

// remoteAcceptsConnection will check if the given remote is accepting connections.
func remoteAcceptsConnection(remote string) bool {
	conn, err := net.DialTimeout("tcp", remote, time.Second/retryRate)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}
