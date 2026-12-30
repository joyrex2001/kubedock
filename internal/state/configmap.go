package state

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
	"k8s.io/klog"

	"github.com/joyrex2001/kubedock/internal/config"
	"github.com/joyrex2001/kubedock/internal/model"
	"github.com/joyrex2001/kubedock/internal/model/types"
)

const ConfigMapDataKey = "state.json"
const DefaultConfigMapName = "kubedock-state"
const DefaultStateInterval = 30 * time.Second
const MaxStateSize = 1024 * 1024

// PersistedContainer is the durable Docker-facing subset of Container state.
type PersistedContainer struct {
	ID      string    `json:"id"`
	ShortID string    `json:"shortId"`
	Name    string    `json:"name"`
	PodUID  string    `json:"podUid,omitempty"`
	Created time.Time `json:"created"`
}

// Snapshot is the versioned Docker-facing state persisted in a ConfigMap.
type Snapshot struct {
	Version    int                  `json:"version"`
	SavedAt    time.Time            `json:"savedAt"`
	Generation string               `json:"generation"`
	Instance   string               `json:"instance"`
	Containers []PersistedContainer `json:"containers"`
}

// ConfigMapStore persists Kubedock state to a namespace-local ConfigMap.
type ConfigMapStore struct {
	cli        kubernetes.Interface
	namespace  string
	name       string
	instance   string
	generation uint64
}

func NewConfigMapStore(cli kubernetes.Interface, namespace, name string) *ConfigMapStore {
	return &ConfigMapStore{
		cli: cli, namespace: namespace, name: name,
		instance: config.InstanceID,
	}
}

func (s *ConfigMapStore) snapshot(db *model.Database) (*Snapshot, error) {
	containers, err := db.GetContainers()
	if err != nil {
		return nil, err
	}

	persisted := make([]PersistedContainer, 0, len(containers))
	for _, container := range containers {
		if container.Removed {
			continue
		}
		persisted = append(persisted, PersistedContainer{
			ID:      container.ID,
			ShortID: container.ShortID,
			Name:    container.Name,
			PodUID:  container.PodUID,
			Created: container.Created,
		})
	}

	s.generation++

	return &Snapshot{
		Version:    1,
		SavedAt:    time.Now().UTC(),
		Generation: fmt.Sprintf("%d", s.generation),
		Instance:   s.instance,
		Containers: persisted,
	}, nil
}

func (s *ConfigMapStore) Save(ctx context.Context, db *model.Database) error {
	snapshot, err := s.snapshot(db)
	if err != nil {
		return err
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	if len(data) > MaxStateSize {
		return fmt.Errorf("state snapshot is %d bytes, exceeds ConfigMap limit of %d bytes", len(data), MaxStateSize)
	}

	configMaps := s.cli.CoreV1().ConfigMaps(s.namespace)
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		existing, getErr := configMaps.Get(ctx, s.name, metav1.GetOptions{})
		if getErr == nil {
			if existing.BinaryData == nil {
				existing.BinaryData = map[string][]byte{}
			}
			existing.BinaryData[ConfigMapDataKey] = data
			_, err = configMaps.Update(ctx, existing, metav1.UpdateOptions{})
			return err
		}
		if !errors.IsNotFound(getErr) {
			return getErr
		}

		configMap := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:      s.name,
				Namespace: s.namespace,
			},
			BinaryData: map[string][]byte{ConfigMapDataKey: data},
		}
		_, err = configMaps.Create(ctx, configMap, metav1.CreateOptions{})
		if err != nil {
			if errors.IsAlreadyExists(err) {
				return err
			}
			return fmt.Errorf("create state ConfigMap %s/%s: %w", s.namespace, s.name, err)
		}
		return nil
	})
}

