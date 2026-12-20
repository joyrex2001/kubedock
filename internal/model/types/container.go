package types

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/joyrex2001/kubedock/internal/util/tar"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/klog"
)

// Container describes the details of a container.
type Container struct {
	ID             string
	ShortID        string
	Name           string
	Hostname       string
	Image          string
	Labels         map[string]string
	Entrypoint     []string
	Cmd            []string
	Env            []string
	Binds          []string
	Mounts         []Mount
	PreArchives    []PreArchive
	HostIP         string
	ExposedPorts   map[string]any
	ImagePorts     map[string]any
	HostPorts      map[int]int
	MappedPorts    map[int]int
	Networks       map[string]any
	NetworkAliases []string
	StopChannels   []chan struct{}
	AttachChannels []chan struct{}
	// The status fields (Running, Completed, Failed, Stopped, Killed,
	// ExitCode, Run and Finished) are written with the status lock held, and
	// read with GetStatus; see LockStatus. Run counts the starts of the
	// container: a status check that read the pod of a previous run drops
	// its result when the run has moved on.
	Running   bool
	Completed bool
	Failed    bool
	Stopped   bool
	Killed    bool
	ExitCode  int
	Run       int
	// PodUID identifies the pod of the current run, so a change of a pod
	// that a restart already replaced is told apart from a change of the
	// pod that runs now. It is written with the status lock held, as the
	// other status fields are.
	PodUID     string
	AutoRemove bool
	Tty        bool
	OpenStdin  bool
	StdinOnce  bool
	Created    time.Time
	Finished   time.Time
	// Removed is set, with the container locked, when the container is
	// removed. A request that got the container before it was removed
	// checks it after taking the lock.
	Removed bool

	// lock serializes the requests that change the state of the container
	// (start, stop, kill, restart, remove); see Lock.
	lock sync.Mutex
	// chMu guards StopChannels and AttachChannels.
	chMu sync.Mutex
	// statusMu guards the status fields (Running, Completed, Failed, Stopped,
	// Killed, ExitCode and Finished) between the requests and goroutines that
	// write them (the state-changing requests, UpdateContainerStatus, the exit
	// watch of an attach, the status read of the backend) and the requests
	// that read them; see LockStatus and GetStatus. It is not reentrant, so
	// do not call the backend while holding it: the backend writes ExitCode.
	statusMu sync.Mutex
	// portsMu guards ExposedPorts, ImagePorts, HostPorts, MappedPorts and
	// Networks: a start maps the ports of a container (MapPort) while other
	// requests list or inspect the same container. Requests that also take
	// the lock of the container (Lock) take that one first; nothing under
	// this lock may block or publish an event.
	portsMu sync.RWMutex
	// died is set once the die event of the current run is published.
	died atomic.Bool
}

// PreArchive contains the path and contents of archives (tar) that need to be
// copied over to the container before it has been started.
type PreArchive struct {
	Path    string
	Archive []byte
}

// Mount contains the details of a mounted volume/binding.
type Mount struct {
	Type     string
	Source   string
	Target   string
	ReadOnly bool
}

const (
	// LabelRequestCPU is the label to be used to specify cpu request/limits
	LabelRequestCPU = "com.joyrex2001.kubedock.request-cpu"
	// LabelRequestMemory is the label to use to specify memory request/limits
	LabelRequestMemory = "com.joyrex2001.kubedock.request-memory"
	// LabelRequestEphemeralStorage is the label to use to specify ephemeral-storage request/limits
	LabelRequestEphemeralStorage = "com.joyrex2001.kubedock.request-ephemeral-storage"
	// LabelPullPolicy is the label to be used to configure the pull policy
	LabelPullPolicy = "com.joyrex2001.kubedock.pull-policy"
	// LabelServiceAccount is the label to be used to enforce a service account
	// other than 'default' for the created pods.
	LabelServiceAccount = "com.joyrex2001.kubedock.service-account"
	// LabelNamePrefix is the label to be used to enforce a prefix for the names used
	// for the container deployments.
	LabelNamePrefix = "com.joyrex2001.kubedock.name-prefix"
	// LabelRunasUser is the label to be used to enforce a specific user (uid) that
	// runs inside the container can also be enforced w
	LabelRunasUser = "com.joyrex2001.kubedock.runas-user"
	// LabelNodeSelector is a comma-separated list of key-value pairs for node selection
	LabelNodeSelector = "com.joyrex2001.kubedock.node-selector"
	// LabelActiveDeadlineSeconds is the label to be used to specify active deadline in seconds
	LabelActiveDeadlineSeconds = "com.joyrex2001.kubedock.active-deadline-seconds"
)

