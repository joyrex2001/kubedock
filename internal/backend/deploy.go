package backend

import (
	"context"
	"crypto/md5"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/klog"

	"github.com/joyrex2001/kubedock/internal/config"
	"github.com/joyrex2001/kubedock/internal/copyhelper"
	"github.com/joyrex2001/kubedock/internal/model/types"
	"github.com/joyrex2001/kubedock/internal/util/exec"
	"github.com/joyrex2001/kubedock/internal/util/portforward"
	"github.com/joyrex2001/kubedock/internal/util/reverseproxy"
	"github.com/joyrex2001/kubedock/internal/util/tar"
)

// DeployState describes the state of a deployment.
type DeployState int

const (
	// DeployPending represents a pending deployment
	DeployPending DeployState = iota
	// DeployFailed represents a failed deployment
	DeployFailed
	// DeployRunning represents a running deployment
	DeployRunning
	// DeployCompleted represents a completed deployment
	DeployCompleted
	// SetupInitContainerName in the name of the container used for setup
	SetupInitContainerName = "setup"
)

// StartContainer will start given container object in kubernetes and
// waits until it's started, or failed with an error.
func (in *instance) StartContainer(tainr *types.Container) (DeployState, error) {
	state, err := in.startContainer(tainr)
	if err != nil {
		in.releaseListeners(tainr)
	}
	if state == DeployFailed {
		if klog.V(2) {
			klog.Infof("container %s log output:", tainr.ShortID)
			stop := make(chan struct{}, 1)
			count := uint64(100)
			logOpts := LogOptions{TailLines: &count}
			_ = in.GetLogs(context.Background(), tainr, &logOpts, stop, os.Stderr)
			close(stop)
		}
		in.deletePod(tainr)
	}
	return state, err
}

