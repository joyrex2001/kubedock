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
	"k8s.io/klog"

	"github.com/joyrex2001/kubedock/internal/model"
	"github.com/joyrex2001/kubedock/internal/model/types"
)

const ConfigMapDataKey = "state.json"
const DefaultConfigMapName = "kubedock-state"
const DefaultStateInterval = 30 * time.Second
const MaxStateSize = 1024 * 1024

// PersistedContainer is the durable Docker-facing subset of Container state.
type PersistedContainer struct {
	ID             string            `json:"id"`
	ShortID        string            `json:"shortId"`
	Name           string            `json:"name"`
	Hostname       string            `json:"hostname"`
	Image          string            `json:"image"`
	Labels         map[string]string `json:"labels"`
	Entrypoint     []string          `json:"entrypoint"`
	Cmd            []string          `json:"cmd"`
	Env            []string          `json:"env"`
	WorkingDir     string            `json:"workingDir"`
	Binds          []string          `json:"binds"`
	Mounts         []types.Mount     `json:"mounts"`
	HostIP         string            `json:"hostIp"`
	ExposedPorts   map[string]any    `json:"exposedPorts"`
	HostPorts      map[int]int       `json:"hostPorts"`
	MappedPorts    map[int]int       `json:"mappedPorts"`
	Networks       map[string]any    `json:"networks"`
	NetworkAliases []string          `json:"networkAliases"`
	AutoRemove     bool              `json:"autoRemove"`
	Tty            bool              `json:"tty"`
	OpenStdin      bool              `json:"openStdin"`
	StdinOnce      bool              `json:"stdinOnce"`
	Created        time.Time         `json:"created"`
}

// Snapshot is the versioned Docker-facing state persisted in a ConfigMap.
type Snapshot struct {
	Version    int                  `json:"version"`
	SavedAt    time.Time            `json:"savedAt"`
	Containers []PersistedContainer `json:"containers"`
}

// ConfigMapStore persists Kubedock state to a namespace-local ConfigMap.
type ConfigMapStore struct {
	cli       kubernetes.Interface
	namespace string
	name      string
}

func NewConfigMapStore(cli kubernetes.Interface, namespace, name string) *ConfigMapStore {
	return &ConfigMapStore{cli: cli, namespace: namespace, name: name}
}

func (s *ConfigMapStore) snapshot(db *model.Database) (*Snapshot, error) {
	containers, err := db.GetContainers()
	if err != nil {
		return nil, err
	}

	persisted := make([]PersistedContainer, 0, len(containers))
	for _, container := range containers {
		persisted = append(persisted, PersistedContainer{
			ID: container.ID, ShortID: container.ShortID, Name: container.Name,
			Hostname: container.Hostname, Image: container.Image,
			Labels: container.Labels, Entrypoint: container.Entrypoint,
			Cmd: container.Cmd, Env: container.Env, WorkingDir: container.WorkingDir,
			Binds: container.Binds, Mounts: container.Mounts, HostIP: container.HostIP,
			ExposedPorts: container.ExposedPorts, HostPorts: container.HostPorts,
			MappedPorts: container.MappedPorts, Networks: container.Networks,
			NetworkAliases: container.NetworkAliases, AutoRemove: container.AutoRemove,
			Tty: container.Tty, OpenStdin: container.OpenStdin,
			StdinOnce: container.StdinOnce, Created: container.Created,
		})
	}

	return &Snapshot{
		Version:    1,
		SavedAt:    time.Now().UTC(),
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
	existing, getErr := configMaps.Get(ctx, s.name, metav1.GetOptions{})
	if getErr == nil {
		if existing.BinaryData == nil {
			existing.BinaryData = map[string][]byte{}
		}
		existing.BinaryData[ConfigMapDataKey] = data
		_, err = configMaps.Update(ctx, existing, metav1.UpdateOptions{})
		return err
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
		return fmt.Errorf("create state ConfigMap %s/%s: %w", s.namespace, s.name, err)
	}
	return nil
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

	for _, persisted := range snapshot.Containers {
		container := &types.Container{
			ID: persisted.ID, ShortID: persisted.ShortID, Name: persisted.Name,
			Hostname: persisted.Hostname, Image: persisted.Image,
			Labels: persisted.Labels, Entrypoint: persisted.Entrypoint,
			Cmd: persisted.Cmd, Env: persisted.Env, WorkingDir: persisted.WorkingDir,
			Binds: persisted.Binds, Mounts: persisted.Mounts, HostIP: persisted.HostIP,
			ExposedPorts: persisted.ExposedPorts, HostPorts: persisted.HostPorts,
			MappedPorts: persisted.MappedPorts, Networks: persisted.Networks,
			NetworkAliases: persisted.NetworkAliases, AutoRemove: persisted.AutoRemove,
			Tty: persisted.Tty, OpenStdin: persisted.OpenStdin,
			StdinOnce: persisted.StdinOnce, Created: persisted.Created,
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

func (s *ConfigMapStore) Run(ctx context.Context, db *model.Database, interval time.Duration) {
	if interval <= 0 {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if err := s.Save(ctx, db); err != nil {
				klog.Errorf("persist state ConfigMap %s/%s: %v", s.namespace, s.name, err)
			}
		case <-ctx.Done():
			if err := s.Save(context.Background(), db); err != nil {
				klog.Errorf("persist final state ConfigMap %s/%s: %v", s.namespace, s.name, err)
			}
			return
		}
	}
}