// GetEnvVar will return the environment variables of the container
// as k8s EnvVars.
func (co *Container) GetEnvVar() []corev1.EnvVar {
	env := []corev1.EnvVar{}
	for _, e := range co.Env {
		key, value, found := strings.Cut(e, "=")
		if !found {
			klog.Errorf("could not parse env %s", e)
			continue
		}
		env = append(env, corev1.EnvVar{Name: key, Value: value})
	}
	return env
}

// GetImagePullPolicy will return the image pull policy that should be applied
// for this container.
func (co *Container) GetImagePullPolicy() (corev1.PullPolicy, error) {
	ps := map[string]corev1.PullPolicy{
		"default":      corev1.PullIfNotPresent,
		"notpresent":   corev1.PullIfNotPresent,
		"ifnotpresent": corev1.PullIfNotPresent,
		"always":       corev1.PullAlways,
		"allways":      corev1.PullAlways,
		"never":        corev1.PullNever,
	}
	p := co.Labels[LabelPullPolicy]
	if p != "" {
		if c, ok := ps[strings.ToLower(p)]; ok {
			return c, nil
		}
		return ps["default"], fmt.Errorf("invalid pull policy: %s", p)
	}
	return ps["default"], nil
}

// GetResourceRequirements will return a k8s request/limits configuration
// based on the LabelRequestCPU and LabelRequestMemory labels set on the
// container.
func (co *Container) GetResourceRequirements(req corev1.ResourceRequirements) (corev1.ResourceRequirements, error) {
	if req.Requests == nil {
		req.Requests = corev1.ResourceList{}
	}

	if req.Limits == nil {
		req.Limits = corev1.ResourceList{}
	}

	for typ, labl := range map[string]string{"cpu": LabelRequestCPU, "memory": LabelRequestMemory, "ephemeral-storage": LabelRequestEphemeralStorage} {
		rls, ok := co.Labels[labl]
		if !ok {
			continue
		}

		var r, l string
		rl := strings.Split(strings.ReplaceAll(rls, " ", ""), ",")
		if len(rl) == 0 || len(rl) > 2 {
			return req, fmt.Errorf("invalid resource requirement: %s", rls)
		}
		r = rl[0]
		if len(rl) == 2 {
			l = rl[1]
		}
		if r == "" && l != "" {
			r = l
		}

		rq, err := resource.ParseQuantity(r)
		if err != nil {
			return req, err
		}
		req.Requests[corev1.ResourceName(typ)] = rq

		if l != "" {
			lt, err := resource.ParseQuantity(l)
			if err != nil {
				return req, err
			}
			req.Limits[corev1.ResourceName(typ)] = lt
		}
	}

	return req, nil
}

// GetNodeSelector will return the node selector that should be applied
// for this container.
func (co *Container) GetNodeSelector(nodesel map[string]string) (map[string]string, error) {
	selector := co.Labels[LabelNodeSelector]
	if selector == "" {
		return nodesel, nil
	}

	if nodesel == nil {
		nodesel = map[string]string{}
	}

	for s := range strings.SplitSeq(selector, ",") {
		if k, v, err := splitNodeSelector(s); err == nil {
			nodesel[k] = v
		} else {
			return nodesel, err
		}
	}

	return nodesel, nil
}

// splitNodeSelector will try to split the given string by the equals sign '='.
// If there is an equals sign in the given string, left-hand-string and
// right-hand-string are returned. Otherwise empty strings will be returned and
// the error will be set.
func splitNodeSelector(selector string) (string, string, error) {
	parts := strings.Split(selector, "=")
	if len(parts) != 2 {
		return "", "",
			fmt.Errorf("node-selector in wrong format, must contain exactly one equals sign '=': '%s'", selector)
	}
	return parts[0], parts[1], nil
}