func (in *instance) startContainer(tainr *types.Container) (DeployState, error) {
	pulpol, err := tainr.GetImagePullPolicy()
	if err != nil {
		return DeployFailed, err
	}

	pod := in.podTemplate.DeepCopy()
	pod.ObjectMeta.Name = tainr.GetPodName()
	pod.ObjectMeta.Namespace = in.namespace
	pod.ObjectMeta.Labels = in.getLabels(pod.ObjectMeta.Labels, tainr)
	pod.ObjectMeta.Annotations = in.getAnnotations(pod.ObjectMeta.Annotations, tainr)

	if tainr.Hostname == "" {
		pod.ObjectMeta.Annotations["kubedock.hostalias/0"] = tainr.GetPodName()
	} else {
		pod.ObjectMeta.Annotations["kubedock.hostalias/0"] = tainr.Hostname
	}
	for i, hostname := range tainr.NetworkAliases {
		pod.ObjectMeta.Annotations[fmt.Sprintf("kubedock.hostalias/%d", i+1)] = hostname
	}
	inetwork := 0
	for network := range tainr.GetNetworks() {
		pod.ObjectMeta.Annotations[fmt.Sprintf("kubedock.network/%d", inetwork)] = network
		inetwork++
	}

	container := in.containerTemplate
	container.Image = tainr.Image
	container.Name = "main"
	// Kubernetes expands $(VAR) references in command, args and env values,
	// and turns $$ into $; docker passes them to the container as given.
	// Escape every $ so the container gets exactly what the client sent.
	container.Command = escapeDollars(tainr.Entrypoint)
	container.Args = escapeDollars(tainr.Cmd)
	container.WorkingDir = tainr.WorkingDir
	container.Env = tainr.GetEnvVar()
	for i := range container.Env {
		container.Env[i].Value = escapeDollar(container.Env[i].Value)
	}
	container.Ports = in.getContainerPorts(tainr)
	container.ImagePullPolicy = pulpol
	container.TTY = tainr.Tty
	container.Stdin = tainr.OpenStdin
	container.StdinOnce = tainr.StdinOnce

	reqlimits, err := tainr.GetResourceRequirements(container.Resources)
	if err != nil {
		return DeployFailed, err
	}
	container.Resources = reqlimits

	nodeSel, err := tainr.GetNodeSelector(pod.Spec.NodeSelector)
	if err != nil {
		return DeployFailed, err
	}
	pod.Spec.NodeSelector = nodeSel

	pod.Spec.Containers = []corev1.Container{container}

	if tainr.Hostname != "" {
		pod.Spec.Hostname = tainr.Hostname
	}
	pod.Spec.ServiceAccountName = tainr.GetServiceAccountName(pod.Spec.ServiceAccountName)
	// The token of the service account is mounted as before, unless it
	// is asked to stay out with --service-account-token=false. A pod
	// template that sets it keeps its value.
	if pod.Spec.AutomountServiceAccountToken == nil {
		mount := in.mountSAToken
		pod.Spec.AutomountServiceAccountToken = &mount
	}
	pod.Spec.RestartPolicy = corev1.RestartPolicyNever

	ads, err := tainr.GetActiveDeadlineSeconds()
	if err != nil {
		return DeployFailed, err
	}
	if ads != nil {
		pod.Spec.ActiveDeadlineSeconds = ads
	}

	seccontext, err := tainr.GetPodSecurityContext(pod.Spec.SecurityContext)
	if err != nil {
		return DeployFailed, err
	}
	pod.Spec.SecurityContext = seccontext

	for _, ps := range in.imagePullSecrets {
		pod.Spec.ImagePullSecrets = append(pod.Spec.ImagePullSecrets, corev1.LocalObjectReference{Name: ps})
	}

	if tainr.HasVolumes() {
		if err := in.addVolumes(tainr, pod); err != nil {
			return DeployFailed, err
		}
	}

	if err := in.addNamedVolumes(tainr, pod); err != nil {
		return DeployFailed, err
	}

	if tainr.HasPreArchives() {
		if err := in.addPreArchives(tainr, pod); err != nil {
			return DeployFailed, err
		}
	}

	if in.copyHelper {
		if err := in.addCopyHelper(tainr, pod); err != nil {
			return DeployFailed, err
		}
	}

	if tainr.HasDockerSockBinding() && !in.disableDind {
		if err := in.addDindSidecar(tainr, pod); err != nil {
			return DeployFailed, err
		}
	}

	created, duplicateRequest, err := in.createPod(pod, in.timeOut)
	if err != nil {
		return DeployFailed, err
	}
	// the pod of this run, so a change of the pod a restart replaced is
	// told apart from a change of the one that runs now
	tainr.SetPodUID(string(created.UID))

	if tainr.HasVolumes() || tainr.HasPreArchives() {
		if err := in.copyVolumeFolders(tainr, in.timeOut); err != nil {
			return DeployFailed, err
		}
	}

	state, err := in.waitReadyState(tainr, in.timeOut)
	if err != nil {
		return state, err
	}

	if err := in.waitKubeletReady(tainr, "main", in.timeOut); err != nil {
		return DeployFailed, err
	}

	if err := in.MapContainerTCPPorts(tainr); err != nil {
		return DeployFailed, err
	}

	// Since service names are not necessary unique and can collide between different containers, we should be smart
	// on it's idempotency, so we only drop errors due to already existing kubernetes objects
	// when we detect duplicate requests.
	if err := in.createServices(tainr); err != nil && !(duplicateRequest && errors.IsAlreadyExists(err)) {
		return state, err
	}

	if tainr.HasDockerSockBinding() {
		if err := in.handleDindCompleted(tainr); err != nil {
			return DeployFailed, err
		}
	}

	return state, nil
}

// podOf returns true if the given pod belongs to the container with the
// given short id. A pod with the same name that something else created does
// not carry the label.
func podOf(pod *corev1.Pod, shortID string) bool {
	return shortID != "" && pod.Labels[config.LabelContainerID] == shortID
}

// deletePod deletes the pod of the given container, if it exists and belongs
// to the container; a pod with the same name that something else created is
// left alone.
func (in *instance) deletePod(tainr *types.Container) {
	pod, err := in.cli.CoreV1().Pods(in.namespace).Get(context.Background(), tainr.GetPodName(), metav1.GetOptions{})
	if err != nil {
		return
	}
	if !podOf(pod, tainr.ShortID) {
		klog.Warningf("not deleting pod %s: it was not created by kubedock for container %s", pod.Name, tainr.ShortID)
		return
	}
	uid := pod.UID
	_ = in.cli.CoreV1().Pods(in.namespace).Delete(context.Background(), pod.Name, metav1.DeleteOptions{
		Preconditions: &metav1.Preconditions{UID: &uid},
	})
}

