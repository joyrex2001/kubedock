package state

import (
	"context"
	"testing"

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
	container := &types.Container{ID: "0123456789abcdef", ShortID: "0123456789ab", Name: "demo", Image: "node:20-bookworm", Env: []string{"A=B"}}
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
	if got.Name != "demo" || got.Image != "node:20-bookworm" {
		t.Fatalf("restored container = %+v", got)
	}
	if _, err := restored.GetVolume("cache"); err != nil {
		t.Fatal(err)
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