// GetServiceAccountName will return the service account to be used for containers
// that are deployed.
func (co *Container) GetServiceAccountName(current string) string {
	if current == "" {
		current = "default"
	}
	if sa, ok := co.Labels[LabelServiceAccount]; ok {
		return sa
	}
	return current
}

// GetActiveDeadlineSeconds will return the active deadline seconds to be used for containers
// that are deployed.
func (co *Container) GetActiveDeadlineSeconds() (*int64, error) {
	if ads, ok := co.Labels[LabelActiveDeadlineSeconds]; ok {
		parsed, err := strconv.ParseInt(ads, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("failed to parse %s to Int64", ads)
		}
		return &parsed, nil
	}
	return nil, nil
}

// GetPodName will return a human friendly name that can be used for the
// container deployments.
func (co *Container) GetPodName() string {
	name := co.Name
	if prefix, ok := co.Labels[LabelNamePrefix]; ok {
		name = prefix + "-" + co.Name
	} else {
		name = "kubedock-" + co.Name
	}
	name = strings.ReplaceAll(name, "_", "-")
	re := regexp.MustCompile("[^A-Za-z0-9-]")
	name = re.ReplaceAllString(name, "")
	if len(name) > 32 {
		name = name[:32]
	}
	name = name + "-" + co.ShortID
	name = strings.ReplaceAll(name, "--", "-")
	re = regexp.MustCompile("^[^A-Za-z0-9]+")
	name = re.ReplaceAllString(name, "")
	name = strings.ToLower(name)
	return name
}

// GetPodSecurityContext will create a security context for the Pod that implements
// the relevant features of the Docker API. Right now this only covers the ability
// to specify the numeric user a container should run as.
func (co *Container) GetPodSecurityContext(context *corev1.PodSecurityContext) (*corev1.PodSecurityContext, error) {
	user, ok := co.Labels[LabelRunasUser]
	if !ok || user == "" {
		if context == nil || context.RunAsUser == nil {
			klog.Warningf("user not set, will run as user defined in image")
		}
		return context, nil
	}

	// the user id for the root user is always 0
	if strings.Split(user, ":")[0] == "root" {
		klog.Infof("user is root so setting user to 0")
		user = "0"
	}

	if context == nil {
		context = &corev1.PodSecurityContext{}
	}

	parsed, err := strconv.ParseInt(user, 10, 64)
	if err != nil {
		return context, fmt.Errorf("failed to parse %s to Int64", user)
	}

	context.RunAsUser = &parsed

	return context, nil
}

// MapPort will map a pod port to a local port.
func (co *Container) MapPort(pod, local int) {
	co.portsMu.Lock()
	defer co.portsMu.Unlock()
	if co.MappedPorts == nil {
		co.MappedPorts = map[int]int{}
	}
	co.MappedPorts[pod] = local
}

// AddHostPort will add a predefined port mapping.
func (co *Container) AddHostPort(src string, dst string) error {
	var err error
	var sp, dp int

	dp, err = co.getTCPPort(dst)
	if err != nil {
		return err
	}

	if src != "" && src != "0" {
		sp, err = strconv.Atoi(src)
		if err != nil {
			return fmt.Errorf("could not parse exposed port %s: %w", dst, err)
		}
	} else {
		sp = -dp
	}

	co.portsMu.Lock()
	defer co.portsMu.Unlock()
	if co.HostPorts == nil {
		co.HostPorts = map[int]int{}
	}
	co.HostPorts[sp] = dp

	return nil
}

// GetContainerTCPPorts will return a list of all ports that are
// exposed by this container.
func (co *Container) GetContainerTCPPorts() []int {
	co.portsMu.RLock()
	defer co.portsMu.RUnlock()
	return co.getTCPPorts(co.ExposedPorts)
}

// GetImageTCPPorts will return a list of all ports that are
// exposed by the image.
func (co *Container) GetImageTCPPorts() []int {
	co.portsMu.RLock()
	defer co.portsMu.RUnlock()
	return co.getTCPPorts(co.ImagePorts)
}

