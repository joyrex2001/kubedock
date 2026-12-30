package cmd

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/klog"

	"github.com/joyrex2001/kubedock/internal"
	"github.com/joyrex2001/kubedock/internal/config"
	"github.com/joyrex2001/kubedock/internal/state"
)

var labels []string
var annotations []string

var serverCmd = &cobra.Command{
	Use:   "server",
	Short: "Start the kubedock api server",
	Run: func(cmd *cobra.Command, args []string) {
		flag.Set("v", viper.GetString("verbosity"))
		addDefaultAnnotations(annotations)
		addDefaultLabels(labels)
		internal.Main()
	},
}

func init() {
	rootCmd.AddCommand(serverCmd)

	serverCmd.PersistentFlags().String("listen-addr", ":2475", "Webserver listen address")
	serverCmd.PersistentFlags().String("unix-socket", "", "Unix socket to listen to (instead of port)")
	serverCmd.PersistentFlags().Bool("tls-enable", false, "Enable TLS on api server")
	serverCmd.PersistentFlags().String("tls-key-file", "", "TLS keyfile")
	serverCmd.PersistentFlags().String("tls-cert-file", "", "TLS certificate file")
	serverCmd.PersistentFlags().StringP("namespace", "n", getContextNamespace(), "Namespace in which containers should be orchestrated")
	serverCmd.PersistentFlags().String("initimage", config.Image, "Image to use as initcontainer for volume setup")
	serverCmd.PersistentFlags().String("dindimage", config.Image, "Image to use as sidecar container for docker-in-docker support")
	serverCmd.PersistentFlags().Bool("disable-dind", false, "Disable docker-in-docker support")
	serverCmd.PersistentFlags().String("pull-policy", "ifnotpresent", "Pull policy that should be applied (ifnotpresent,never,always)")
	serverCmd.PersistentFlags().String("service-account", "default", "Service account that should be used for deployed pods")
	serverCmd.PersistentFlags().Bool("service-account-token", true, "Mount the service account token in deployed pods")
	serverCmd.PersistentFlags().String("image-pull-secrets", "", "Comma separated list of image pull secrets that should be used")
	serverCmd.PersistentFlags().String("pod-template", "", "Pod file that should be used as the base for creating pods")
	serverCmd.PersistentFlags().String("pod-name-prefix", "kubedock", "The prefix of the name to be used in the created pods")
	serverCmd.PersistentFlags().BoolP("inspector", "i", false, "Enable image inspect to fetch container port config from a registry")
	serverCmd.PersistentFlags().DurationP("timeout", "t", 1*time.Minute, "Container creating/deletion timeout")
	serverCmd.PersistentFlags().DurationP("reapmax", "r", 60*time.Minute, "Reap all resources older than this time (0 disables container reaping)")
	serverCmd.PersistentFlags().String("request-cpu", "", "Default k8s cpu resource request (optionally add ,limit)")
	serverCmd.PersistentFlags().String("request-memory", "", "Default k8s memory resource request (optionally add ,limit)")
	serverCmd.PersistentFlags().String("request-ephemeral-storage", "", "Default k8s ephemeral-storage resource request (optionally add ,limit)")
	serverCmd.PersistentFlags().String("node-selector", "", "A node selector in the form of key1=value1[,key2=value2]")
	serverCmd.PersistentFlags().Int64("active-deadline-seconds", -1, "Default value for pod deadline, in seconds (a negative value means no deadline)")
	serverCmd.PersistentFlags().String("runas-user", "", "Numeric UID to run pods as (defaults to UID in image)")
	serverCmd.PersistentFlags().Bool("lock", false, "Lock namespace for this instance")
	serverCmd.PersistentFlags().Duration("lock-timeout", 15*time.Minute, "Max time trying to acquire namespace lock")
	serverCmd.PersistentFlags().StringP("verbosity", "v", "1", "Log verbosity level")
	serverCmd.PersistentFlags().BoolP("prune-start", "P", false, "Prune all existing kubedock resources before starting")
	serverCmd.PersistentFlags().Bool("port-forward", false, "Open port-forwards for all services")
	serverCmd.PersistentFlags().Bool("reverse-proxy", false, "Reverse proxy all services via 0.0.0.0 on the kubedock host as well")
	serverCmd.PersistentFlags().Bool("pre-archive", false, "Enable support for copying single files to containers without starting them")
	serverCmd.PersistentFlags().Int("pre-archive-max-configmaps", 10, "Maximum number of configmaps --pre-archive creates per container, one per file (0 disables the limit)")
	serverCmd.PersistentFlags().Bool("disable-services", false, "Disable service creation (requires a network solution such as kubedock-dns)")
	serverCmd.PersistentFlags().Bool("ignore-container-memory", false, "Ignore container memory setting and use requests/limits from global settings or container labels")
	serverCmd.PersistentFlags().Bool("memory-as-limit", false, "Use the memory of a container as its k8s limit as well as its request")
	serverCmd.PersistentFlags().Float32("kube-api-qps", 0, "Maximum QPS for requests to the Kubernetes API (0 uses client default)")
	serverCmd.PersistentFlags().Int("kube-api-burst", 0, "Maximum burst for requests to the Kubernetes API (0 uses client default)")
	serverCmd.PersistentFlags().Float64("poll-rate", 0, "Maximum polling requests per second towards the backend (0 uses default of 1)")
	serverCmd.PersistentFlags().Bool("status-watch", true, "Follow the pods of the containers instead of polling for their status (needs list and watch on pods)")
	serverCmd.PersistentFlags().Int("poll-burst", 0, "Maximum burst of poll requests towards the backend (0 uses default of 3)")
	serverCmd.PersistentFlags().String("docker-api-version", config.DockerAPIVersion, "Docker API version reported to clients, from "+config.DockerMinAPIVersion+" up to the default, the highest version kubedock implements")
	serverCmd.PersistentFlags().Bool("enable-copy-helper", false, "Install a copy helper in every container, so copying files to and from containers works without tar or a shell in the image")
	serverCmd.PersistentFlags().Bool("wait-kubelet-ready", false, "Wait until the kubelet of the node a container runs on serves logs before using the container")
	serverCmd.PersistentFlags().String("named-volumes", "", "Back docker volumes (mounts of type volume, and binds of a name rather than a path) with storage; 'pvc' uses a persistent volume claim per volume, which needs create/get/list/delete rights on persistentvolumeclaims")
	serverCmd.PersistentFlags().String("named-volume-size", "1Gi", "Storage requested for the persistent volume claim of a docker volume")
	serverCmd.PersistentFlags().String("state-configmap", state.DefaultConfigMapName, "Name of the ConfigMap used to persist Kubedock state; set to empty to disable persistence")
	serverCmd.PersistentFlags().String("state-configmap-namespace", "", "Namespace for the state ConfigMap; empty uses the Kubedock pod namespace")
	serverCmd.PersistentFlags().Duration("state-interval", state.DefaultStateInterval, "Interval between Kubedock state ConfigMap snapshots")

	viper.BindPFlag("server.listen-addr", serverCmd.PersistentFlags().Lookup("listen-addr"))
	viper.BindPFlag("server.socket", serverCmd.PersistentFlags().Lookup("unix-socket"))
	viper.BindPFlag("server.tls-enable", serverCmd.PersistentFlags().Lookup("tls-enable"))
	viper.BindPFlag("server.tls-cert-file", serverCmd.PersistentFlags().Lookup("tls-cert-file"))
	viper.BindPFlag("server.tls-key-file", serverCmd.PersistentFlags().Lookup("tls-key-file"))
	viper.BindPFlag("kubernetes.namespace", serverCmd.PersistentFlags().Lookup("namespace"))
	viper.BindPFlag("kubernetes.initimage", serverCmd.PersistentFlags().Lookup("initimage"))
	viper.BindPFlag("kubernetes.dindimage", serverCmd.PersistentFlags().Lookup("dindimage"))
	viper.BindPFlag("kubernetes.disable-dind", serverCmd.PersistentFlags().Lookup("disable-dind"))
	viper.BindPFlag("kubernetes.pull-policy", serverCmd.PersistentFlags().Lookup("pull-policy"))
	viper.BindPFlag("kubernetes.service-account", serverCmd.PersistentFlags().Lookup("service-account"))
	viper.BindPFlag("kubernetes.service-account-token", serverCmd.PersistentFlags().Lookup("service-account-token"))
	viper.BindPFlag("kubernetes.image-pull-secrets", serverCmd.PersistentFlags().Lookup("image-pull-secrets"))
	viper.BindPFlag("kubernetes.pod-template", serverCmd.PersistentFlags().Lookup("pod-template"))
	viper.BindPFlag("kubernetes.pod-name-prefix", serverCmd.PersistentFlags().Lookup("pod-name-prefix"))
	viper.BindPFlag("kubernetes.timeout", serverCmd.PersistentFlags().Lookup("timeout"))
	viper.BindPFlag("kubernetes.request-cpu", serverCmd.PersistentFlags().Lookup("request-cpu"))
	viper.BindPFlag("kubernetes.request-memory", serverCmd.PersistentFlags().Lookup("request-memory"))
	viper.BindPFlag("kubernetes.request-ephemeral-storage", serverCmd.PersistentFlags().Lookup("request-ephemeral-storage"))
	viper.BindPFlag("kubernetes.node-selector", serverCmd.PersistentFlags().Lookup("node-selector"))
	viper.BindPFlag("kubernetes.active-deadline-seconds", serverCmd.PersistentFlags().Lookup("active-deadline-seconds"))
	viper.BindPFlag("kubernetes.runas-user", serverCmd.PersistentFlags().Lookup("runas-user"))
	viper.BindPFlag("registry.inspector", serverCmd.PersistentFlags().Lookup("inspector"))
	viper.BindPFlag("reaper.reapmax", serverCmd.PersistentFlags().Lookup("reapmax"))
	viper.BindPFlag("lock.enabled", serverCmd.PersistentFlags().Lookup("lock"))
	viper.BindPFlag("lock.timeout", serverCmd.PersistentFlags().Lookup("lock-timeout"))
	viper.BindPFlag("verbosity", serverCmd.PersistentFlags().Lookup("verbosity"))
	viper.BindPFlag("prune-start", serverCmd.PersistentFlags().Lookup("prune-start"))
	viper.BindPFlag("port-forward", serverCmd.PersistentFlags().Lookup("port-forward"))
	viper.BindPFlag("reverse-proxy", serverCmd.PersistentFlags().Lookup("reverse-proxy"))
	viper.BindPFlag("pre-archive", serverCmd.PersistentFlags().Lookup("pre-archive"))
	viper.BindPFlag("pre-archive-max-configmaps", serverCmd.PersistentFlags().Lookup("pre-archive-max-configmaps"))
	viper.BindPFlag("disable-services", serverCmd.PersistentFlags().Lookup("disable-services"))
	viper.BindPFlag("ignore-container-memory", serverCmd.PersistentFlags().Lookup("ignore-container-memory"))
	viper.BindPFlag("memory-as-limit", serverCmd.PersistentFlags().Lookup("memory-as-limit"))
	viper.BindPFlag("kubernetes.qps", serverCmd.PersistentFlags().Lookup("kube-api-qps"))
	viper.BindPFlag("kubernetes.burst", serverCmd.PersistentFlags().Lookup("kube-api-burst"))
	viper.BindPFlag("server.poll-rate", serverCmd.PersistentFlags().Lookup("poll-rate"))
	viper.BindPFlag("server.status-watch", serverCmd.PersistentFlags().Lookup("status-watch"))
	viper.BindPFlag("server.poll-burst", serverCmd.PersistentFlags().Lookup("poll-burst"))
	viper.BindPFlag("server.docker-api-version", serverCmd.PersistentFlags().Lookup("docker-api-version"))
	viper.BindPFlag("enable-copy-helper", serverCmd.PersistentFlags().Lookup("enable-copy-helper"))
	viper.BindPFlag("kubernetes.wait-kubelet-ready", serverCmd.PersistentFlags().Lookup("wait-kubelet-ready"))
	viper.BindPFlag("named-volumes", serverCmd.PersistentFlags().Lookup("named-volumes"))
	viper.BindPFlag("named-volume-size", serverCmd.PersistentFlags().Lookup("named-volume-size"))
	viper.BindPFlag("state.configmap", serverCmd.PersistentFlags().Lookup("state-configmap"))
	viper.BindPFlag("state.configmap-namespace", serverCmd.PersistentFlags().Lookup("state-configmap-namespace"))
	viper.BindPFlag("state.interval", serverCmd.PersistentFlags().Lookup("state-interval"))

	viper.BindEnv("server.listen-addr", "SERVER_LISTEN_ADDR")
	viper.BindEnv("server.tls-enable", "SERVER_TLS_ENABLE")
	viper.BindEnv("server.tls-cert-file", "SERVER_TLS_CERT_FILE")
	viper.BindEnv("server.tls-key-file", "SERVER_TLS_KEY_FILE")
	viper.BindEnv("kubernetes.namespace", "NAMESPACE")
	viper.BindEnv("kubernetes.initimage", "INIT_IMAGE")
	viper.BindEnv("kubernetes.dindimage", "DIND_IMAGE")
	viper.BindEnv("kubernetes.disable-dind", "DISABLE_DIND")
	viper.BindEnv("kubernetes.pull-policy", "PULL_POLICY")
	viper.BindEnv("kubernetes.service-account", "SERVICE_ACCOUNT")
	viper.BindEnv("kubernetes.service-account-token", "SERVICE_ACCOUNT_TOKEN")
	viper.BindEnv("kubernetes.image-pull-secrets", "IMAGE_PULL_SECRETS")
	viper.BindEnv("kubernetes.pod-template", "POD_TEMPLATE")
	viper.BindEnv("kubernetes.pod-name-prefix", "POD_NAME_PREFIX")
	viper.BindEnv("kubernetes.timeout", "TIME_OUT")
	viper.BindEnv("kubernetes.request-cpu", "K8S_REQUEST_CPU")
	viper.BindEnv("kubernetes.request-memory", "K8S_REQUEST_MEMORY")
	viper.BindEnv("kubernetes.request-ephemeral-storage", "K8S_REQUEST_EPHEMERAL_STORAGE")
	viper.BindEnv("kubernetes.node-selector", "K8S_NODE_SELECTOR")
	viper.BindEnv("kubernetes.active-deadline-seconds", "K8S_ACTIVE_DEADLINE_SECONDS")
	viper.BindEnv("kubernetes.runas-user", "K8S_RUNAS_USER")
	viper.BindEnv("kubernetes.timeout", "TIME_OUT")
	viper.BindEnv("reaper.reapmax", "REAPER_REAPMAX")
	viper.BindEnv("verbosity", "VERBOSITY")
	viper.BindEnv("kubernetes.qps", "K8S_QPS")
	viper.BindEnv("kubernetes.burst", "K8S_BURST")
	viper.BindEnv("server.poll-rate", "POLL_RATE")
	viper.BindEnv("server.status-watch", "STATUS_WATCH")
	viper.BindEnv("server.poll-burst", "POLL_BURST")
	viper.BindEnv("server.docker-api-version", "SERVER_DOCKER_API_VERSION")
	viper.BindEnv("pre-archive-max-configmaps", "PRE_ARCHIVE_MAX_CONFIGMAPS")
	viper.BindEnv("kubernetes.wait-kubelet-ready", "WAIT_KUBELET_READY")
	viper.BindEnv("enable-copy-helper", "ENABLE_COPY_HELPER")
	viper.BindEnv("named-volumes", "NAMED_VOLUMES")
	viper.BindEnv("named-volume-size", "NAMED_VOLUME_SIZE")
	viper.BindEnv("state.configmap", "STATE_CONFIGMAP")
	viper.BindEnv("state.configmap-namespace", "STATE_CONFIGMAP_NAMESPACE")
	viper.BindEnv("state.interval", "STATE_INTERVAL")

	serverCmd.PersistentFlags().Lookup("tls-enable").Hidden = true
	serverCmd.PersistentFlags().Lookup("tls-key-file").Hidden = true
	serverCmd.PersistentFlags().Lookup("tls-cert-file").Hidden = true

	serverCmd.PersistentFlags().StringArrayVar(&annotations, "annotation", []string{}, "annotation that need to be added to every k8s resource (key=value)")
	serverCmd.PersistentFlags().StringArrayVar(&labels, "label", []string{}, "label that need to be added to every k8s resource (key=value)")

	// kubeconfig
	if home := homeDir(); home != "" {
		serverCmd.PersistentFlags().String("kubeconfig", filepath.Join(home, ".kube", "config"), "(optional) absolute path to the kubeconfig file")
	} else {
		serverCmd.PersistentFlags().String("kubeconfig", "", "absolute path to the kubeconfig file")
	}
	viper.BindPFlag("kubernetes.kubeconfig", serverCmd.PersistentFlags().Lookup("kubeconfig"))
}

