package backend

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/tools/cache"
	"k8s.io/klog"

	"github.com/joyrex2001/kubedock/internal/config"
)

// WatchContainers calls the given function for every change of the pods that
// run the containers of this instance, and for the ones that already exist
// when it is called, until the given channel is closed. It blocks, so call it
// in a goroutine. It returns an error when the pods cannot be listed and
// watched, which needs list and watch on pods in the namespace: without it the
// state of a container only follows its pod as often as a request for that
// container asks the api for it.
//
// The list is checked before the watch starts, and the watch itself is
// asked for once after the cache synced: a namespace that grants the list
// but not the watch is told apart there, as the informer would consider
// itself in step after the first list and retry the denied watch in the
// background without reporting anything.
func (in *instance) WatchContainers(stop <-chan struct{}, changed func(id string, state DeployState, exitCode int, podUID string)) error {
	sel := in.podSelector()
	if _, err := in.cli.CoreV1().Pods(in.namespace).List(context.Background(), metav1.ListOptions{Limit: 1, LabelSelector: sel}); err != nil {
		return err
	}
	f := informers.NewSharedInformerFactoryWithOptions(in.cli, 0,
		informers.WithNamespace(in.namespace),
		informers.WithTweakListOptions(func(o *metav1.ListOptions) { o.LabelSelector = sel }))
	pi := f.Core().V1().Pods().Informer()
	pi.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    func(obj interface{}) { podChanged(obj, changed) },
		UpdateFunc: func(_, obj interface{}) { podChanged(obj, changed) },
	})
	f.Start(stop)
	synced := true
	for _, ok := range f.WaitForCacheSync(stop) {
		synced = synced && ok
	}
	if !synced {
		// the list succeeded, but the watch did not come up, as when the
		// namespace grants list on pods but not watch: say so, rather
		// than wait for events that never come
		return fmt.Errorf("pod watch did not sync")
	}
	// a synced cache only proves the list landed: the informer considers
	// itself in step after the first list, and retries a denied watch in
	// the background without ever reporting it, so the state would stay
	// stale while lists skip polling. Ask for a watch once, directly: a
	// denied one answers at once
	if w, err := in.cli.CoreV1().Pods(in.namespace).Watch(context.Background(), metav1.ListOptions{LabelSelector: sel}); err != nil {
		return err
	} else {
		w.Stop()
	}
	klog.V(2).Infof("watching the pods of containers in namespace %s", in.namespace)
	<-stop
	return nil
}

// podSelector selects the pods this instance deployed.
func (in *instance) podSelector() string {
	return config.LabelKubedock + "=true," + config.LabelInstanceID + "=" + config.InstanceID
}

// podChanged reports the container of the given pod, and what its pod says
// about it. A pod that was deleted is of no use: its container is removed by
// the request that removed it, or by the reaper.
func podChanged(obj interface{}, changed func(id string, state DeployState, exitCode int, podUID string)) {
	pod, ok := obj.(*corev1.Pod)
	if !ok {
		return
	}
	id := pod.Labels[config.LabelContainerID]
	if id == "" {
		return
	}
	state, term, _ := podDeployState(pod)
	// A pod that is still pulling its image, or whose container restarted and
	// may run again, has not ended. Reading that as a failure would end the
	// container and spend the die event of its run before it ever started.
	if state == DeployFailed && term == nil && pod.Status.Phase != corev1.PodFailed {
		state = DeployPending
	}
	code := 0
	if term != nil {
		code = int(term.ExitCode)
	}
	changed(id, state, code, string(pod.UID))
}
