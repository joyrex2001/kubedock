package server

import (
	"context"
	"os"

	"github.com/gin-gonic/gin"
	"github.com/spf13/viper"
	"k8s.io/klog"

	"github.com/joyrex2001/kubedock/internal/backend"
	"github.com/joyrex2001/kubedock/internal/config"
	"github.com/joyrex2001/kubedock/internal/server/httputil"
	"github.com/joyrex2001/kubedock/internal/server/routes"
	"github.com/joyrex2001/kubedock/internal/server/routes/common"
)

// Server is the API server.
type Server struct {
	kub backend.Backend
}

// New will instantiate a Server object.
func New(kub backend.Backend) *Server {
	return &Server{kub: kub}
}

// Run will initialize the http api server and configure all available
// routers.
func (s *Server) Run(ctx context.Context) error {
	if !klog.V(2) {
		gin.SetMode(gin.ReleaseMode)
	}

	// a version kubedock cannot report stops it at start, rather than
	// making clients send what it does not handle
	if err := config.CheckDockerAPIVersion(viper.GetString("server.docker-api-version")); err != nil {
		return err
	}

	router := s.getGinEngine(ctx)
	router.SetTrustedProxies(nil)

	socket := viper.GetString("server.socket")
	port := viper.GetString("server.listen-addr")

	tls := viper.GetBool("server.tls-enable")
	cert := viper.GetString("server.tls-cert-file")
	key := viper.GetString("server.tls-key-file")

	// both listeners report here, and only one of them is waited for: a
	// channel that fits one error would park the sender of the other one
	errch := make(chan error, 2)

	go func() {
		if tls {
			errch <- router.RunTLS(port, cert, key)
		} else {
			errch <- router.Run(port)
		}
		klog.Infof("api server started listening on %s", port)
	}()

	if socket != "" {
		go func() {
			errch <- router.RunUnix(socket)
		}()
		klog.Infof("api server started listening on %s", socket)
	}

	var err error
	select {
	case err = <-errch:
		break
	case <-ctx.Done():
		break
	}

	if socket != "" {
		if err := os.Remove(socket); err != nil {
			klog.Errorf("error removing socket: %s", err)
		}
	}

	return err
}

// getGinEngine will return a gin.Engine router and configure the
// appropriate middleware.
func (s *Server) getGinEngine(ctx context.Context) *gin.Engine {
	router := gin.New()
	router.Use(httputil.VersionAliasMiddleware(router))
	router.Use(gin.Logger())
	router.Use(httputil.RequestLoggerMiddleware())
	router.Use(httputil.ResponseLoggerMiddleware())
	router.Use(gin.Recovery())

	insp := viper.GetBool("registry.inspector")
	if insp {
		klog.Infof("image inspector enabled")
	}

	pfwrd := viper.GetBool("port-forward")
	if pfwrd {
		klog.Infof("port-forwarding services to 127.0.0.1")
	}

	revprox := viper.GetBool("reverse-proxy")
	if revprox && !pfwrd {
		klog.Infof("enabled reverse-proxy services via 0.0.0.0 on the kubedock host")
	}
	if revprox && pfwrd {
		klog.Infof("ignored reverse-proxy as port-forward is enabled")
		revprox = false
	}

	prea := viper.GetBool("pre-archive")
	if prea {
		klog.Infof("copying archives without starting containers enabled (max %d configmaps per container)", viper.GetInt("pre-archive-max-configmaps"))
	}

	reqcpu := viper.GetString("kubernetes.request-cpu")
	if reqcpu != "" {
		klog.Infof("default cpu request: %s", reqcpu)
	}
	reqmem := viper.GetString("kubernetes.request-memory")
	if reqmem != "" {
		klog.Infof("default memory request: %s", reqmem)
	}
	reqes := viper.GetString("kubernetes.request-ephemeral-storage")
	if reqes != "" {
		klog.Infof("default ephemeral-storage request: %s", reqes)
	}

	runasuid := viper.GetString("kubernetes.runas-user")
	if runasuid != "" {
		klog.Infof("default runas user: %s", runasuid)
	}

	nodesel := viper.GetString("kubernetes.node-selector")
	if nodesel != "" {
		klog.Infof("default node selector: %s", nodesel)
	}

	pulpol := viper.GetString("kubernetes.pull-policy")
	klog.Infof("default image pull policy: %s", pulpol)

	sa := viper.GetString("kubernetes.service-account")
	klog.Infof("service account used in deployments: %s", sa)

	podprfx := viper.GetString("kubernetes.pod-name-prefix")
	klog.Infof("pod name prefix: %s", podprfx)

	ads := viper.GetInt64("kubernetes.active-deadline-seconds")

	icm := viper.GetBool("ignore-container-memory")
	mal := viper.GetBool("memory-as-limit")

	pollRate := viper.GetFloat64("server.poll-rate")
	pollBurst := viper.GetInt("server.poll-burst")
	watch := viper.GetBool("server.status-watch")

	klog.Infof("using namespace: %s", viper.GetString("kubernetes.namespace"))

	apiv := viper.GetString("server.docker-api-version")
	klog.Infof("docker api version: %s", apiv)

	cr, err := common.NewContextRouter(s.kub, common.Config{
		Inspector:               insp,
		RequestCPU:              reqcpu,
		RequestMemory:           reqmem,
		RequestEphemeralStorage: reqes,
		ServiceAccount:          sa,
		RunasUser:               runasuid,
		NodeSelector:            nodesel,
		PullPolicy:              pulpol,
		PortForward:             pfwrd,
		ReverseProxy:            revprox,
		PreArchive:              prea,
		NamePrefix:              podprfx,
		ActiveDeadlineSeconds:   ads,
		IgnoreContainerMemory:   icm,
		MemoryAsLimit:           mal,
		PollRate:                pollRate,
		PollBurst:               pollBurst,
		DockerAPIVersion:        apiv,
	})
	if err != nil {
		klog.Errorf("error setting up context: %s", err)
	}

	if watch {
		go common.WatchContainerStatus(ctx, cr)
	} else {
		klog.Infof("pod watch disabled, the state of a container follows its pod only when a request asks for it")
	}

	routes.RegisterDockerRoutes(router, cr)
	routes.RegisterLibpodRoutes(router, cr)

	return router
}
