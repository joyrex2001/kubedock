package backend

import (
	"context"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/joyrex2001/kubedock/internal/model/types"
)

// ContainerUser is the user the main container of a pod runs as.
type ContainerUser struct {
	UID int64
	GID int64
}

// GetContainerUser returns the user the main container of the given
// container's pod runs as, as the kubelet reports it in the status of the
// container. It returns nil when the status does not report it, which is
// the case on clusters before kubernetes 1.33, unless the
// SupplementalGroupsPolicy feature gate is enabled, and with runtimes that
// do not support it.
func (in *instance) GetContainerUser(tainr *types.Container) (*ContainerUser, error) {
	pod, err := in.cli.CoreV1().Pods(in.namespace).Get(context.Background(), tainr.GetPodName(), metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	for _, status := range pod.Status.ContainerStatuses {
		if status.Name != "main" || status.User == nil || status.User.Linux == nil {
			continue
		}
		return &ContainerUser{UID: status.User.Linux.UID, GID: status.User.Linux.GID}, nil
	}
	return nil, nil
}