// addDefaultLabels will add configured default labels (env or cli) to the
// set of labels that need to be added to all containers instantiated by
// this kubedock instance.
func addDefaultLabels(labels []string) {
	labels = append(getEnvVariables("K8S_LABEL_"), labels...)
	for _, label := range labels {
		key, value, found := strings.Cut(label, "=")
		if !found {
			klog.Errorf("could not label %s", label)
			continue
		}
		klog.Infof("adding %s with %s", key, value)
		config.AddDefaultLabel(key, value)
	}
}

// addDefaultAnnotations will add configured default annotations (env or cli)
// to the set of annotations that need to be added to all containers
// instantiated by this kubedock instance.
func addDefaultAnnotations(annotations []string) {
	annotations = append(getEnvVariables("K8S_ANNOTATION_"), annotations...)
	for _, annotation := range annotations {
		key, value, found := strings.Cut(annotation, "=")
		if !found {
			klog.Errorf("could not annotation %s", annotation)
			continue
		}
		klog.Infof("adding %s with %s", key, value)
		config.AddDefaultAnnotation(key, value)
	}
}

// getEnvVariables will return a list of values from environment
// variables that start with the given prefix.
func getEnvVariables(prefix string) []string {
	var envs []string
	for _, env := range os.Environ() {
		if strings.HasPrefix(env, prefix) {
			key, value, _ := strings.Cut(env, "=")
			key = strings.ToLower(strings.TrimPrefix(key, prefix))
			envs = append(envs, key+"="+value)
		}
	}
	return envs
}

// homeDir returns the current home directory of the user.
func homeDir() string {
	if h := os.Getenv("HOME"); h != "" {
		return h
	}
	return os.Getenv("USERPROFILE") // windows
}

// getContextNamespace will return the namespace that is either available
// in the magic serviceaccount location, or is set in the current
// kubeconfig context, and returns 'default' if none is set.
func getContextNamespace() string {
	res := "default"
	ns, err := os.ReadFile("/var/run/secrets/kubernetes.io/serviceaccount/namespace")
	if err == nil {
		return strings.TrimSpace(string(ns))
	}
	rul := clientcmd.NewDefaultClientConfigLoadingRules()
	if rul == nil {
		return res
	}
	cfg, err := rul.Load()
	if err != nil {
		return res
	}
	ctx := cfg.Contexts[cfg.CurrentContext]
	if ctx != nil && ctx.Namespace != "" {
		res = ctx.Namespace
	}
	return res
}
