package backend

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/joyrex2001/kubedock/internal/config"
	"github.com/joyrex2001/kubedock/internal/model/types"
)

func TestDeleteContainerKubedockID(t *testing.T) {
	tests := []struct {
		in  *types.Container
		kub *instance
		ins int
	}{
		{
			kub: &instance{
				namespace: "default",
				cli: fake.NewSimpleClientset(&corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "tb303",
						Namespace: "default",
					},
				}),
			},
			in:  &types.Container{ID: "rc752", ShortID: "tb303", Name: "f1spirit"},
			ins: 1,
		},
		{
			kub: &instance{
				namespace: "default",
				cli: fake.NewSimpleClientset(&corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "tb303",
						Namespace: "default",
						Labels:    map[string]string{config.LabelContainerID: "tb303", config.LabelInstanceID: "6502"},
					},
				}),
			},
			in:  &types.Container{ID: "rc752", ShortID: "tb303", Name: "f1spirit"},
			ins: 1,
		},
		{
			kub: &instance{
				namespace: "default",
				cli: fake.NewSimpleClientset(&corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "tb303",
						Namespace: "default",
						Labels:    map[string]string{config.LabelContainerID: "tb303", config.LabelInstanceID: "z80"},
					},
				}),
			},
			in:  &types.Container{ID: "rc752", ShortID: "tb303", Name: "f1spirit"},
			ins: 0,
		},
	}

	for i, tst := range tests {
		if err := tst.kub.DeleteWithKubedockID("z80"); err != nil {
			t.Errorf("failed test %d - unexpected error  %s", i, err)
		}
		pods, _ := tst.kub.cli.CoreV1().Pods("default").List(context.Background(), metav1.ListOptions{})
		cnt := len(pods.Items)
		if cnt != tst.ins {
			t.Errorf("failed delete instances test %d - expected %d remaining deployments but got %d", i, tst.ins, cnt)
		}
	}
}

func TestDeleteContainers(t *testing.T) {
	tests := []struct {
		in  *types.Container
		kub *instance
		cnt int
	}{
		{
			kub: &instance{
				namespace: "default",
				cli: fake.NewSimpleClientset(&corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "tb303",
						Namespace: "default",
					},
				}),
			},
			in:  &types.Container{ID: "rc752", ShortID: "tb303", Name: "f1spirit"},
			cnt: 1,
		},
		{
			kub: &instance{
				namespace: "default",
				cli: fake.NewSimpleClientset(&corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "tb303",
						Namespace: "default",
						Labels:    map[string]string{config.LabelContainerID: "tb303", config.LabelInstanceID: "6502"},
					},
				}),
			},
			in:  &types.Container{ID: "rc752", ShortID: "tb303", Name: "f1spirit"},
			cnt: 0,
		},
		{
			kub: &instance{
				namespace: "default",
				cli: fake.NewSimpleClientset(&corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "tb303",
						Namespace: "default",
						Labels:    map[string]string{config.LabelContainerID: "tb303", config.LabelInstanceID: "z80"},
					},
				}),
			},
			in:  &types.Container{ID: "rc752", ShortID: "tb303", Name: "f1spirit"},
			cnt: 0,
		},
	}

	for i, tst := range tests {
		if err := tst.kub.DeleteContainer(tst.in); err != nil {
			t.Errorf("failed test %d - unexpected error  %s", i, err)
		}
		pods, _ := tst.kub.cli.CoreV1().Pods("default").List(context.Background(), metav1.ListOptions{})
		cnt := len(pods.Items)
		if cnt != tst.cnt {
			t.Errorf("failed test %d - expected %d remaining deployments but got %d", i, tst.cnt, cnt)
		}
	}
}

func TestDeleteContainerKubedock(t *testing.T) {
	tests := []struct {
		in  *types.Container
		kub *instance
		all int
	}{
		{
			kub: &instance{
				namespace: "default",
				cli: fake.NewSimpleClientset(&corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "tb303",
						Namespace: "default",
					},
				}),
			},
			in:  &types.Container{ID: "rc752", ShortID: "tb303", Name: "f1spirit"},
			all: 1,
		},
		{
			kub: &instance{
				namespace: "default",
				cli: fake.NewSimpleClientset(&corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "tb303",
						Namespace: "default",
						Labels:    map[string]string{config.LabelKubedock: "true", config.LabelInstanceID: "6502"},
					},
				}),
			},
			in:  &types.Container{ID: "rc752", ShortID: "tb303", Name: "f1spirit"},
			all: 0,
		},
		{
			kub: &instance{
				namespace: "default",
				cli: fake.NewSimpleClientset(&corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "tb303",
						Namespace: "default",
						Labels:    map[string]string{config.LabelKubedock: "true", config.LabelInstanceID: "z80"},
					},
				}),
			},
			in:  &types.Container{ID: "rc752", ShortID: "tb303", Name: "f1spirit"},
			all: 0,
		},
	}

	for i, tst := range tests {
		if err := tst.kub.DeleteAll(); err != nil {
			t.Errorf("failed test %d - unexpected error  %s", i, err)
		}
		pods, _ := tst.kub.cli.CoreV1().Pods("default").List(context.Background(), metav1.ListOptions{})
		cnt := len(pods.Items)
		if cnt != tst.all {
			t.Errorf("failed delete all test %d - expected %d remaining deployments but got %d", i, tst.all, cnt)
		}
	}
}

