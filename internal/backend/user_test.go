package backend

import (
	"reflect"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/joyrex2001/kubedock/internal/model/types"
)

func TestExecCommand(t *testing.T) {
	tests := []struct {
		ex  *types.Exec
		out []string
	}{
		{ex: &types.Exec{Cmd: []string{"pwd"}}, out: []string{"pwd"}},
		{
			ex:  &types.Exec{Cmd: []string{"ls", "-l", "a b"}, WorkingDir: "/w$x y"},
			out: []string{"sh", "-c", `cd "$1" || exit 127; shift; exec "$@"`, "sh", "/w$x y", "ls", "-l", "a b"},
		},
	}
	for i, tst := range tests {
		if res := execCommand(tst.ex); !reflect.DeepEqual(res, tst.out) {
			t.Errorf("failed test %d - expected %q, but got %q", i, tst.out, res)
		}
	}
}

func TestGetContainerUser(t *testing.T) {
	tainr := &types.Container{ID: "rc752", ShortID: "tb303", Name: "f1spirit"}
	pod := func(statuses ...corev1.ContainerStatus) *corev1.Pod {
		return &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: tainr.GetPodName(), Namespace: "default"},
			Status:     corev1.PodStatus{ContainerStatuses: statuses},
		}
	}
	user := func(uid, gid int64) *corev1.ContainerUser {
		return &corev1.ContainerUser{Linux: &corev1.LinuxContainerUser{UID: uid, GID: gid}}
	}
	tests := []struct {
		pod *corev1.Pod
		out *ContainerUser
	}{
		{pod: pod(corev1.ContainerStatus{Name: "main", User: user(1000, 2000)}), out: &ContainerUser{UID: 1000, GID: 2000}},
		{pod: pod(corev1.ContainerStatus{Name: "dind-sidecar", User: user(0, 0)}, corev1.ContainerStatus{Name: "main", User: user(1000, 1000)}), out: &ContainerUser{UID: 1000, GID: 1000}},
		{pod: pod(corev1.ContainerStatus{Name: "main"}), out: nil},
		{pod: pod(corev1.ContainerStatus{Name: "main", User: &corev1.ContainerUser{}}), out: nil},
		{pod: pod(), out: nil},
	}
	for i, tst := range tests {
		kub := &instance{namespace: "default", cli: fake.NewSimpleClientset(tst.pod)}
		res, err := kub.GetContainerUser(tainr)
		if err != nil {
			t.Errorf("failed test %d - unexpected error: %s", i, err)
		}
		if !reflect.DeepEqual(res, tst.out) {
			t.Errorf("failed test %d - expected %+v, but got %+v", i, tst.out, res)
		}
	}

	kub := &instance{namespace: "default", cli: fake.NewSimpleClientset()}
	if _, err := kub.GetContainerUser(tainr); err == nil {
		t.Errorf("expected an error when the pod does not exist")
	}
}