// createPod creates the given pod. If a pod with the same name already exists
// and is being deleted, which is what a stop or kill of the container leaves
// behind, it waits until that pod is gone and then creates the pod, rather
// than using a pod that is about to disappear. It returns the pod that runs
// the container, and true if the pod already existed, belongs to the
// container and is not being deleted (a duplicate start request); a pod with
// the same name that something else created is an error.
func (in *instance) createPod(pod *corev1.Pod, wait int) (*corev1.Pod, bool, error) {
	for try := 0; try <= wait; try++ {
		created, err := in.cli.CoreV1().Pods(in.namespace).Create(context.Background(), pod, metav1.CreateOptions{})
		if err == nil {
			return created, false, nil
		}
		if !errors.IsAlreadyExists(err) {
			return nil, false, err
		}
		cur, err := in.cli.CoreV1().Pods(in.namespace).Get(context.Background(), pod.Name, metav1.GetOptions{})
		if errors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, false, err
		}
		if cur.DeletionTimestamp == nil {
			if !podOf(cur, pod.Labels[config.LabelContainerID]) {
				return nil, false, fmt.Errorf("pod %s already exists and was not created by kubedock for this container", pod.Name)
			}
			return cur, true, nil
		}
		klog.V(2).Infof("pod %s is being deleted, waiting until it is gone", pod.Name)
		time.Sleep(time.Second)
	}
	return nil, false, fmt.Errorf("timeout waiting for pod %s to be deleted", pod.Name)
}

// CreatePortForwards sets up port-forwards for all available ports that
// are configured in the container.
func (in *instance) CreatePortForwards(tainr *types.Container) {
	if err := in.portForward(tainr, tainr.GetHostPorts()); err != nil {
		klog.Errorf("port-forward failed: %s", err)
	}
	if err := in.portForward(tainr, tainr.GetMappedPorts()); err != nil {
		klog.Errorf("port-forward failed: %s", err)
	}
}

// portForward will create port-forwards for all mapped ports.
func (in *instance) portForward(tainr *types.Container, ports map[int]int) error {
	pod, err := in.cli.CoreV1().Pods(in.namespace).Get(context.Background(), tainr.GetPodName(), metav1.GetOptions{})
	if err != nil {
		return err
	}
	for src, dst := range ports {
		if src < 0 {
			continue
		}
		stop := make(chan struct{}, 1)
		tainr.AddStopChannel(stop)
		go func(src, dst int) {
			err := portforward.ToPod(portforward.Request{
				RestConfig: in.cfg,
				Pod:        *pod,
				LocalPort:  src,
				PodPort:    dst,
				StopCh:     stop,
				ReadyCh:    make(chan struct{}, 1),
			})
			if err != nil {
				klog.Errorf("port-forward failed: %s", err)
			}
		}(src, dst)
	}
	return nil
}

// CreateReverseProxies sets up reverse-proxies for all fixed ports that
// are configured in the container.
func (in *instance) CreateReverseProxies(tainr *types.Container) {
	in.reverseProxy(tainr, tainr.GetHostPorts())
	in.reverseProxy(tainr, tainr.GetMappedPorts())
}

// reverseProxy will create reverse proxies to given container for
// given ports.
func (in *instance) reverseProxy(tainr *types.Container, ports map[int]int) {
	var wg sync.WaitGroup
	for src, dst := range ports {
		if src < 0 {
			continue
		}
		wg.Add(1)
		go func(src, dst int) {
			defer wg.Done()
			klog.Infof("reverse proxy for %d to %d", src, dst)
			stop := make(chan struct{}, 1)
			tainr.AddStopChannel(stop)
			err := reverseproxy.Proxy(reverseproxy.Request{
				LocalPort:  src,
				RemotePort: dst,
				RemoteIP:   tainr.GetHostIP(),
				StopCh:     stop,
				MaxRetry:   30,
				Listener:   in.takeListener(src),
			})
			if err != nil {
				klog.Errorf("error setting up reverse-proxy for %d to %d: %s", src, dst, err)
			}
		}(src, dst)
	}
	wg.Wait()
}

// GetPodIP will return the ip of the given container.
func (in *instance) GetPodIP(tainr *types.Container) (string, error) {
	pod, err := in.cli.CoreV1().Pods(in.namespace).Get(context.Background(), tainr.GetPodName(), metav1.GetOptions{})
	if err != nil {
		return "", err
	}
	return pod.Status.PodIP, nil
}

// createServices will create k8s service objects for each provided
// external name, mapped with provided hostports ports.
func (in *instance) createServices(tainr *types.Container) error {
	for _, svc := range in.getServices(tainr) {
		if _, err := in.cli.CoreV1().Services(in.namespace).Create(context.Background(), &svc, metav1.CreateOptions{}); err != nil {
			return err
		}
	}
	return nil
}

