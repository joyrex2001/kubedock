package backend

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"net"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/joyrex2001/kubedock/internal/model/types"
	"github.com/joyrex2001/kubedock/internal/util/podtemplate"
)

// Backend is the interface to orchestrate and manage kubernetes objects.
type Backend interface {
	StartContainer(*types.Container) (DeployState, error)
	AttachContainer(*types.Container, io.Reader, io.Writer, io.Writer, bool) error
	GetContainerStatus(*types.Container) (DeployState, int, error)
	WatchContainers(<-chan struct{}, func(string, DeployState, int, string)) error
	CreatePortForwards(*types.Container)
	CreateReverseProxies(*types.Container)
	GetPodIP(*types.Container) (string, error)
	DeleteAll() error
	DeleteWithKubedockID(string) error
	DeleteContainer(*types.Container) error
	DeleteOlderThan(time.Duration) error
	WatchDeleteContainer(*types.Container) (chan struct{}, error)
	CopyFromContainer(*types.Container, string, io.Writer) error
	CopyToContainer(*types.Container, io.Reader, string, bool) error
	GetFileModeInContainer(tainr *types.Container, path string) (fs.FileMode, error)
	FileExistsInContainer(tainr *types.Container, path string) (bool, error)
	ExecContainer(*types.Container, *types.Exec, io.Reader, io.Writer) (int, error)
	GetContainerUser(*types.Container) (*ContainerUser, error)
	GetLogs(context.Context, *types.Container, *LogOptions, chan struct{}, io.Writer) error
	GetLogsRaw(context.Context, *types.Container, *LogOptions, chan struct{}, io.Writer) error
	GetImageExposedPorts(string) (map[string]struct{}, error)
	CreateVolume(string) error
	DeleteVolume(string) error
}

// instance is the internal representation of the Backend object.
type instance struct {
	cli               kubernetes.Interface
	cfg               *rest.Config
	podTemplate       *corev1.Pod
	containerTemplate corev1.Container
	initImage         string
	dindImage         string
	disableDind       bool
	imagePullSecrets  []string
	namespace         string
	timeOut           int
	kuburl            string
	disableServices   bool
	maxPreArchiveCMs  int
	waitKubelet       bool
	holdPorts         bool
	copyHelper        bool
	namedVolumes      string
	volumeSize        resource.Quantity
	mountSAToken      bool
	listeners         map[int]net.Listener
	listenersMu       sync.Mutex
}

// Config is the structure to instantiate a Backend object
type Config struct {
	// Client is the kubernetes clientset
	Client kubernetes.Interface
	// RestConfig is the kubernetes config
	RestConfig *rest.Config
	// Namespace is the namespace in which all actions are performed
	Namespace string
	// ImagePullSecrets is an optional list of image pull secrets that need
	// to be added to the used pod templates
	ImagePullSecrets []string
	// InitImage is the image that is used as init container to prepare vols
	InitImage string
	// DindImage is the image that is used as a sidecar container to
	// support docker-in-docker
	DindImage string
	// DisableDind will disable docker-in-docker support when set to true
	DisableDind bool
	// TimeOut is the max amount of time to wait until a container started
	// or deleted.
	TimeOut time.Duration
	// PodTemplate refers to an optional file containing a pod resource that
	// should be used as the base for creating pod resources.
	PodTemplate string
	// KubedockURL contains the url of this kubedock instance, to be used in
	// docker-in-docker instances/sidecars.
	KubedockURL string

	// Disable the creation of services. A networking solution such as kubedock-dns
	// should be used.
	DisableServices bool

	// MaxPreArchiveConfigMaps is the maximum number of configmaps that
	// --pre-archive may create for a single container (one per file). A
	// container with more pre-archived files fails to start. 0 disables
	// the limit.
	MaxPreArchiveConfigMaps int

	// WaitKubeletReady makes kubedock wait until the kubelet of the node
	// a container is scheduled on serves logs, before using the container.
	WaitKubeletReady bool

	// ReverseProxy keeps the random ports mapped to a container bound until
	// its reverse proxies take them over, so they can't be claimed by
	// anything else in the meantime.
	ReverseProxy bool

	// EnableCopyHelper installs the kubedock binary in every container, and
	// uses it, rather than tar and sh in the image, to copy files to and
	// from containers.
	EnableCopyHelper bool

	// MountServiceAccountToken mounts the token of the service account of
	// the pod in the deployed containers, for the rare workload that talks
	// to the kubernetes api itself.
	MountServiceAccountToken bool

	// NamedVolumes selects how docker volumes (mounts of type volume, and
	// binds that do not point to a local path) are backed. Empty means they
	// are not backed at all, "pvc" backs every volume with a persistent
	// volume claim.
	NamedVolumes string

	// NamedVolumeSize is the storage that is requested for the persistent
	// volume claim of a docker volume. Empty means 1Gi.
	NamedVolumeSize string
}

// New will return a Backend instance.
func New(cfg Config) (Backend, error) {
	pod := &corev1.Pod{}
	if cfg.PodTemplate != "" {
		var err error
		pod, err = podtemplate.PodFromFile(cfg.PodTemplate)
		if err != nil {
			return nil, fmt.Errorf("error opening podtemplate: %w", err)
		}
	}

	if cfg.NamedVolumes != "" && cfg.NamedVolumes != namedVolumesPVC {
		return nil, fmt.Errorf("unsupported named volume backend '%s' (supported: '%s')", cfg.NamedVolumes, namedVolumesPVC)
	}
	// the size only matters when volumes are backed by claims, so a bad
	// value does not keep a server that does not use them from starting
	var volumeSize resource.Quantity
	if cfg.NamedVolumes == namedVolumesPVC {
		size := cfg.NamedVolumeSize
		if size == "" {
			size = defaultNamedVolumeSize
		}
		var err error
		volumeSize, err = resource.ParseQuantity(size)
		if err != nil {
			return nil, fmt.Errorf("invalid named volume size '%s': %w", size, err)
		}
	}

	return &instance{
		cli:               cfg.Client,
		cfg:               cfg.RestConfig,
		initImage:         cfg.InitImage,
		dindImage:         cfg.DindImage,
		disableDind:       cfg.DisableDind,
		namespace:         cfg.Namespace,
		imagePullSecrets:  cfg.ImagePullSecrets,
		podTemplate:       pod,
		containerTemplate: podtemplate.ContainerFromPod(pod),
		kuburl:            cfg.KubedockURL,
		timeOut:           int(cfg.TimeOut.Seconds()),
		disableServices:   cfg.DisableServices,
		maxPreArchiveCMs:  cfg.MaxPreArchiveConfigMaps,
		waitKubelet:       cfg.WaitKubeletReady,
		holdPorts:         cfg.ReverseProxy,
		copyHelper:        cfg.EnableCopyHelper,
		mountSAToken:      cfg.MountServiceAccountToken,
		namedVolumes:      cfg.NamedVolumes,
		volumeSize:        volumeSize,
	}, nil
}
