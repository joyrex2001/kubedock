package backend

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/joyrex2001/kubedock/internal/config"
)

func TestPodDeployState(t *testing.T) {
	tests := []struct {
		pod      *corev1.Pod
		state    DeployState
		exitCode int
		exit     bool
		failed   bool
	}{
		{
			pod: podStatus(&corev1.ContainerStatus{
				Name:  "main",
				State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
			}),
			state: DeployRunning,
		},
		{
			pod: podStatus(&corev1.ContainerStatus{
				Name:  "main",
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 7}},
			}),
			state:    DeployCompleted,
			exitCode: 7,
			exit:     true,
		},
		{
			pod: podStatus(&corev1.ContainerStatus{
				Name: "main",
				LastTerminationState: corev1.ContainerState{
					Terminated: &corev1.ContainerStateTerminated{ExitCode: 3, Reason: "Completed"},
				},
			}),
			state:    DeployCompleted,
			exitCode: 3,
			exit:     true,
		},
		{
			pod: podStatus(&corev1.ContainerStatus{
				Name:  "main",
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 128, Reason: "StartError"}},
			}),
			state:    DeployFailed,
			exitCode: 128,
			exit:     true,
			failed:   true,
		},
		{
			pod: podStatus(&corev1.ContainerStatus{
				Name:  "main",
				State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}},
			}),
			state:  DeployFailed,
			failed: true,
		},
		{
			pod: podStatus(&corev1.ContainerStatus{
				Name:  "sidecar",
				State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
			}),
			state: DeployPending,
		},
		{pod: &corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodFailed}}, state: DeployFailed, failed: true},
		{pod: &corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodPending}}, state: DeployPending},
	}
	for i, tst := range tests {
		state, term, err := podDeployState(tst.pod)
		code := 0
		if term != nil {
			code = int(term.ExitCode)
		}
		if state != tst.state || code != tst.exitCode || (term != nil) != tst.exit || (err != nil) != tst.failed {
			t.Errorf("failed test %d - expected %d/%d/%t/%t, but got %d/%d/%t/%t", i, tst.state, tst.exitCode, tst.exit, tst.failed, state, code, term != nil, err != nil)
		}
	}
}

// The watch reports the container of the pod, by the short id it carries as a
// label; a pod without that label belongs to somebody else.
func TestPodChanged(t *testing.T) {
	tests := []struct {
		labels map[string]string
		id     string
		report bool
	}{
		{labels: map[string]string{config.LabelContainerID: "abcd1234ef56"}, id: "abcd1234ef56", report: true},
		{labels: map[string]string{}, report: false},
	}
	for i, tst := range tests {
		seen := []string{}
		pod := podStatus(&corev1.ContainerStatus{
			Name:  "main",
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 9}},
		})
		pod.Labels = tst.labels
		podChanged(pod, func(id string, state DeployState, exitCode int, podUID string) {
			seen = append(seen, id)
			if state != DeployCompleted || exitCode != 9 {
				t.Errorf("failed test %d - expected the container to have exited with 9, got %d/%d", i, state, exitCode)
			}
		})
		if len(seen) != 1 && tst.report {
			t.Errorf("failed test %d - expected a report for %q, but got none", i, tst.id)
		}
		if len(seen) != 0 && !tst.report {
			t.Errorf("failed test %d - expected no report for a pod without the label of a container, but got %v", i, seen)
		}
		if len(seen) == 1 && seen[0] != tst.id {
			t.Errorf("failed test %d - expected a report for %q, but got %v", i, tst.id, seen)
		}
	}
}

// podStatus is a pod that reports the given status of its main container.
func podStatus(statuses ...*corev1.ContainerStatus) *corev1.Pod {
	list := []corev1.ContainerStatus{}
	for _, s := range statuses {
		list = append(list, *s)
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "kubedock-test-abcd1234ef56", Namespace: "default"},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: list},
	}
}

// TestPodChangedPullBackOff checks that a pod that has not run yet is not
// reported as a container that ended: an image that is still being pulled, or
// a container that restarted and may run again, is not the end of a run.
func TestPodChangedPullBackOff(t *testing.T) {
	tests := []struct {
		name  string
		pod   *corev1.Pod
		state DeployState
	}{
		{
			name: "pull back off",
			pod: podStatus(&corev1.ContainerStatus{
				Name:  "main",
				State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}},
			}),
			state: DeployPending,
		},
		{
			name: "restarted container",
			pod: podStatus(&corev1.ContainerStatus{
				Name:         "main",
				RestartCount: 2,
				State:        corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
			}),
			state: DeployPending,
		},
		{
			// a container that did terminate has ended, whatever it says
			name: "start error",
			pod: podStatus(&corev1.ContainerStatus{
				Name:  "main",
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 126, Reason: "StartError"}},
			}),
			state: DeployFailed,
		},
		{
			name: "failed pod",
			pod: func() *corev1.Pod {
				p := podStatus(&corev1.ContainerStatus{Name: "main"})
				p.Status.Phase = corev1.PodFailed
				return p
			}(),
			state: DeployFailed,
		},
	}
	for _, tst := range tests {
		t.Run(tst.name, func(t *testing.T) {
			tst.pod.Labels = map[string]string{config.LabelContainerID: "abcd1234ef56"}
			seen := false
			got := DeployPending
			podChanged(tst.pod, func(id string, state DeployState, exitCode int, podUID string) {
				seen, got = true, state
			})
			if !seen {
				t.Fatalf("expected the pod of a container to be reported")
			}
			if got != tst.state {
				t.Errorf("expected %v, but got %v", tst.state, got)
			}
		})
	}
}
