package backend

import (
	"fmt"
	"net"
	"reflect"
	"testing"

	"github.com/joyrex2001/kubedock/internal/model/types"
)

func TestToKubernetesValue(t *testing.T) {
	tests := []struct {
		in    string
		key   string
		value string
		name  string
	}{
		{in: "__-abc", key: "abc", value: "abc", name: "abc"},
		{in: "/a/b/c", key: "a/b/c", value: "abc", name: "abc"},
		{
			in:    "StrategicMars",
			key:   "StrategicMars",
			value: "StrategicMars",
			name:  "StrategicMars",
		},
		{
			in:    "2107007e-b7c8-df23-18fb-6a6f79726578",
			key:   "2107007e-b7c8-df23-18fb-6a6f79726578",
			value: "2107007e-b7c8-df23-18fb-6a6f79726578",
			name:  "2107007e-b7c8-df23-18fb-6a6f79726578",
		},
		{
			in:    "0123456789012345678901234567890123456789012345678901234567890123456789",
			key:   "012345678901234567890123456789012345678901234567890123456789012",
			value: "012345678901234567890123456789012345678901234567890123456789012",
			name:  "012345678901234567890123456789012345678901234567890123456789012",
		},
		{
			in:    "01234567890123456789012345678901234567890123456789012345678901.3456789",
			key:   "01234567890123456789012345678901234567890123456789012345678901",
			value: "01234567890123456789012345678901234567890123456789012345678901",
			name:  "01234567890123456789012345678901234567890123456789012345678901",
		},
		{
			in:    "StrategicMars-",
			key:   "StrategicMars",
			value: "StrategicMars",
			name:  "StrategicMars",
		},
		{
			in:    "StrategicMars/-",
			key:   "StrategicMars",
			value: "StrategicMars",
			name:  "StrategicMars",
		},
		{
			in:    "2107007e-b7c8-df23-18fb-6a6f79726578",
			key:   "2107007e-b7c8-df23-18fb-6a6f79726578",
			value: "2107007e-b7c8-df23-18fb-6a6f79726578",
			name:  "2107007e-b7c8-df23-18fb-6a6f79726578",
		},
		{
			in:    "app.kubernetes.io/name",
			key:   "app.kubernetes.io/name",
			value: "app.kubernetes.ioname",
			name:  "appkubernetesioname",
		},
		{
			in:    "",
			key:   "",
			value: "",
			name:  "undef",
		},
	}

	for i, tst := range tests {
		key := toKubernetesKey(tst.in)
		if key != tst.key {
			t.Errorf("failed test %d - expected key %s, but got %s", i, tst.key, key)
		}
		value := toKubernetesValue(tst.in)
		if value != tst.value {
			t.Errorf("failed test %d - expected value %s, but got %s", i, tst.value, value)
		}
		name := toKubernetesName(tst.in)
		if name != tst.name {
			t.Errorf("failed test %d - expected name %s, but got %s", i, tst.name, name)
		}
	}
}

func TestEscapeDollar(t *testing.T) {
	tests := []struct {
		in  string
		out string
	}{
		{in: "plain", out: "plain"},
		{in: "Pa$$word123", out: "Pa$$$$word123"},
		{in: "$(HOME)", out: "$$(HOME)"},
		{in: "$HOME", out: "$$HOME"},
		{in: "trailing$", out: "trailing$$"},
	}
	for i, tst := range tests {
		if res := escapeDollar(tst.in); res != tst.out {
			t.Errorf("failed test %d - expected %s, but got %s", i, tst.out, res)
		}
	}
}

func TestEscapeDollars(t *testing.T) {
	if res := escapeDollars(nil); res != nil {
		t.Errorf("expected nil to stay nil, but got %v", res)
	}
	in := []string{"sh", "-c", "echo $(date) $$"}
	res := escapeDollars(in)
	want := []string{"sh", "-c", "echo $$(date) $$$$"}
	if !reflect.DeepEqual(res, want) {
		t.Errorf("expected %v, but got %v", want, res)
	}
	if in[2] != "echo $(date) $$" {
		t.Errorf("the input was modified: %v", in)
	}
}

func TestMapContainerTCPPorts(t *testing.T) {
	tests := []struct {
		in  *types.Container
		out map[int]int
	}{
		{
			in: &types.Container{ExposedPorts: map[string]interface{}{
				"303/tcp": 0,
				"909/tcp": 0,
			},
			},
		},
	}
	kub := &instance{}
	for j := 0; j < 100; j++ {
		for i, tst := range tests {
			err := kub.MapContainerTCPPorts(tst.in)
			if err != nil {
				t.Errorf("failed test %d/%d - unexpected error: %s", i, j, err)
			}
			m := map[int]int{}
			for p := range tst.in.MappedPorts {
				if p < 1024 {
					t.Errorf("failed test %d/%d - invalid random port %d", i, j, p)
					break
				}
				if _, ok := m[p]; ok {
					t.Errorf("failed test %d/%d - tandom port collision, port %d already provided", i, j, p)
					break
				}
			}
		}
	}
}