// getServices will return corev1 services objects for the given
// container definition.
func (in *instance) getServices(tainr *types.Container) []corev1.Service {
	svcs := []corev1.Service{}
	if in.disableServices {
		return svcs
	}
	ports := tainr.GetServicePorts()
	if len(ports) == 0 {
		// no ports available, can't create a service without ports
		if len(tainr.NetworkAliases) > 0 {
			klog.Infof("ignoring network aliases %v, no ports mapped", tainr.NetworkAliases)
		}
		return svcs
	}
	valid := regexp.MustCompile("^[a-z]([-a-z0-9]*[a-z0-9])?$")

	// gather all aliases, ignore duplicates, convert to lower case
	aliases := make(map[string]bool)
	if tainr.Hostname != "" {
		aliases[strings.ToLower(tainr.Hostname)] = true
	}
	for _, alias := range tainr.NetworkAliases {
		aliases[strings.ToLower(alias)] = true
	}
	for alias := range aliases {
		if ok := valid.MatchString(alias); !ok {
			klog.Infof("ignoring network alias %s, invalid name", alias)
			continue
		}
		klog.V(4).Infof("Creating service %s", alias)
		svc := corev1.Service{
			ObjectMeta: metav1.ObjectMeta{
				Namespace:   in.namespace,
				Name:        alias,
				Labels:      in.getLabels(nil, tainr),
				Annotations: in.getAnnotations(nil, tainr),
			},
			Spec: corev1.ServiceSpec{
				Selector: in.getPodMatchLabels(tainr),
				Ports:    []corev1.ServicePort{},
			},
		}
		for src, dst := range ports {
			svc.Spec.Ports = append(svc.Spec.Ports, corev1.ServicePort{
				Name:       fmt.Sprintf("tcp-%d-%d", src, dst),
				Protocol:   corev1.ProtocolTCP,
				Port:       int32(src),
				TargetPort: intstr.IntOrString{IntVal: int32(dst)},
			})
		}
		svcs = append(svcs, svc)
	}
	return svcs
}

// getContainerPorts will return the mapped ports of the container
// as k8s ContainerPorts.
func (in *instance) getContainerPorts(tainr *types.Container) []corev1.ContainerPort {
	res := []corev1.ContainerPort{}
	for _, pp := range tainr.GetContainerTCPPorts() {
		n := fmt.Sprintf("kd-tcp-%d", pp)
		res = append(res, corev1.ContainerPort{ContainerPort: int32(pp), Name: n, Protocol: corev1.ProtocolTCP})
	}
	return res
}

// getLabels will return a map of labels to be added to the container. This
// map contains the labels that link to the container definition, as well
// as additional labels which are used internally by kubedock.
func (in *instance) getLabels(labels map[string]string, tainr *types.Container) map[string]string {
	if labels == nil {
		labels = map[string]string{}
	}
	for k, v := range config.DefaultLabels {
		labels[k] = v
	}
	for k, v := range tainr.Labels {
		kk := toKubernetesKey(k)
		kv := toKubernetesValue(v)
		if kk == "" && k != "" {
			klog.V(3).Infof("not adding `%s` as a label: incompatible key", k)
			continue
		}
		if kv == "" && v != "" {
			klog.V(3).Infof("not adding `%s` with value `%s` as a label: incompatible value", k, v)
			continue
		}
		labels[kk] = kv
	}
	for k, v := range config.SystemLabels {
		labels[k] = v
	}
	labels[config.LabelContainerID] = tainr.ShortID
	return labels
}

// getAnnotations will return a map of annotations to be added to the
// container. This map contains the labels as specified in the container
// definition.
func (in *instance) getAnnotations(annotations map[string]string, tainr *types.Container) map[string]string {
	if annotations == nil {
		annotations = map[string]string{}
	}
	for k, v := range config.DefaultAnnotations {
		annotations[k] = v
	}
	for k, v := range tainr.Labels {
		annotations[k] = v
	}
	annotations["kubedock.containername"] = tainr.Name
	return annotations
}

// getPodMatchLabels will return the map of labels that can be used to
// match running pods for this container.
func (in *instance) getPodMatchLabels(tainr *types.Container) map[string]string {
	return map[string]string{
		config.LabelContainerID: tainr.ShortID,
	}
}

// waitReadyState will wait for the deployment to be ready.
func (in *instance) waitReadyState(tainr *types.Container, wait int) (DeployState, error) {
	for max := 0; max < wait; max++ {
		status, code, err := in.GetContainerStatus(tainr)
		if status != DeployPending || err != nil {
			// the container is this one, started by the caller, so its
			// exit code, when it ended at once, belongs on it
			tainr.SetExitCode(code)
			return status, err
		}
		time.Sleep(time.Second)
	}
	return DeployFailed, fmt.Errorf("timeout starting container")
}