func TestDeleteServices(t *testing.T) {
	tests := []struct {
		id  string
		kub *instance
		cnt int
	}{
		{
			kub: &instance{
				namespace: "default",
				cli: fake.NewSimpleClientset(&corev1.Service{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "tr909",
						Namespace: "default",
					},
				}),
			},
			id:  "tb303",
			cnt: 1,
		},
		{
			kub: &instance{
				namespace: "default",
				cli: fake.NewSimpleClientset(&corev1.Service{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "tr909",
						Namespace: "default",
						Labels:    map[string]string{config.LabelContainerID: "tb303"},
					},
				}),
			},
			id:  "tb303",
			cnt: 0,
		},
	}

	for i, tst := range tests {
		if err := tst.kub.deleteServices(config.LabelContainerID + "=" + tst.id); err != nil {
			t.Errorf("failed test %d - unexpected error  %s", i, err)
		}
		svcs, _ := tst.kub.cli.CoreV1().Services("default").List(context.Background(), metav1.ListOptions{})
		cnt := len(svcs.Items)
		if cnt != tst.cnt {
			t.Errorf("failed test %d - expected %d remaining services but got %d", i, tst.cnt, cnt)
		}
	}
}
func TestDeleteContainersOlderThan(t *testing.T) {
	tests := []struct {
		cnt int
		kub *instance
	}{
		{
			kub: &instance{
				namespace: "default",
				cli: fake.NewSimpleClientset(&corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "f1spirit",
						Namespace: "default",
					},
				}),
			},
			cnt: 1,
		},
		{
			kub: &instance{
				namespace: "default",
				cli: fake.NewSimpleClientset(&corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "f1spirit",
						Namespace: "default",
						Labels:    map[string]string{config.LabelKubedock: "true"},
					},
				}),
			},
			cnt: 0,
		},
		{
			kub: &instance{
				namespace: "default",
				cli: fake.NewSimpleClientset(&corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:              "f1spirit",
						Namespace:         "default",
						Labels:            map[string]string{config.LabelKubedock: "true"},
						DeletionTimestamp: &metav1.Time{},
					},
				}),
			},
			cnt: 1,
		},
	}

	for i, tst := range tests {
		tst.kub.DeleteContainersOlderThan(100 * time.Millisecond)
		pods, _ := tst.kub.cli.CoreV1().Pods("default").List(context.Background(), metav1.ListOptions{})
		cnt := len(pods.Items)
		if cnt != tst.cnt {
			t.Errorf("failed test %d - expected %d remaining deployments but got %d", i, tst.cnt, cnt)
		}
	}
}

func TestDeletePodsOlderThan(t *testing.T) {
	tests := []struct {
		cnt int
		kub *instance
	}{
		{
			kub: &instance{
				namespace: "default",
				cli: fake.NewSimpleClientset(&corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "f1spirit",
						Namespace: "default",
					},
				}),
			},
			cnt: 1,
		},
		{
			kub: &instance{
				namespace: "default",
				cli: fake.NewSimpleClientset(&corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "f1spirit",
						Namespace: "default",
						Labels:    map[string]string{config.LabelKubedock: "true"},
					},
				}),
			},
			cnt: 0,
		},
		{
			kub: &instance{
				namespace: "default",
				cli: fake.NewSimpleClientset(&corev1.Pod{
					ObjectMeta: metav1.ObjectMeta{
						Name:              "f1spirit",
						Namespace:         "default",
						Labels:            map[string]string{config.LabelKubedock: "true"},
						DeletionTimestamp: &metav1.Time{},
					},
				}),
			},
			cnt: 1,
		},
	}

	for i, tst := range tests {
		tst.kub.DeletePodsOlderThan(100 * time.Millisecond)
		pods, _ := tst.kub.cli.CoreV1().Pods("default").List(context.Background(), metav1.ListOptions{})
		cnt := len(pods.Items)
		if cnt != tst.cnt {
			t.Errorf("failed test %d - expected %d remaining deployments but got %d", i, tst.cnt, cnt)
		}
	}
}