func TestMapContainerTCPPortsSkipBoundPorts(t *testing.T) {
	kub := &instance{}
	c := &types.Container{
		ExposedPorts: map[string]interface{}{
			"303/tcp": 0,
			"80/tcp":  0,
		},
		HostPorts: map[int]int{
			-303: 303,
			8080: 80,
		},
	}
	if err := kub.MapContainerTCPPorts(c); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	n := len(c.MappedPorts)
	if n != 1 {
		t.Errorf("expected 1 mapped port, but got %d", n)
	}
	for src, dst := range c.MappedPorts {
		if src == 0 {
			t.Errorf("expected non-zero source port, but got %d", src)
		}
		if dst != 303 {
			t.Errorf("expected destination port 303, but got %d", dst)
		}
	}
}

func TestMapContainerTCPPortsIdempotency(t *testing.T) {
	// Test that calling MapContainerTCPPorts twice doesn't create duplicate mappings
	kub := &instance{}

	container := &types.Container{
		ExposedPorts: map[string]interface{}{
			"9042/tcp": 0,
			"7000/tcp": 0,
		},
		MappedPorts: map[int]int{}, // Start empty
	}

	// First call - should map ports
	if err := kub.MapContainerTCPPorts(container); err != nil {
		t.Fatalf("first call failed: %v", err)
	}

	firstMappings := make(map[int]int)
	for k, v := range container.MappedPorts {
		firstMappings[k] = v
	}

	if len(firstMappings) != 2 {
		t.Errorf("expected 2 mapped ports after first call, got %d", len(firstMappings))
	}

	// Second call - should be idempotent (no new mappings added)
	if err := kub.MapContainerTCPPorts(container); err != nil {
		t.Fatalf("second call failed: %v", err)
	}

	// Verify mappings didn't change
	if len(container.MappedPorts) != 2 {
		t.Errorf("expected 2 mapped ports after second call, got %d", len(container.MappedPorts))
	}

	// Verify exact same mappings (ports shouldn't have changed)
	for k, v := range firstMappings {
		if container.MappedPorts[k] != v {
			t.Errorf("port mapping changed: expected %d->%d, got %d->%d",
				k, v, k, container.MappedPorts[k])
		}
	}
}

func TestMapContainerTCPPortsHoldsListeners(t *testing.T) {
	kub := &instance{holdPorts: true}
	c := &types.Container{
		ExposedPorts: map[string]interface{}{
			"303/tcp": 0,
			"909/tcp": 0,
		},
	}
	if err := kub.MapContainerTCPPorts(c); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(c.MappedPorts) != 2 {
		t.Fatalf("expected 2 mapped ports, but got %d", len(c.MappedPorts))
	}
	for src := range c.MappedPorts {
		if l, err := net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", src)); err == nil {
			l.Close()
			t.Errorf("expected mapped port %d to be held, but it could be bound", src)
		}
	}

	kub.releaseListeners(c)

	for src := range c.MappedPorts {
		l, err := net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", src))
		if err != nil {
			t.Errorf("expected mapped port %d to be released, but got: %v", src, err)
			continue
		}
		l.Close()
	}
	if len(kub.listeners) != 0 {
		t.Errorf("expected no held listeners after release, but got %d", len(kub.listeners))
	}
}

func TestMapContainerTCPPortsTakeListener(t *testing.T) {
	kub := &instance{holdPorts: true}
	c := &types.Container{
		ExposedPorts: map[string]interface{}{
			"303/tcp": 0,
		},
	}
	if err := kub.MapContainerTCPPorts(c); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for src := range c.MappedPorts {
		l := kub.takeListener(src)
		if l == nil {
			t.Fatalf("expected a held listener for port %d", src)
		}
		if kub.takeListener(src) != nil {
			t.Errorf("expected listener for port %d to be taken only once", src)
		}
		l.Close()
	}
}

func TestMapContainerTCPPortsWithoutReverseProxy(t *testing.T) {
	kub := &instance{}
	c := &types.Container{
		ExposedPorts: map[string]interface{}{
			"303/tcp": 0,
		},
	}
	if err := kub.MapContainerTCPPorts(c); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for src := range c.MappedPorts {
		if kub.takeListener(src) != nil {
			t.Errorf("expected no held listener for port %d without reverse proxy", src)
		}
	}
}
