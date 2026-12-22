package dind

import (
	"bufio"
	"context"
	"path/filepath"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// TestProxy pins what the proxy sends to the kubedock it belongs to: the
// path of the docker socket request, its query, and its headers.
func TestProxy(t *testing.T) {
	var got *http.Request
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		w.WriteHeader(http.StatusAccepted)
	}))
	defer remote.Close()

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Any("/*proxyPath", New("", remote.URL).proxy)
	proxy := httptest.NewServer(router)
	defer proxy.Close()

	req, err := http.NewRequest(http.MethodGet, proxy.URL+"/v1.41/containers/json?all=true", nil)
	if err != nil {
		t.Fatalf("unexpected error creating request: %s", err)
	}
	req.Header.Set("X-Test-Header", "kept")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("unexpected error doing the request: %s", err)
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusAccepted {
		t.Errorf("expected the status of the kubedock endpoint to be returned, got %d", res.StatusCode)
	}
	if got == nil {
		t.Fatal("the kubedock endpoint did not receive a request")
	}
	if got.URL.Path != "/v1.41/containers/json" {
		t.Errorf("expected the path of the request to be sent, got %s", got.URL.Path)
	}
	if got.URL.RawQuery != "all=true" {
		t.Errorf("expected the query of the request to be sent, got %s", got.URL.RawQuery)
	}
	if got.Host != strings.TrimPrefix(remote.URL, "http://") {
		t.Errorf("expected the host of the kubedock url, got %s", got.Host)
	}
	if got.Header.Get("X-Test-Header") != "kept" {
		t.Errorf("expected the headers of the request to be sent, got %v", got.Header)
	}
	// the proxy adds its own forwarding header, after the rewrite
	if got.Header.Get("X-Forwarded-For") == "" {
		t.Errorf("expected a forwarding header, got %v", got.Header)
	}
}

// TestProxyDropsHopByHopHeaders checks that the headers that only belong to
// one hop do not reach the kubedock behind the proxy. The reverse proxy takes
// them out of the request it sends before it calls the rewrite, so a rewrite
// that puts the headers of the inbound request back undoes that.
func TestProxyDropsHopByHopHeaders(t *testing.T) {
	var got http.Header
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.WriteHeader(http.StatusAccepted)
	}))
	defer remote.Close()

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Any("/*proxyPath", New("", remote.URL).proxy)
	conn, err := net.Dial("tcp", startProxy(t, router))
	if err != nil {
		t.Fatalf("dial: %s", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))

	// written by hand, as an http client of its own takes some of these out
	fmt.Fprint(conn, "GET /v1.41/containers/json HTTP/1.1\r\n"+
		"Host: kubedock\r\n"+
		"X-Test-Header: kept\r\n"+
		"Connection: keep-alive, X-Custom-Hop\r\n"+
		"Keep-Alive: timeout=5\r\n"+
		"Proxy-Authorization: Basic c2VjcmV0\r\n"+
		"Proxy-Connection: keep-alive\r\n"+
		"TE: trailers\r\n"+
		"X-Custom-Hop: gone\r\n"+
		"\r\n")
	res, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatalf("read: %s", err)
	}
	if !strings.Contains(res, "202") {
		t.Errorf("expected the status of the kubedock endpoint to be returned, got %q", res)
	}

	// TE is absent from the list: the proxy sets it to "trailers" itself
	// when the request announces it
	for _, h := range []string{"Connection", "Keep-Alive", "Proxy-Authorization", "Proxy-Connection", "X-Custom-Hop"} {
		if v := got.Get(h); v != "" {
			t.Errorf("expected %s not to reach the kubedock, but got %q", h, v)
		}
	}
	if got.Get("X-Test-Header") != "kept" {
		t.Errorf("expected the headers of the request to be sent, got %v", got)
	}
}

// startProxy serves router on a free port and answers its address.
func startProxy(t *testing.T, router *gin.Engine) string {
	t.Helper()
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://")
}

// TestProxyKeepsForwardedChainOnUnixSocket checks that a chain of
// X-Forwarded-For headers survives the proxy when the client comes
// over the unix socket it listens on, where RemoteAddr is "@" and
// does not parse as host:port.
func TestProxyKeepsForwardedChainOnUnixSocket(t *testing.T) {
	var got http.Header
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.WriteHeader(http.StatusAccepted)
	}))
	defer remote.Close()

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Any("/*proxyPath", New("", remote.URL).proxy)

	sock := filepath.Join(t.TempDir(), "dind.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("unexpected error listening: %s", err)
	}
	go func() { _ = router.RunListener(ln) }()

	client := &http.Client{Transport: &http.Transport{DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
		return net.Dial("unix", sock)
	}}}
	req, err := http.NewRequest(http.MethodGet, "http://dind/v1.41/containers/json", nil)
	if err != nil {
		t.Fatalf("unexpected error creating request: %s", err)
	}
	req.Header.Set("X-Forwarded-For", "10.0.0.1, 10.0.0.2")
	res, err := client.Do(req)
	if err != nil {
		t.Fatalf("unexpected error doing the request: %s", err)
	}
	defer res.Body.Close()

	if got.Get("X-Forwarded-For") != "10.0.0.1, 10.0.0.2" {
		t.Errorf("expected the incoming chain to survive, got %q", got.Get("X-Forwarded-For"))
	}
}