func TestServiceContainersOlderThan(t *testing.T) {
	tests := []struct {
		cnt int
		kub *instance
	}{
		{
			kub: &instance{
				namespace: "default",
				cli: fake.NewSimpleClientset(&corev1.Service{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "f1spirit",
						Namespace: "default",
					},
				}),
			},
			cnt: 1,
		},
		{
			kub: &instance{
				namespace: "default",
				cli: fake.NewSimpleClientset(&corev1.Service{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "f1spirit",
						Namespace: "default",
						Labels:    map[string]string{config.LabelKubedock: "true"},
					},
				}),
			},
			cnt: 0,
		},
		{
			kub: &instance{
				namespace: "default",
				cli: fake.NewSimpleClientset(&corev1.Service{
					ObjectMeta: metav1.ObjectMeta{
						Name:              "f1spirit",
						Namespace:         "default",
						Labels:            map[string]string{config.LabelKubedock: "true"},
						DeletionTimestamp: &metav1.Time{},
					},
				}),
			},
			cnt: 1,
		},
	}

	for i, tst := range tests {
		tst.kub.DeleteServicesOlderThan(100 * time.Millisecond)
		svcs, _ := tst.kub.cli.CoreV1().Services("default").List(context.Background(), metav1.ListOptions{})
		cnt := len(svcs.Items)
		if cnt != tst.cnt {
			t.Errorf("failed test %d - expected %d remaining services but got %d", i, tst.cnt, cnt)
		}
	}
}

func TestDeleteConfigMapsOlderThan(t *testing.T) {
	tests := []struct {
		cnt int
		kub *instance
	}{
		{
			kub: &instance{
				namespace: "default",
				cli: fake.NewSimpleClientset(&corev1.ConfigMap{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "f1spirit",
						Namespace: "default",
					},
				}),
			},
			cnt: 1,
		},
		{
			kub: &instance{
				namespace: "default",
				cli: fake.NewSimpleClientset(&corev1.ConfigMap{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "f1spirit",
						Namespace: "default",
						Labels:    map[string]string{config.LabelKubedock: "true"},
					},
				}),
			},
			cnt: 0,
		},
		{
			kub: &instance{
				namespace: "default",
				cli: fake.NewSimpleClientset(&corev1.ConfigMap{
					ObjectMeta: metav1.ObjectMeta{
						Name:              "f1spirit",
						Namespace:         "default",
						Labels:            map[string]string{config.LabelKubedock: "true"},
						DeletionTimestamp: &metav1.Time{},
					},
				}),
			},
			cnt: 1,
		},
	}

	for i, tst := range tests {
		tst.kub.DeleteConfigMapsOlderThan(100 * time.Millisecond)
		cms, _ := tst.kub.cli.CoreV1().ConfigMaps("default").List(context.Background(), metav1.ListOptions{})
		cnt := len(cms.Items)
		if cnt != tst.cnt {
			t.Errorf("failed test %d - expected %d remaining configmaps but got %d", i, tst.cnt, cnt)
		}
	}
}

func TestWatchDeleteContainer(t *testing.T) {
	kub := &instance{
		namespace: "default",
		cli: fake.NewSimpleClientset(&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "f1spirit",
				Namespace: "default",
				Labels:    map[string]string{config.LabelContainerID: "303"},
			},
		}),
		timeOut: 1, // 1s timeout
	}

	tainr := &types.Container{ShortID: "303"}

	start := time.Now()
	delch, err := kub.WatchDeleteContainer(tainr)
	if err != nil {
		t.Errorf("unexpected error: %s", err)
	}
	err = kub.DeleteContainer(tainr)
	if err != nil {
		t.Errorf("unexpected error: %s", err)
	}
	<-delch
	if time.Since(start) >= time.Second {
		t.Errorf("unexpected timeout")
	}

	// the pod is gone: there is no delete to wait for
	start = time.Now()
	delch, err = kub.WatchDeleteContainer(tainr)
	if err != nil {
		t.Errorf("unexpected error: %s", err)
	}
	<-delch
	if time.Since(start) >= time.Second {
		t.Errorf("expected no wait for a container without a pod")
	}
}

func TestDeleteContainersOlderThanDeletesItsResources(t *testing.T) {
	now := metav1.Now()
	own := map[string]string{config.LabelKubedock: "true", config.LabelContainerID: "0123456789ab"}
	other := map[string]string{config.LabelKubedock: "true", config.LabelContainerID: "ba9876543210"}
	kub := &instance{
		namespace: "default",
		cli: fake.NewSimpleClientset(
			&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "kubedock-old-0123456789ab", Namespace: "default", Labels: own}},
			&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "own", Namespace: "default", Labels: own, CreationTimestamp: now}},
			&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "own", Namespace: "default", Labels: own, CreationTimestamp: now}},
			&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "other", Namespace: "default", Labels: other, CreationTimestamp: now}},
		),
	}
	if err := kub.DeleteContainersOlderThan(time.Hour); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	svcs, _ := kub.cli.CoreV1().Services("default").List(context.Background(), metav1.ListOptions{})
	names := []string{}
	for _, svc := range svcs.Items {
		names = append(names, svc.Name)
	}
	if len(names) != 1 || names[0] != "other" {
		t.Errorf("expected only the service of the other container to remain, got %v", names)
	}
	cms, _ := kub.cli.CoreV1().ConfigMaps("default").List(context.Background(), metav1.ListOptions{})
	if len(cms.Items) != 0 {
		t.Errorf("expected the configmap of the deleted pod to be deleted, got %d configmaps", len(cms.Items))
	}
}