// GetServicePorts will return a list of ports and their mapping as they
// should be applied on a k8s service.
func (co *Container) GetServicePorts() map[int]int {
	co.portsMu.RLock()
	defer co.portsMu.RUnlock()
	ports := map[int]int{}
	for _, pp := range co.getTCPPorts(co.ImagePorts) {
		ports[pp] = pp
	}
	for _, pp := range co.getTCPPorts(co.ExposedPorts) {
		ports[pp] = pp
	}
	add := func(prts map[int]int) {
		for src, dst := range prts {
			if src < 0 {
				src = dst
			}
			ports[src] = dst
		}
	}
	add(co.HostPorts)
	add(co.MappedPorts)
	return ports
}

// GetHostPorts will return a copy of the port mappings requested by the
// client, safe to iterate on while the container is being started.
func (co *Container) GetHostPorts() map[int]int {
	co.portsMu.RLock()
	defer co.portsMu.RUnlock()
	return copyIntPorts(co.HostPorts)
}

// GetMappedPorts will return a copy of the local ports mapped to the ports
// of the container, safe to iterate on while the container is being started.
func (co *Container) GetMappedPorts() map[int]int {
	co.portsMu.RLock()
	defer co.portsMu.RUnlock()
	return copyIntPorts(co.MappedPorts)
}

// GetNetworks will return a copy of the ids of the networks the container is
// connected to, safe to iterate on while another request connects a network.
func (co *Container) GetNetworks() map[string]interface{} {
	co.portsMu.RLock()
	defer co.portsMu.RUnlock()
	netws := make(map[string]interface{}, len(co.Networks))
	for id, val := range co.Networks {
		netws[id] = val
	}
	return netws
}

// HasNetwork will tell if the container is connected to given network.
func (co *Container) HasNetwork(id string) bool {
	co.portsMu.RLock()
	defer co.portsMu.RUnlock()
	_, ok := co.Networks[id]
	return ok
}

// copyIntPorts will copy given ports, so they can be iterated on while
// another request maps a port of the same container.
func copyIntPorts(ports map[int]int) map[int]int {
	res := make(map[int]int, len(ports))
	for src, dst := range ports {
		res[src] = dst
	}
	return res
}

// getTCPPorts will return a list of all tcp ports in given map.
func (co *Container) getTCPPorts(ports map[string]any) []int {
	res := []int{}
	if ports == nil {
		return res
	}
	for p := range ports {
		pp, err := co.getTCPPort(p)
		if err != nil {
			klog.Errorf("could not parse exposed port %s", p)
			continue
		}
		res = append(res, pp)
	}
	return res
}

// getTCPPort will convert a "9000/tcp" string to the port. If "/tcp" is
// missing, it will add it as a default.
func (co *Container) getTCPPort(p string) (int, error) {
	f := strings.Split(p, "/")
	if len(f) == 0 || len(f) > 2 {
		return 0, fmt.Errorf("could not parse exposed port %s", p)
	}
	pp, err := strconv.Atoi(f[0])
	if err != nil {
		return 0, fmt.Errorf("could not parse exposed port %s: %w", p, err)
	}
	if len(f) == 2 && f[1] != "tcp" {
		return 0, fmt.Errorf("unsupported protocol %s for port: %d - only tcp is supported", f[1], pp)
	}
	return pp, nil
}

// GetVolumes will return a map of volumes that should be mounted on the
// target container. The key is the target location, and the value is the
// local location. Named volumes are not included, as they do not refer to
// a local location; see GetNamedVolumes.
func (co *Container) GetVolumes() map[string]string {
	mounts := map[string]string{}
	for _, mount := range co.getAllMounts() {
		if mount.Type != "volume" {
			mounts[mount.Target] = mount.Source
		}
	}
	return mounts
}

// GetVolumeMounts will return the mounts that refer to a local path, as
// GetVolumes does, but keeping the mount itself so the caller can read its
// read-only flag.
func (co *Container) GetVolumeMounts() map[string]Mount {
	mounts := map[string]Mount{}
	for _, mount := range co.getAllMounts() {
		if mount.Type != "volume" {
			mounts[mount.Target] = mount
		}
	}
	return mounts
}

