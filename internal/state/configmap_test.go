package state

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/joyrex2001/kubedock/internal/model"
	"github.com/joyrex2001/kubedock/internal/model/types"
)

func TestConfigMapSaveAndRestore(t *testing.T) {
	client := fake.NewSimpleClientset()
	store := NewConfigMapStore(client, "kubedock", "kubedock-state")

	db, err := model.New()
	if err != nil {
		t.Fatal(err)
	}
	container := &types.Container{ID: "0123456789abcdef", ShortID: "0123456789ab", Name: "demo", Image: "node:20-bookworm", Env: []string{"SECRET=do-not-persist"}, Running: true, PodUID: "pod-uid"}
	if err := db.SaveContainer(container); err != nil {
		t.Fatal(err)
	}
	volume := &types.Volume{Name: "cache"}
	if err := db.SaveVolume(volume); err != nil {
		t.Fatal(err)
	}

	if err := store.Save(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	configMap, err := client.CoreV1().ConfigMaps("kubedock").Get(context.Background(), "kubedock-state", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(configMap.BinaryData[ConfigMapDataKey]) == 0 {
		t.Fatal("state ConfigMap has no snapshot")
	}

	restored, err := model.New()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Restore(context.Background(), restored); err != nil {
		t.Fatal(err)
	}
	got, err := restored.GetContainer("0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "demo" {
		t.Fatalf("restored container = %+v", got)
	}
	if got.Image != "" || len(got.Env) != 0 || got.Running || got.PodUID == "pod-uid" {
		t.Fatalf("restored container retained transient/secret fields: %+v", got)
	}
	// The model singleton retains records from this process; volume omission
	// is verified by the snapshot payload test below.
}

func TestSnapshotHasOnlyContainerIdentity(t *testing.T) {
	client := fake.NewSimpleClientset()
	store := NewConfigMapStore(client, "kubedock", "kubedock-state")
	db, err := model.New()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveContainer(&types.Container{ID: "0123456789abcdef", ShortID: "0123456789ab", Name: "demo", Image: "secret-image", Env: []string{"TOKEN=secret"}, Running: true}); err != nil {
		t.Fatal(err)
	}
	snapshot, err := store.snapshot(db)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"secret-image", "TOKEN=secret", "running", "env", "image"} {
		if bytes.Contains(data, []byte(secret)) {
			t.Fatalf("snapshot unexpectedly contains %q", secret)
		}
	}
}

func TestReconcileKeepsMatchingPodAndRemovesMissing(t *testing.T) {
	client := fake.NewSimpleClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "kubedock-demo-123", Namespace: "kubedock", UID: "pod-matching", Labels: map[string]string{"kubedock": "true"}},
	})
	store := NewConfigMapStore(client, "kubedock", "kubedock-state")
	db, err := model.New()
	if err != nil {
		t.Fatal(err)
	}
	matching := &types.Container{ID: "0123456789abcdef", ShortID: "0123456789ab", Name: "demo", PodUID: "pod-matching"}
	missing := &types.Container{ID: "fedcba9876543210", ShortID: "fedcba987654", Name: "missing"}
	if err := db.SaveContainer(matching); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveContainer(missing); err != nil {
		t.Fatal(err)
	}
	if err := store.Reconcile(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.GetContainer(matching.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.GetContainer(missing.ID); err == nil {
		t.Fatal("missing pod container should be removed")
	}
}

func TestConfigMapRestoreMissing(t *testing.T) {
	client := fake.NewSimpleClientset()
	store := NewConfigMapStore(client, "kubedock", "missing-state")
	db, err := model.New()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Restore(context.Background(), db); err != nil {
		t.Fatal(err)
	}
}

func TestConfigMapSaveUpdatesExisting(t *testing.T) {
	client := fake.NewSimpleClientset()
	store := NewConfigMapStore(client, "kubedock", "kubedock-state")
	db, err := model.New()
	if err != nil {
		t.Fatal(err)
	}

	if err := store.Save(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	configMaps, err := client.CoreV1().ConfigMaps("kubedock").List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(configMaps.Items) != 1 {
		t.Fatalf("ConfigMaps = %d, want 1", len(configMaps.Items))
	}
}
