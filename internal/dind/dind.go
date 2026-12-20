package dind

import (
	"net"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/fsnotify/fsnotify"
	"github.com/gin-gonic/gin"
	"k8s.io/klog"
)

// Dind is the docker-in-docker proxy server.
type Dind struct {
	kuburl string
	sock   string
}

// New will instantiate a Dind object.
func New(sock, kuburl string) *Dind {
	return &Dind{
		kuburl: kuburl,
		sock:   sock,
	}
}

// shutDownHandler will watch the path where the docker socket resides (in the
// background). It will terminates the daemon (exit) when a file called 'shutdown'
// is created/remove/touched.
func (d *Dind) shutdownHandler() error {
	path := filepath.Dir(d.sock)
	shutdown := "shutdown"

	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}

	if err := watcher.Add(path); err != nil {
		return err
	}

	klog.Infof("watching %s/%s for activity", path, shutdown)

	go func() {
		for event := range watcher.Events {
			if strings.HasSuffix(event.Name, shutdown) {
				klog.Infof("exit signal received...")
				os.Exit(0)
			}
		}
	}()

	return nil
}

// proxy forwards the request to the configured kubedock endpoint.
func (d *Dind) proxy(c *gin.Context) {
	remote, err := url.Parse(d.kuburl)
	if err != nil {
		klog.Errorf("error parsing kubedock url `%s`: %s", d.kuburl, err)
		return
	}

	// a reverse proxy may have either a Director (deprecated in go 1.26) or
	// a Rewrite, not both, so this does not start from
	// NewSingleHostReverseProxy, which sets the first one
	proxy := httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			// pr.Out is the clone that is sent, with the hop by hop headers
			// already taken out of it: it must not be replaced with the
			// headers of the request that came in, as that puts
			// Connection, Proxy-Authorization and the rest back
			pr.Out.Host = remote.Host
			pr.Out.URL.Scheme = remote.Scheme
			pr.Out.URL.Host = remote.Host
			pr.Out.URL.Path = c.Param("proxyPath")
			// in Rewrite mode the proxy strips the forwarding headers of
			// the request that came in before Rewrite runs, so hand the
			// chain back. This hop is appended by hand, as
			// SetXForwarded drops the whole chain when RemoteAddr does
			// not parse as host:port, which it does not on the unix
			// socket this proxy listens on
			pr.Out.Header["X-Forwarded-For"] = pr.In.Header["X-Forwarded-For"]
			if host, _, err := net.SplitHostPort(pr.Out.RemoteAddr); err == nil {
				pr.Out.Header["X-Forwarded-For"] = append(pr.Out.Header["X-Forwarded-For"], host)
			}
		},
	}

	proxy.ServeHTTP(c.Writer, c.Request)
}

// Run will initialize the http api server and start the proxy.
func (d *Dind) Run() error {
	if !klog.V(2) {
		gin.SetMode(gin.ReleaseMode)
	}

	if err := d.shutdownHandler(); err != nil {
		return err
	}

	r := gin.Default()

	r.Any("/*proxyPath", d.proxy)

	klog.Infof("start listening on %s", d.sock)
	if err := r.RunUnix(d.sock); err != nil {
		return err
	}

	return nil
}