// GetContainerStatus will return the state of the deployed container and,
// when the container has terminated, its exit code. The code is returned,
// not stored on the container: the read may run while a restart replaces
// the container, and storing it then would put the old run's code on the
// new one. A container that ran and exited with a non-zero code is
// completed, as in docker; only a container that could not be started is
// failed.
func (in *instance) GetContainerStatus(tainr *types.Container) (DeployState, int, error) {
	pod, err := in.cli.CoreV1().Pods(in.namespace).Get(context.Background(), tainr.GetPodName(), metav1.GetOptions{})
	if err != nil {
		// the pod was not read, so its state is not known: report pending
		// with the error, not failed. A caller that polls on this must not
		// end a run that only failed to be read, and a terminal state of
		// the pod is reported as failed below, where the pod was read
		return DeployPending, 0, err
	}
	state, term, err := podDeployState(pod)
	code := 0
	if term != nil {
		code = int(term.ExitCode)
	}
	return state, code, err
}

// podDeployState maps the status of a pod to the state of the container it
// runs, to the state it ended with when it did end, and to the error of a
// container that never started. A container that is still running has no state
// to end with, and no error to report.
func podDeployState(pod *corev1.Pod) (DeployState, *corev1.ContainerStateTerminated, error) {
	for _, status := range pod.Status.ContainerStatuses {
		if status.Name != "main" {
			continue
		}
		term := status.State.Terminated
		ters := status.LastTerminationState.Terminated
		if term == nil && ters != nil && ters.Reason == "Completed" {
			term = ters
		}
		if term != nil {
			if term.Reason == "StartError" || term.Reason == "ContainerCannotRun" {
				return DeployFailed, term, fmt.Errorf("failed to start container: %s", term.Message)
			}
			return DeployCompleted, term, nil
		}
		if status.RestartCount > 0 {
			return DeployFailed, nil, fmt.Errorf("failed to start container")
		}
		if status.State.Waiting != nil && status.State.Waiting.Reason == "ImagePullBackOff" {
			return DeployFailed, nil, fmt.Errorf("failed to start container; error pulling image")
		}
		if status.State.Running != nil {
			return DeployRunning, nil, nil
		}
	}
	if pod.Status.Phase == corev1.PodFailed {
		return DeployFailed, nil, fmt.Errorf("failed to start container")
	}
	return DeployPending, nil, nil
}

// waitInitContainerRunning will wait for a specific container in the
// deployment to be ready.
func (in *instance) waitInitContainerRunning(tainr *types.Container, name string, wait int) error {
	for max := 0; max < wait; max++ {
		pod, err := in.cli.CoreV1().Pods(in.namespace).Get(context.Background(), tainr.GetPodName(), metav1.GetOptions{})
		if err != nil {
			return err
		}
		if pod.Status.Phase == corev1.PodFailed {
			return fmt.Errorf("failed to start container")
		}
		for _, status := range pod.Status.InitContainerStatuses {
			if status.Name != name {
				continue
			}
			if status.State.Running != nil {
				return nil
			}
			if status.State.Terminated != nil && status.State.Terminated.ExitCode == 0 {
				return nil
			}
		}
		time.Sleep(time.Second)
	}
	return fmt.Errorf("timeout starting container")
}

// createSetupInitContainer creates an init container in order to copy data
// to the main container before starting it
func (in *instance) createSetupInitContainer(tainr *types.Container) (*corev1.Container, error) {
	pulpol, err := tainr.GetImagePullPolicy()
	if err != nil {
		return nil, err
	}
	container := in.containerTemplate
	container.Name = SetupInitContainerName
	container.Image = in.initImage
	container.ImagePullPolicy = pulpol
	container.Command = []string{"sh", "-c", "while [ ! -f /tmp/done ]; do sleep 0.1 ; done"}
	reqlimits, err := tainr.GetResourceRequirements(container.Resources)
	if err != nil {
		return nil, err
	}
	container.Resources = reqlimits
	return &container, nil
}

// addSetupInitContainer returns the setup init container if it already exists
// or creates it otherwise.
func (in *instance) addSetupInitContainer(tainr *types.Container, pod *corev1.Pod) (*corev1.Container, error) {
	for _, initContainer := range pod.Spec.InitContainers {
		if initContainer.Name == SetupInitContainerName {
			return &initContainer, nil
		}
	}
	return in.createSetupInitContainer(tainr)
}

