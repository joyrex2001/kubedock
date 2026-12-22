package common

import (
	"sync/atomic"

	"golang.org/x/time/rate"

	"github.com/joyrex2001/kubedock/internal/backend"
	"github.com/joyrex2001/kubedock/internal/events"
	"github.com/joyrex2001/kubedock/internal/model"
)

const (
	// DefaultPollRate defines maximum polling request per second towards the backend
	DefaultPollRate = 1
	// DefaultPollBurst defines maximum burst poll requests towards the backend
	DefaultPollBurst = 3
)

// Config is the structure to instantiate a Router object
type Config struct {
	// Inspector specifies if the image inspect feature is enabled
	Inspector bool
	// PortForward specifies if the the services should be port-forwarded
	PortForward bool
	// ReverseProxy enables a reverse-proxy to the services via 0.0.0.0 on the kubedock host
	ReverseProxy bool
	// RequestCPU contains an optional default k8s cpu request
	RequestCPU string
	// RequestMemory contains an optional default k8s memory request
	RequestMemory string
	// RequestEphemeralStorage contains an optional default k8s ephemeral-storage request
	RequestEphemeralStorage string
	// RunasUser contains the UID to run pods as
	RunasUser string
	// PullPolicy contains the default pull policy for images
	PullPolicy string
	// PreArchive will enable copying files without starting containers
	PreArchive bool
	// ServiceAccount contains the service account name to be used for running containers
	ServiceAccount string
	// ActiveDeadlineSeconds contains the active deadline seconds to be used for running containers
	ActiveDeadlineSeconds int64
	// NamePrefix contains a prefix for the names used for the container deployments (optional).
	NamePrefix string
	// NodeSelector contains a comma-separated list of key=value pairs that is used to schedule pods to specific nodes
	NodeSelector string
	// IgnoreContainerMemory is used to ignore Docker memory settings and use requests/limits from Kubedock config
	IgnoreContainerMemory bool

	// MemoryAsLimit uses the memory a container asks for as its k8s limit
	// as well as its request, so that a workload is capped at what it declared
	// instead of only reserving it.
	MemoryAsLimit bool
	// PollRate defines maximum polling requests per second towards the backend.
	// Defaults to DefaultPollRate if zero.
	PollRate float64
	// PollBurst defines the maximum burst of poll requests towards the backend.
	// Defaults to DefaultPollBurst if zero.
	PollBurst int

	// DockerAPIVersion is the docker api version reported to clients.
	// Defaults to config.DockerAPIVersion if empty.
	DockerAPIVersion string
}

// ContextRouter is the object that contains shared context for the kubedock API endpoints.
type ContextRouter struct {
	Config  Config
	DB      *model.Database
	Backend backend.Backend
	Events  events.Events
	Limiter *rate.Limiter
	// watching records whether the pod watch is keeping the state of the
	// containers in step. A list that does not ask kubernetes then reports
	// the state the watch last recorded, and one that does ask is only
	// needed when the watch is off or did not come up.
	watching atomic.Bool
}

// Watching reports whether the pod watch is running and keeping the state
// of the containers in step.
func (cr *ContextRouter) Watching() bool {
	return cr.watching.Load()
}

// SetWatching records whether the pod watch is running.
func (cr *ContextRouter) SetWatching(watching bool) {
	cr.watching.Store(watching)
}

// NewContextRouter will instantiate a ContextRouter object.
func NewContextRouter(kub backend.Backend, cfg Config) (*ContextRouter, error) {
	db, err := model.New()
	if err != nil {
		return nil, err
	}
	pollRate := cfg.PollRate
	if pollRate <= 0 {
		pollRate = DefaultPollRate
	}
	pollBurst := cfg.PollBurst
	if pollBurst <= 0 {
		pollBurst = DefaultPollBurst
	}
	cr := &ContextRouter{
		Config:  cfg,
		DB:      db,
		Backend: kub,
		Events:  events.New(),
		Limiter: rate.NewLimiter(rate.Limit(pollRate), pollBurst),
	}
	return cr, nil
}
