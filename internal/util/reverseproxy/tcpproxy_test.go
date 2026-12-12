package reverseproxy

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

func helloServer(host string, port int, stop chan struct{}) error {
	l, err := net.Listen("tcp", net.JoinHostPort(host, fmt.Sprintf("%d", port)))
	if err != nil {
		return err
	}
	defer l.Close()

	var done atomic.Bool
	go func() {
		<-stop
		done.Store(true)
		l.Close()
	}()

	for {
		if done.Load() {
			return nil
		}
		conn, err := l.Accept()
		if err != nil {
			if done.Load() {
				return nil
			}
			return err
		}
		conn.Write([]byte("Hello!\n"))
		conn.Close()
	}
}

func callServer(host string, port int) (string, error) {
	conn, err := net.Dial("tcp", net.JoinHostPort(host, fmt.Sprintf("%d", port)))
	if err != nil {
		return "", err
	}
	defer conn.Close()
	buf := bufio.NewReader(conn)
	return buf.ReadString('\n')
}

func TestProxyNormal(t *testing.T) {
	stopP := make(chan struct{}, 1)
	req := Request{
		LocalPort:  30390,
		RemoteIP:   "127.0.0.1",
		RemotePort: 30391,
		StopCh:     stopP,
		MaxRetry:   2,
	}

	if err := Proxy(req); err != nil {
		t.Errorf("unexpected error starting proxy: %s", err)
	}

	stopS := make(chan struct{}, 1)
	go func() {
		if err := helloServer("127.0.0.1", 30391, stopS); err != nil {
			t.Errorf("unexpected error running helloServer: %s", err)
		}
	}()

	<-time.After(time.Second)

	res, err := callServer("127.0.0.1", 30390)
	if err != nil {
		t.Errorf("unexpected error calling helloServer via proxy: %s", err)
	}

	if res != "Hello!\n" {
		t.Errorf("unexpected answer calling helloServer via proxy: %s", res)
	}

	stopP <- struct{}{}
	stopS <- struct{}{}
}

func TestProxyRefused(t *testing.T) {
	stopP := make(chan struct{}, 1)
	req := Request{
		LocalPort:  30490,
		RemoteIP:   "127.0.0.1",
		RemotePort: 30392,
		StopCh:     stopP,
		MaxRetry:   1,
	}

	if err := Proxy(req); err != nil {
		t.Errorf("unexpected error starting proxy: %s", err)
	}

	_, err := callServer("127.0.0.1", 30490)
	if err == nil {
		t.Errorf("expected error calling helloServer via proxy but didn't get any")
	}

	stopP <- struct{}{}
}

func TestProxyNotReady(t *testing.T) {
	stopP := make(chan struct{}, 1)
	req := Request{
		LocalPort:  30590,
		RemoteIP:   "127.0.0.1",
		RemotePort: 30393,
		StopCh:     stopP,
		MaxRetry:   2,
	}

	if err := Proxy(req); err != nil {
		t.Errorf("unexpected error starting proxy: %s", err)
	}

	<-time.After(time.Second)

	res, err := callServer("127.0.0.1", 30590)
	if err != io.EOF {
		t.Errorf("unexpected error calling helloServer via proxy: %s", err)
	}

	if res != "" {
		t.Errorf("unexpected answer calling helloServer via proxy: %s", res)
	}

	stopS := make(chan struct{}, 1)
	go func() {
		if err := helloServer("127.0.0.1", 30393, stopS); err != nil {
			t.Errorf("unexpected error running helloServer: %s", err)
		}
	}()

	<-time.After(time.Second)

	res, err = callServer("127.0.0.1", 30590)
	if err != nil {
		t.Errorf("unexpected error calling helloServer via proxy: %s", err)
	}

	if res != "Hello!\n" {
		t.Errorf("unexpected answer calling helloServer via proxy: %s", res)
	}

	stopP <- struct{}{}
	stopS <- struct{}{}
}

func TestProxyIPv6Normal(t *testing.T) {
	stopP := make(chan struct{}, 1)
	req := Request{
		LocalPort:  30690,
		RemoteIP:   "::1",
		RemotePort: 30691,
		StopCh:     stopP,
		MaxRetry:   2,
	}

	if err := Proxy(req); err != nil {
		t.Errorf("unexpected error starting proxy: %s", err)
	}

	stopS := make(chan struct{}, 1)
	go func() {
		if err := helloServer("::1", 30691, stopS); err != nil {
			t.Errorf("unexpected error running helloServer: %s", err)
		}
	}()

	<-time.After(time.Second)

	res, err := callServer("::1", 30690)
	if err != nil {
		t.Errorf("unexpected error calling helloServer via proxy: %s", err)
	}

	if res != "Hello!\n" {
		t.Errorf("unexpected answer calling helloServer via proxy: %s", res)
	}

	stopP <- struct{}{}
	stopS <- struct{}{}
}

func TestProxyWithListener(t *testing.T) {
	l, err := net.Listen("tcp", "0.0.0.0:30790")
	if err != nil {
		t.Fatalf("unexpected error binding listener: %s", err)
	}

	stopP := make(chan struct{}, 1)
	req := Request{
		LocalPort:  30790,
		RemoteIP:   "127.0.0.1",
		RemotePort: 30791,
		StopCh:     stopP,
		MaxRetry:   2,
		Listener:   l,
	}

	if err := Proxy(req); err != nil {
		t.Errorf("unexpected error starting proxy with listener: %s", err)
	}

	stopS := make(chan struct{}, 1)
	go func() {
		if err := helloServer("127.0.0.1", 30791, stopS); err != nil {
			t.Errorf("unexpected error running helloServer: %s", err)
		}
	}()

	<-time.After(time.Second)

	res, err := callServer("127.0.0.1", 30790)
	if err != nil {
		t.Errorf("unexpected error calling helloServer via proxy: %s", err)
	}

	if res != "Hello!\n" {
		t.Errorf("unexpected answer calling helloServer via proxy: %s", res)
	}

	stopP <- struct{}{}
	stopS <- struct{}{}
}

// TestProxyClientClose checks that the container sees the end of input when
// the client closes its side, and that its reply still reaches the client.
func TestProxyClientClose(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:30891")
	if err != nil {
		t.Fatalf("unexpected error listening: %s", err)
	}
	defer l.Close()
	got := make(chan string, 1)
	go func() {
		for {
			// the proxy also connects to check that the container listens
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				in, _ := io.ReadAll(conn)
				if len(in) > 0 {
					got <- string(in)
					conn.Write([]byte("bye\n"))
				}
			}()
		}
	}()

	stopP := make(chan struct{}, 1)
	defer func() { stopP <- struct{}{} }()
	if err := Proxy(Request{LocalPort: 30890, RemoteIP: "127.0.0.1", RemotePort: 30891, StopCh: stopP, MaxRetry: 2}); err != nil {
		t.Fatalf("unexpected error starting proxy: %s", err)
	}

	conn, err := net.Dial("tcp", "127.0.0.1:30890")
	if err != nil {
		t.Fatalf("unexpected error calling the proxy: %s", err)
	}
	defer conn.Close()
	conn.Write([]byte("hello"))
	conn.(*net.TCPConn).CloseWrite()

	select {
	case in := <-got:
		if in != "hello" {
			t.Errorf("expected the container to read hello, got %q", in)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("the container did not see the end of input after the client closed")
	}
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if res, err := bufio.NewReader(conn).ReadString('\n'); err != nil || res != "bye\n" {
		t.Errorf("expected the reply after the client closed, got %q, %v", res, err)
	}
}