// addVolumes will add an init-container SetupInitContainerName and creates volumes and
// volume mounts in both the init container and "main" container in order
// to copy data before the container is started. If files are included,
// rather than folders, it will create a configmap, and mounts the files
// from this created configmap.
func (in *instance) addVolumes(tainr *types.Container, pod *corev1.Pod) error {
	initContainer, err := in.addSetupInitContainer(tainr, pod)
	if err != nil {
		return err
	}

	volumes := []corev1.Volume{}
	mounts := []corev1.VolumeMount{}
	// the mounts of the local paths, to read their read-only flag, which
	// GetVolumeFolders and GetVolumeFiles drop
	local := tainr.GetVolumeMounts()

	for dst := range tainr.GetVolumeFolders() {
		id := toKubernetesName(dst)
		volumes = append(volumes,
			corev1.Volume{Name: id, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}})
		mounts = append(mounts, corev1.VolumeMount{Name: id, MountPath: dst, ReadOnly: local[dst].ReadOnly})
	}

	vfiles := tainr.GetVolumeFiles()
	if len(vfiles) > 0 {
		cm, err := in.createConfigMapFromFiles(tainr, vfiles)
		if err != nil {
			return err
		}

		volumes = append(volumes, corev1.Volume{
			Name: "vfiles",
			VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
				LocalObjectReference: corev1.LocalObjectReference{
					Name: cm.ObjectMeta.Name,
				},
			}},
		})
		for dst, src := range vfiles {
			mounts = append(mounts, corev1.VolumeMount{
				Name:      "vfiles",
				MountPath: dst,
				SubPath:   in.fileID(src),
				ReadOnly:  local[dst].ReadOnly,
			})
		}
	}

	// the init container extracts the host folder into the mount, so it
	// needs it writable even when the container itself mounts it read-only
	initMounts := make([]corev1.VolumeMount, len(mounts))
	for i, m := range mounts {
		m.ReadOnly = false
		initMounts[i] = m
	}
	initContainer.VolumeMounts = append(initContainer.VolumeMounts, initMounts...)
	pod.Spec.InitContainers = []corev1.Container{*initContainer}
	pod.Spec.Volumes = append(pod.Spec.Volumes, volumes...)
	pod.Spec.Containers[0].VolumeMounts = append(pod.Spec.Containers[0].VolumeMounts, mounts...)

	return nil
}

// addPreArchives will create a configmap per file, and add a volume and
// volume mount per file to the setup init container and main container, in
// order to copy data before the container is started. Each file gets its own
// configmap so the 1MiB configmap size limit applies to every file on its
// own, rather than to all files copied into the container combined. The
// number of files is capped by maxPreArchiveCMs (0 disables the cap), and
// the cap is checked before any configmap is created.
func (in *instance) addPreArchives(tainr *types.Container, pod *corev1.Pod) error {
	pfiles := tainr.GetPreArchiveFiles()
	if in.maxPreArchiveCMs > 0 && len(pfiles) > in.maxPreArchiveCMs {
		return fmt.Errorf("container has %d pre-archived files, but --pre-archive creates one configmap per file and the maximum is %d (configurable with --pre-archive-max-configmaps)", len(pfiles), in.maxPreArchiveCMs)
	}

	initContainer, err := in.addSetupInitContainer(tainr, pod)
	if err != nil {
		return err
	}

	volumes := []corev1.Volume{}
	mounts := []corev1.VolumeMount{}

	dsts := make([]string, 0, len(pfiles))
	for dst := range pfiles {
		dsts = append(dsts, dst)
	}
	sort.Strings(dsts)

	for _, dst := range dsts {
		info := pfiles[dst]
		id := in.fileID(dst)
		cm, err := in.createConfigMapFromRaw(tainr, tainr.ShortID+"-pf-"+id, map[string][]types.File{dst: info})
		if err != nil {
			return err
		}
		name := "pf-" + id
		volumes = append(volumes, corev1.Volume{
			Name: name,
			VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
				LocalObjectReference: corev1.LocalObjectReference{
					Name: cm.ObjectMeta.Name,
				},
				// kubernetes only accepts permission bits (0..0777) as item mode
				Items: []corev1.KeyToPath{{
					Key:  id,
					Path: path.Base(dst),
					Mode: func(i int32) *int32 { return &i }(int32(info[0].FileMode.Perm())),
				}},
			}},
		})
		mounts = append(mounts, corev1.VolumeMount{
			Name:      name,
			MountPath: dst,
			SubPath:   path.Base(dst),
		})
	}

	initContainer.VolumeMounts = append(initContainer.VolumeMounts, mounts...)
	pod.Spec.InitContainers = []corev1.Container{*initContainer}
	pod.Spec.Volumes = append(pod.Spec.Volumes, volumes...)
	pod.Spec.Containers[0].VolumeMounts = append(pod.Spec.Containers[0].VolumeMounts, mounts...)

	return nil
}