// GetNamedVolumes will return a map of the named volumes (docker volumes,
// not local paths) that should be mounted on the target container. The key
// is the target location, and the value is the mount of that volume, whose
// Source is the name of the volume.
func (co *Container) GetNamedVolumes() map[string]Mount {
	mounts := map[string]Mount{}
	for _, mount := range co.getAllMounts() {
		if mount.Type == "volume" {
			mounts[mount.Target] = mount
		}
	}
	return mounts
}

// bindReadOnly reports whether the options of a bind (the third field of
// "source:target:options") ask for a read-only mount. The options are a
// comma-separated list, so "ro,z" and "z,ro" are read-only as well.
func bindReadOnly(f []string) bool {
	if len(f) < 3 {
		return false
	}
	for _, opt := range strings.Split(f[2], ",") {
		if opt == "ro" {
			return true
		}
	}
	return false
}

// getAllMounts will return all mounts of the container, of both the binds
// and the mounts. A bind that does not point to a local path refers to a
// named volume, as docker treats `-v name:/target` as a volume mount.
func (co *Container) getAllMounts() []Mount {
	mounts := []Mount{}
	for _, bind := range co.Binds {
		f := strings.Split(bind, ":")
		if len(f) < 2 || f[0] == "" || f[1] == "" {
			klog.Warningf("ignoring bind %s: it has no local source or target", bind)
			continue
		}
		typ := "bind"
		if !strings.HasPrefix(f[0], "/") && !strings.HasPrefix(f[0], ".") {
			typ = "volume"
		}
		mounts = append(mounts, Mount{
			Type:     typ,
			Source:   f[0],
			Target:   f[1],
			ReadOnly: bindReadOnly(f),
		})
	}
	// the same as a bind without a source or a target: there is nothing to
	// mount, and an empty target would end up as a volume mount without a
	// path. A volume without a source is an anonymous volume, which the
	// caller decides on, so it passes through
	for _, mount := range co.Mounts {
		if mount.Target == "" || (mount.Source == "" && mount.Type != "volume") {
			klog.Warningf("ignoring mount %q on %q: it has no source or target", mount.Source, mount.Target)
			continue
		}
		mounts = append(mounts, mount)
	}
	return mounts
}

// GetVolumeFolders will return a map of volumes that are pointing to a
// folder and should be mounted on the target container. The key
// is the target location, and the value is the local location.
func (co *Container) GetVolumeFolders() map[string]string {
	mounts := map[string]string{}
	for dst, src := range co.GetVolumes() {
		if info, err := os.Stat(src); err == nil && info.IsDir() {
			mounts[dst] = src
		}
	}
	return mounts
}

// GetVolumeFiles will return a map of volumes that are pointing to a
// single file and should be mounted on the target container. The key
// is the target location, and the value is the local location.
func (co *Container) GetVolumeFiles() map[string]string {
	mounts := map[string]string{}
	for dst, src := range co.GetVolumes() {
		if info, err := os.Stat(src); err == nil && !info.IsDir() && dst != "/var/run/docker.sock" {
			mounts[dst] = src
		}
	}
	return mounts
}

// HasDockerSockBinding will check the bindings specified in the container
// and will return true if one pf these bindings is the docker socket.
func (co *Container) HasDockerSockBinding() bool {
	for dst := range co.GetVolumes() {
		if dst == "/var/run/docker.sock" {
			return true
		}
	}
	return false
}

// GetPreArchiveFiles will return all single files from the pre-archives as
// a map with the filename as key, and the actual file contents as value.
func (co *Container) GetPreArchiveFiles() map[string][]File {
	files := map[string][]File{}
	for _, pa := range co.PreArchives {
		fls, err := tar.GetTargetFileNames(pa.Path, bytes.NewReader(pa.Archive))
		if err != nil {
			klog.Errorf("error determining pre archive filenames: %s", err)
			continue
		}
		if len(fls) != 1 {
			continue
		}
		var dat bytes.Buffer
		if err := tar.UnpackFile(pa.Path, fls[0], bytes.NewReader(pa.Archive), io.Writer(&dat)); err != nil {
			klog.Errorf("error extracting %s from archive: %s", fls[0], err)
			continue
		}
		mode, err := tar.GetFileMode(pa.Path, fls[0], bytes.NewReader(pa.Archive))
		if err != nil {
			klog.Errorf("error getting %s file mode from archive: %s", mode, err)
			continue
		}

		files[fls[0]] = []File{{FileMode: mode, Data: dat}}
		klog.Infof("File mode for %s is: %o\n", fls[0], mode)
	}
	return files
}

