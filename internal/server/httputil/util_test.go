package httputil

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// TestRequestLoggerMiddlewareStreams checks that, at the default verbosity,
// the handler reads the body while the client still sends it: the body does
// not end until the handler has its first bytes, so a middleware that reads
// the whole body first never lets the request finish.
func TestRequestLoggerMiddlewareStreams(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(RequestLoggerMiddleware())
	firstChunk := make(chan []byte, 1)
	var received []byte
	router.PUT("/upload", func(c *gin.Context) {
		buf := make([]byte, 1024)
		n, err := io.ReadFull(c.Request.Body, buf)
		if err != nil {
			c.Status(http.StatusBadRequest)
			return
		}
		firstChunk <- buf[:n]
		rest, err := io.ReadAll(c.Request.Body)
		if err != nil {
			c.Status(http.StatusBadRequest)
			return
		}
		received = append(buf[:n], rest...)
		c.Status(http.StatusOK)
	})

	body := bytes.Repeat([]byte("kubedock"), 64*1024)
	pr, pw := io.Pipe()
	done := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/upload", pr))
		done <- w.Code
	}()

	if _, err := pw.Write(body[:4096]); err != nil {
		t.Fatalf("unexpected error writing the first part: %s", err)
	}
	select {
	case <-firstChunk:
	case <-time.After(5 * time.Second):
		pw.CloseWithError(io.ErrUnexpectedEOF)
		<-done
		t.Fatalf("the handler got nothing before the client finished sending: the middleware buffers the body")
	}
	if _, err := pw.Write(body[4096:]); err != nil {
		t.Fatalf("unexpected error writing the rest: %s", err)
	}
	pw.Close()

	select {
	case code := <-done:
		if code != http.StatusOK {
			t.Errorf("expected 200, but got %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("the request did not finish")
	}
	if !bytes.Equal(received, body) {
		t.Errorf("the handler got %d bytes that differ from the %d sent", len(received), len(body))
	}
}

// TestResponseLoggerMiddlewareDoesNotKeepResponse checks that, at the
// default verbosity, the handler writes to the response directly rather than
// to a writer that keeps a copy of everything written.
func TestResponseLoggerMiddlewareDoesNotKeepResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(ResponseLoggerMiddleware())
	wrapped := true
	router.GET("/download", func(c *gin.Context) {
		_, wrapped = c.Writer.(*reponseWriter)
		c.String(http.StatusOK, "data")
	})

	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/download", nil))
	if w.Code != http.StatusOK || w.Body.String() != "data" {
		t.Errorf("expected 200 and the body, but got %d %q", w.Code, w.Body.String())
	}
	if wrapped {
		t.Errorf("the response goes through the logging writer, which keeps all of it in memory")
	}
}