func (s *ConfigMapStore) Restore(ctx context.Context, db *model.Database) error {
	configMap, err := s.cli.CoreV1().ConfigMaps(s.namespace).Get(ctx, s.name, metav1.GetOptions{})
	if errors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}

	data, ok := configMap.BinaryData[ConfigMapDataKey]
	if !ok {
		data = []byte(configMap.Data[ConfigMapDataKey])
	}
	if len(data) == 0 {
		return fmt.Errorf("state ConfigMap %s/%s has no %s data", s.namespace, s.name, ConfigMapDataKey)
	}

	var snapshot Snapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return fmt.Errorf("decode state ConfigMap %s/%s: %w", s.namespace, s.name, err)
	}
	if snapshot.Version != 1 {
		return fmt.Errorf("unsupported state ConfigMap version %d", snapshot.Version)
	}
	if snapshot.Instance != "" && snapshot.Instance != s.instance {
		klog.V(3).Infof("restore state ConfigMap %s/%s from instance %q; current instance %q", s.namespace, s.name, snapshot.Instance, s.instance)
	}

	for _, persisted := range snapshot.Containers {
		container := &types.Container{
			ID: persisted.ID, ShortID: persisted.ShortID, Name: persisted.Name,
			Created: persisted.Created,
		}
		container.Removed = false
		container.Running = false
		container.Completed = false
		container.Failed = false
		container.Stopped = false
		container.Killed = false
		container.ExitCode = 0
		container.Run = 0
		container.PodUID = ""
		container.Finished = time.Time{}
		if err := db.SaveContainer(container); err != nil {
			klog.Errorf("restore container %q: %v", container.Name, err)
		}
	}
	return nil
}

func (s *ConfigMapStore) Reconcile(ctx context.Context, db *model.Database) error {
	pods, err := s.cli.CoreV1().Pods(s.namespace).List(ctx, metav1.ListOptions{LabelSelector: "kubedock=true"})
	if err != nil {
		return err
	}

	podUIDs := make(map[string]bool, len(pods.Items))
	podNames := make(map[string]string, len(pods.Items))
	for _, pod := range pods.Items {
		podUIDs[string(pod.UID)] = true
		podNames[pod.Name] = string(pod.UID)
	}

	containers, err := db.GetContainers()
	if err != nil {
		return err
	}
	for _, container := range containers {
		podUID := container.PodUID
		if podUID != "" && podUIDs[podUID] {
			continue
		}
		for podName, uid := range podNames {
			if podName == container.GetPodName() {
				container.PodUID = uid
				container.Running = true
				continue
			}
		}
		if container.PodUID == "" {
			container.Removed = true
			if err := db.DeleteContainer(container); err != nil {
				klog.Errorf("remove unowned restored container %q: %v", container.Name, err)
			}
		}
	}
	return nil
}

func (s *ConfigMapStore) Run(ctx context.Context, db *model.Database, interval time.Duration) {
	mutations := make(chan struct{}, 1)
	db.SetMutationCallback(func() {
		select {
		case mutations <- struct{}{}:
		default:
		}
	})

	if interval <= 0 {
		interval = DefaultStateInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	debounce := time.NewTimer(time.Hour)
	if !debounce.Stop() {
		<-debounce.C
	}
	defer debounce.Stop()

	debounceDelay := 250 * time.Millisecond
	for {
		select {
		case <-mutations:
			if !debounce.Stop() {
				select {
				case <-debounce.C:
				default:
				}
			}
			debounce.Reset(debounceDelay)
		case <-debounce.C:
			if err := s.Save(ctx, db); err != nil {
				klog.Errorf("persist state ConfigMap %s/%s: %v", s.namespace, s.name, err)
			}
		case <-ticker.C:
			if err := s.Save(ctx, db); err != nil {
				klog.Errorf("persist state ConfigMap %s/%s: %v", s.namespace, s.name, err)
			}
		case <-ctx.Done():
			db.SetMutationCallback(nil)
			if err := s.Save(context.Background(), db); err != nil {
				klog.Errorf("persist final state ConfigMap %s/%s: %v", s.namespace, s.name, err)
			}
			return
		}
	}
}