// addCopyHelper adds an init container that installs the kubedock binary
// in a volume that is mounted in the main container, so it can be used to
// copy files to and from the container without depending on tar or a shell
// in the image. The init container is added in front of the other init
// containers, as the setup init container only completes after kubedock has
// copied the volumes into it.
func (in *instance) addCopyHelper(tainr *types.Container, pod *corev1.Pod) error {
	pulpol, err := tainr.GetImagePullPolicy()
	if err != nil {
		return err
	}
	reqlimits, err := tainr.GetResourceRequirements(in.containerTemplate.Resources)
	if err != nil {
		return err
	}

	mount := corev1.VolumeMount{
		Name:      copyhelper.VolumeName,
		MountPath: copyhelper.MountPath,
	}

	container := in.containerTemplate
	container.Name = copyhelper.InitContainerName
	container.Image = in.initImage
	container.ImagePullPolicy = pulpol
	container.Command = []string{"/usr/local/bin/kubedock", "copy-helper", "install", copyhelper.Binary}
	container.Args = nil
	container.Resources = reqlimits
	container.VolumeMounts = append([]corev1.VolumeMount{}, mount)

	pod.Spec.InitContainers = append([]corev1.Container{container}, pod.Spec.InitContainers...)
	pod.Spec.Volumes = append(pod.Spec.Volumes, corev1.Volume{
		Name:         copyhelper.VolumeName,
		VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}},
	})
	pod.Spec.Containers[0].VolumeMounts = append(pod.Spec.Containers[0].VolumeMounts, mount)

	return nil
}

// addDindSidecar will add a docker-in-docker sidecar, adding a volume
// with /var/run/docker.sock to support docker-in-docker.
func (in *instance) addDindSidecar(tainr *types.Container, pod *corev1.Pod) error {
	pulpol, err := tainr.GetImagePullPolicy()
	if err != nil {
		return err
	}

	container := in.containerTemplate
	container.Name = "dind-sidecar"
	container.Image = in.dindImage
	container.ImagePullPolicy = pulpol
	container.Command = []string{"kubedock", "dind", "--kubedock-url", in.kuburl}
	pod.Spec.Containers = append([]corev1.Container{container}, pod.Spec.Containers...)

	pod.Spec.Volumes = append(pod.Spec.Volumes, corev1.Volume{
		Name:         "dind-socket",
		VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}},
	},
	)

	mount := corev1.VolumeMount{
		Name:      "dind-socket",
		MountPath: "/var/run",
	}
	pod.Spec.Containers[0].VolumeMounts = append(pod.Spec.Containers[0].VolumeMounts, mount)
	pod.Spec.Containers[1].VolumeMounts = append(pod.Spec.Containers[1].VolumeMounts, mount)

	return nil
}

// handleDindCompleted will shutdown the dind sidecar when the main
// container is completed to get the pod in a completed state.
func (in *instance) handleDindCompleted(tainr *types.Container) error {
	watcher, err := in.cli.CoreV1().Pods(in.namespace).Watch(context.TODO(), metav1.ListOptions{
		LabelSelector: config.LabelContainerID + "=" + tainr.ShortID,
	})
	if err != nil {
		return err
	}

	go func() {
		defer watcher.Stop()

		for event := range watcher.ResultChan() {
			if event.Type == watch.Modified {
				status, _, err := in.GetContainerStatus(tainr)
				if err != nil {
					klog.Errorf("error getting container status: %s", err)
					return
				}
				if status != DeployPending && status != DeployRunning {
					if err := in.touchFileInContainer(tainr, "dind-sidecar", "/var/run/shutdown"); err != nil {
						klog.Errorf("error triggering shutdown dind-sidecar: %s", err)
					}
					return
				}
			}
		}
	}()

	return nil
}