// HasVolumes will return true if the container has volumes configured.
// Named volumes are not included, as nothing needs to be copied into
// them; see GetNamedVolumes.
func (co *Container) HasVolumes() bool {
	return len(co.GetVolumes()) > 0
}

// HasPreArchives will return true if the container has pre archives configured.
func (co *Container) HasPreArchives() bool {
	return len(co.PreArchives) > 0
}

// AddStopChannel will add channels that should be notified when
// SignalStop is called.
func (co *Container) AddStopChannel(stop chan struct{}) {
	co.chMu.Lock()
	defer co.chMu.Unlock()
	co.StopChannels = append(co.StopChannels, stop)
}

// RemoveStopChannel ends the stop channel of a request that has ended, and
// leaves the others alone. A channel that is no longer there has already
// been signalled and closed by SignalStop, stop, kill or remove.
func (co *Container) RemoveStopChannel(stop chan struct{}) {
	co.chMu.Lock()
	found := false
	for i, ch := range co.StopChannels {
		if ch == stop {
			co.StopChannels = append(co.StopChannels[:i], co.StopChannels[i+1:]...)
			found = true
			break
		}
	}
	co.chMu.Unlock()
	// closed outside of the lock, as a reader that wakes up may take it
	if found {
		close(stop)
	}
}

// SignalStop will signal all stop channels. Each channel is signalled by
// one call only, also when several requests stop the container at once.
func (co *Container) SignalStop() {
	co.chMu.Lock()
	chans := co.StopChannels
	co.StopChannels = []chan struct{}{}
	co.chMu.Unlock()
	for _, stop := range chans {
		stop <- struct{}{}
		close(stop)
	}
}

// AddAttachChannel will add channels that should be notified when
// SignalDetach is called.
func (co *Container) AddAttachChannel(stop chan struct{}) {
	co.chMu.Lock()
	defer co.chMu.Unlock()
	co.AttachChannels = append(co.AttachChannels, stop)
}

// RemoveAttachChannel ends the attach of a request that has ended, and
// leaves the others alone. Its channel is closed and not only forgotten:
// the readers of it, the watcher of a followed log stream for one, wait on
// it and would otherwise stay until the container ends. A channel that is
// no longer there has already been closed by SignalDetach, stop, kill or
// remove.
func (co *Container) RemoveAttachChannel(stop chan struct{}) {
	co.chMu.Lock()
	found := false
	for i, ch := range co.AttachChannels {
		if ch == stop {
			co.AttachChannels = append(co.AttachChannels[:i], co.AttachChannels[i+1:]...)
			found = true
			break
		}
	}
	co.chMu.Unlock()
	// closed outside of the lock, as a reader that wakes up may take it
	if found {
		close(stop)
	}
}

// HasAttachChannels returns whether a client is attached to the container.
func (co *Container) HasAttachChannels() bool {
	co.chMu.Lock()
	defer co.chMu.Unlock()
	return len(co.AttachChannels) > 0
}

// SignalDetach will signal all attach channels. Each channel is signalled
// by one call only, also when several requests detach at once.
func (co *Container) SignalDetach() {
	klog.Infof("Detaching container: %s", co.ID)
	co.chMu.Lock()
	chans := co.AttachChannels
	co.AttachChannels = []chan struct{}{}
	co.chMu.Unlock()
	for _, stop := range chans {
		stop <- struct{}{}
		close(stop)
	}
}

// Lock takes the lock that serializes the requests that change the state of
// the container: one of them at a time runs, and a start that is still
// waiting for its pod is not overtaken by a stop or a remove of the same
// container. After taking the lock, check Removed.
func (co *Container) Lock() {
	co.lock.Lock()
}

// Unlock releases the lock taken with Lock.
func (co *Container) Unlock() {
	co.lock.Unlock()
}

// LockStatus takes the lock of the status fields that status updates
// change while other requests read them. A request that also takes the
// lock of the container (Lock) takes that one first, and does not take it
// while it holds this one.
func (co *Container) LockStatus() {
	co.statusMu.Lock()
}

