package backend

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/joyrex2001/kubedock/internal/model/types"
)

func TestAddNamedVolumes(t *testing.T) {
	tests := []struct {
		named  string
		in     *types.Container
		count  int
		claims []string
	}{
		{
			// docker volumes are not backed by default
			in:     &types.Container{Binds: []string{"cache:/home/user/.cache"}},
			count:  0,
			claims: []string{},
		},
		{
			named:  namedVolumesPVC,
			in:     &types.Container{Binds: []string{"cache:/home/user/.cache"}},
			count:  1,
			claims: []string{"kdvol-cache"},
		},
		{
			// a local path stays a local path
			named:  namedVolumesPVC,
			in:     &types.Container{Binds: []string{"/tmp/x:/x"}, Mounts: []types.Mount{{Type: "bind", Source: "/tmp/y", Target: "/y"}}},
			count:  0,
			claims: []string{},
		},
		{
			named:  namedVolumesPVC,
			in:     &types.Container{Binds: []string{"cache:/cache"}, Mounts: []types.Mount{{Type: "volume", Source: "logs", Target: "/var/log"}}},
			count:  2,
			claims: []string{"kdvol-cache", "kdvol-logs"},
		},
		{
			// one volume at two places is one volume of the pod, as a pod may
			// not carry two volumes of the same name
			named:  namedVolumesPVC,
			in:     &types.Container{Binds: []string{"cache:/a", "cache:/b"}},
			count:  1,
			claims: []string{"kdvol-cache"},
		},
		{
			// a claim name is a dns subdomain, so the case of a volume name
			// does not survive into it
			named:  namedVolumesPVC,
			in:     &types.Container{Binds: []string{"My_Cache:/c"}},
			count:  1,
			claims: []string{"kdvol-mycache"},
		},
	}

	for i, tst := range tests {
		pod := &corev1.Pod{
			Spec: corev1.PodSpec{
				Containers: []corev1.Container{{}},
			},
		}
		cli := fake.NewSimpleClientset()
		kub := &instance{
			cli:          cli,
			namespace:    "test",
			namedVolumes: tst.named,
			volumeSize:   resource.MustParse("1Gi"),
		}
		if err := kub.addNamedVolumes(tst.in, pod); err != nil {
			t.Errorf("failed test %d - expected no error but got: %v", i, err)
		}
		if len(pod.Spec.Volumes) != tst.count {
			t.Errorf("failed test %d - expected %d volumes, but got %d", i, tst.count, len(pod.Spec.Volumes))
		}
		for _, claim := range tst.claims {
			vol := corev1.Volume{}
			for _, v := range pod.Spec.Volumes {
				if v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == claim {
					vol = v
				}
			}
			if vol.Name != claim {
				t.Errorf("failed test %d - expected a volume for claim %s, but got %v", i, claim, pod.Spec.Volumes)
			}
			found := false
			for _, m := range pod.Spec.Containers[0].VolumeMounts {
				if m.Name == claim {
					found = true
				}
			}
			if !found {
				t.Errorf("failed test %d - expected claim %s to be mounted in the container", i, claim)
			}
			pvc, err := cli.CoreV1().PersistentVolumeClaims("test").Get(context.Background(), claim, metav1.GetOptions{})
			if err != nil {
				t.Errorf("failed test %d - expected claim %s to exist: %s", i, claim, err)
				continue
			}
			if pvc.Spec.AccessModes[0] != corev1.ReadWriteOnce {
				t.Errorf("failed test %d - expected claim %s to be ReadWriteOnce, but got %v", i, claim, pvc.Spec.AccessModes)
			}
			if q := pvc.Spec.Resources.Requests[corev1.ResourceStorage]; q.String() != "1Gi" {
				t.Errorf("failed test %d - expected claim %s to request 1Gi, but got %s", i, claim, q.String())
			}
		}
	}
}

func TestCreateAndDeleteVolume(t *testing.T) {
	cli := fake.NewSimpleClientset(
		&corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Name: "cache", Namespace: "test"},
		},
	)
	kub := &instance{cli: cli, namespace: "test", namedVolumes: namedVolumesPVC, volumeSize: resource.MustParse("1Gi")}

	// starting two containers with the same volume may not fail, and may not
	// create a claim for each of them
	if err := kub.CreateVolume("cache"); err != nil {
		t.Errorf("expected no error but got: %v", err)
	}
	if err := kub.CreateVolume("cache"); err != nil {
		t.Errorf("expected no error but got: %v", err)
	}
	pvcs, err := cli.CoreV1().PersistentVolumeClaims("test").List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatalf("expected no error but got: %v", err)
	}
	if len(pvcs.Items) != 2 {
		t.Fatalf("expected 2 claims (the existing one and the volume), but got %v", pvcs.Items)
	}

	if err := kub.DeleteVolume("cache"); err != nil {
		t.Errorf("expected no error but got: %v", err)
	}
	// a claim that something else owns is left alone
	if _, err := cli.CoreV1().PersistentVolumeClaims("test").Get(context.Background(), "cache", metav1.GetOptions{}); err != nil {
		t.Errorf("expected the claim 'cache' to be left alone: %s", err)
	}
	if _, err := cli.CoreV1().PersistentVolumeClaims("test").Get(context.Background(), "kdvol-cache", metav1.GetOptions{}); err == nil {
		t.Errorf("expected the claim of the volume to be deleted")
	}
	// a volume that does not exist is not an error
	if err := kub.DeleteVolume("cache"); err != nil {
		t.Errorf("expected no error but got: %v", err)
	}
}

func TestVolumeBackendNotSupported(t *testing.T) {
	cli := fake.NewSimpleClientset()
	kub, err := New(Config{Client: cli, Namespace: "test", NamedVolumes: "hostpath"})
	if err == nil {
		t.Errorf("expected an error for an unsupported named volume backend")
	}
	if kub != nil {
		t.Errorf("expected no backend, but got %v", kub)
	}
}

// TestAddNamedVolumesReadOnly checks that one volume mounted at several
// places gets one volume of the pod and a mount per place, and that the read
// only flag of the mount reaches the container.
func TestAddNamedVolumesReadOnly(t *testing.T) {
	pod := &corev1.Pod{Spec: corev1.PodSpec{Containers: []corev1.Container{{}}}}
	kub := &instance{
		cli:          fake.NewSimpleClientset(),
		namespace:    "test",
		namedVolumes: namedVolumesPVC,
		volumeSize:   resource.MustParse("1Gi"),
	}
	in := &types.Container{Binds: []string{"cache:/data:ro", "cache:/scratch"}}
	if err := kub.addNamedVolumes(in, pod); err != nil {
		t.Fatalf("expected no error but got: %v", err)
	}
	if len(pod.Spec.Volumes) != 1 {
		t.Errorf("expected 1 volume of the pod, but got %v", pod.Spec.Volumes)
	}
	ro := map[string]bool{}
	for _, m := range pod.Spec.Containers[0].VolumeMounts {
		ro[m.MountPath] = m.ReadOnly
	}
	if len(ro) != 2 || !ro["/data"] || ro["/scratch"] {
		t.Errorf("expected /data read only and /scratch writable, but got %v", ro)
	}
}