// createConfigMapFromFiles will create a configmap with given name, and adds
// given files to it. If failed, it will return an error.
func (in *instance) createConfigMapFromFiles(tainr *types.Container, files map[string]string) (*corev1.ConfigMap, error) {
	dat := map[string][]byte{}
	for _, dst := range files {
		d, err := in.readFile(dst)
		if err != nil {
			return nil, err
		}
		klog.V(3).Infof("adding %s to configmap %s", dst, tainr.ShortID)
		dat[in.fileID(dst)] = d
	}
	cm := corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:        tainr.ShortID + "-vf",
			Namespace:   in.namespace,
			Labels:      in.getLabels(nil, tainr),
			Annotations: in.getAnnotations(nil, tainr),
		},
		BinaryData: dat,
	}
	return in.cli.CoreV1().ConfigMaps(in.namespace).Create(context.Background(), &cm, metav1.CreateOptions{})
}

// createConfigMapFromRaw will create a configmap with given name, and adds
// given files to it. If failed, it will return an error.
func (in *instance) createConfigMapFromRaw(tainr *types.Container, name string, files map[string][]types.File) (*corev1.ConfigMap, error) {
	dat := map[string][]byte{}
	for src, d := range files {
		klog.V(3).Infof("adding %s to configmap %s", src, tainr.ShortID)
		for _, file := range d {
			dat[in.fileID(src)] = file.Data.Bytes()
		}
	}
	cm := corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Namespace:   in.namespace,
			Labels:      in.getLabels(nil, tainr),
			Annotations: in.getAnnotations(nil, tainr),
		},
		BinaryData: dat,
	}
	return in.cli.CoreV1().ConfigMaps(in.namespace).Create(context.Background(), &cm, metav1.CreateOptions{})
}

// copyVolumeFolders will copy the configured volumes of the container to
// the running init container, and signal the init container when finished
// with copying.
func (in *instance) copyVolumeFolders(tainr *types.Container, wait int) error {
	if err := in.waitInitContainerRunning(tainr, SetupInitContainerName, wait); err != nil {
		return err
	}

	if err := in.waitKubeletReady(tainr, SetupInitContainerName, wait); err != nil {
		return err
	}

	pod, err := in.cli.CoreV1().Pods(in.namespace).Get(context.Background(), tainr.GetPodName(), metav1.GetOptions{})
	if err != nil {
		return err
	}

	// Check if init container already completed - if so, skip copying
	for _, status := range pod.Status.InitContainerStatuses {
		if status.Name == SetupInitContainerName && status.State.Terminated != nil && status.State.Terminated.ExitCode == 0 {
			klog.V(2).Infof("Init container %s already completed, skipping volume copy", SetupInitContainerName)
			return nil
		}
	}

	volumes := tainr.GetVolumeFolders()
	for dst, src := range volumes {
		reader, writer := io.Pipe()
		packed := make(chan error, 1)
		go func() {
			err := tar.PackFolder(src, writer)
			if err != nil {
				// let the tar that extracts the archive fail as well,
				// rather than have it read a clean end of a truncated one
				writer.CloseWithError(err)
			} else {
				writer.Close()
			}
			packed <- err
		}()
		copyErr := exec.RemoteCmd(exec.Request{
			Client:     in.cli,
			RestConfig: in.cfg,
			Pod:        *pod,
			Container:  SetupInitContainerName,
			Cmd:        []string{"tar", "-xf", "-", "-C", dst},
			Stdin:      reader,
		})
		// the command is over: unblock the packing, which would wait on a
		// pipe that nobody reads anymore (an io.Pipe has no deadline)
		writer.Close()
		packErr := <-packed
		reader.Close()
		if copyErr != nil {
			return fmt.Errorf("error copying volume %s to %s: %w", src, dst, copyErr)
		}
		if packErr != nil {
			return fmt.Errorf("error archiving volume %s: %w", src, packErr)
		}
	}

	return in.touchFileInContainer(tainr, SetupInitContainerName, "/tmp/done")
}

// fileID will create an unique k8s compatible id to refer to the given file.
func (in *instance) fileID(file string) string {
	return fmt.Sprintf("%x", md5.Sum([]byte(file)))
}

// touchFileInContainer will touch a file in given container to signal
// processes running in the container.
func (in *instance) touchFileInContainer(tainr *types.Container, container, filename string) error {
	pod, err := in.cli.CoreV1().Pods(in.namespace).Get(context.Background(), tainr.GetPodName(), metav1.GetOptions{})
	if err != nil {
		return err
	}

	return exec.RemoteCmd(exec.Request{
		Client:     in.cli,
		RestConfig: in.cfg,
		Pod:        *pod,
		Container:  container,
		Cmd:        []string{"touch", filename},
		Stderr:     os.Stderr,
	})
}