// UnlockStatus releases the lock taken with LockStatus.
func (co *Container) UnlockStatus() {
	co.statusMu.Unlock()
}

// ContainerStatus is a copy of the status fields of a container, as read
// with GetStatus.
type ContainerStatus struct {
	Running   bool
	Completed bool
	Failed    bool
	Stopped   bool
	Killed    bool
	ExitCode  int
	Run       int
	PodUID    string
	Finished  time.Time
}

// GetStatus returns a copy of the status fields of the container, taken at
// one moment, so that a concurrent status update cannot change them while
// they are read.
func (co *Container) GetStatus() ContainerStatus {
	co.statusMu.Lock()
	defer co.statusMu.Unlock()
	return ContainerStatus{
		Running:   co.Running,
		Completed: co.Completed,
		Failed:    co.Failed,
		Stopped:   co.Stopped,
		Killed:    co.Killed,
		ExitCode:  co.ExitCode,
		Run:       co.Run,
		PodUID:    co.PodUID,
		Finished:  co.Finished,
	}
}

// SetHostIP records the address the container is reachable on. A start writes
// it while inspects and lists of the same container read it, so it goes
// through the status lock.
func (co *Container) SetHostIP(ip string) {
	co.statusMu.Lock()
	defer co.statusMu.Unlock()
	co.HostIP = ip
}

// GetHostIP returns the address the container is reachable on.
func (co *Container) GetHostIP() string {
	co.statusMu.Lock()
	defer co.statusMu.Unlock()
	return co.HostIP
}

// SetExitCode stores the exit code of the container. The backend calls it
// when it reads the status of the pod, so the caller must not hold the
// status lock.
func (co *Container) SetExitCode(code int) {
	co.statusMu.Lock()
	defer co.statusMu.Unlock()
	co.ExitCode = code
}

// SetPodUID records the pod that runs the current run of the container.
func (co *Container) SetPodUID(uid string) {
	co.statusMu.Lock()
	defer co.statusMu.Unlock()
	co.PodUID = uid
}

// MarkDied returns true the first time it is called after the container was
// started (see ResetDied): the die event of a run is published once, also
// when its exit is seen by more than one request.
func (co *Container) MarkDied() bool {
	return co.died.CompareAndSwap(false, true)
}

// ResetDied is called when the container starts a new run.
func (co *Container) ResetDied() {
	co.died.Store(false)
}

// ConnectNetwork will attach a network to the container.
func (co *Container) ConnectNetwork(id string) {
	co.portsMu.Lock()
	defer co.portsMu.Unlock()
	if co.Networks == nil {
		co.Networks = map[string]any{}
	}
	co.Networks[id] = nil
}

// DisconnectNetwork will detach a network from the container.
func (co *Container) DisconnectNetwork(id string) error {
	co.portsMu.Lock()
	defer co.portsMu.Unlock()
	if _, ok := co.Networks[id]; !ok {
		return fmt.Errorf("container is not connected to network %s", id)
	}
	delete(co.Networks, id)
	return nil
}

// Match will match given type with given key value pair.
func (co *Container) Match(typ string, key string, val string) (bool, error) {
	if typ == "name" {
		return co.nameMatch(key)
	}
	if typ != "label" {
		return true, nil
	}
	v, ok := co.Labels[key]
	if !ok {
		return false, nil
	}
	if val == "" {
		return true, nil
	}
	return v == val, nil
}

func (co *Container) nameMatch(key string) (bool, error) {
	// Fast path, exact match
	if co.Name == key {
		return true, nil
	}
	// Fallback to regexp
	match, err := regexp.MatchString(key, co.Name)
	if err != nil {
		return false, err
	}
	if match {
		return true, nil
	}
	return false, nil
}

// StateString returns a string that describes the state.
func (st ContainerStatus) StateString() string {
	if st.Running {
		return "running"
	}
	if st.Stopped || st.Killed {
		return "dead"
	}
	if st.Failed {
		return "dead"
	}
	if st.Completed {
		return "exited"
	}
	return "created"
}

// StatusString returns a string that describes the status.
func (st ContainerStatus) StatusString() string {
	if st.Running {
		return "healthy"
	}
	return "unhealthy"
}
