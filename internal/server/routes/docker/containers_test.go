package docker

import (
	"context"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/joyrex2001/kubedock/internal/model"
	"github.com/joyrex2001/kubedock/internal/model/types"
	"github.com/joyrex2001/kubedock/internal/server/routes/common"
)

func TestGetNetworkSettingsPorts(t *testing.T) {
	tests := []struct {
		tainr  *types.Container
		endp   EndpointConfig
		out    gin.H
		portfw bool
	}{
		{
			tainr: &types.Container{
				HostIP:      "",
				MappedPorts: map[int]int{303: 101},
			},
			out:    gin.H{},
			portfw: true,
		},
		{
			tainr: &types.Container{
				HostIP:      "127.0.0.1",
				MappedPorts: map[int]int{303: 101},
			},
			out:    gin.H{"101/tcp": []map[string]string{{"HostIp": "127.0.0.1", "HostPort": "303"}}},
			portfw: true,
		},
		{
			tainr: &types.Container{
				HostIP:    "127.0.0.1",
				HostPorts: map[int]int{303: 101},
			},
			out:    gin.H{"101/tcp": []map[string]string{{"HostIp": "127.0.0.1", "HostPort": "303"}}},
			portfw: true,
		},
		{
			tainr: &types.Container{
				HostIP:      "127.0.0.1",
				MappedPorts: map[int]int{303: 101},
				HostPorts:   map[int]int{303: 101},
			},
			out:    gin.H{"101/tcp": []map[string]string{{"HostIp": "127.0.0.1", "HostPort": "303"}}},
			portfw: true,
		},
		{
			tainr: &types.Container{
				HostIP:      "127.0.0.1",
				MappedPorts: map[int]int{-303: 303},
			},
			out:    gin.H{},
			portfw: true,
		},
		{
			tainr: &types.Container{
				HostIP:      "127.0.0.1",
				MappedPorts: map[int]int{303: 101},
				HostPorts:   map[int]int{202: 101},
			},
			out: gin.H{"101/tcp": []map[string]string{
				{"HostIp": "127.0.0.1", "HostPort": "202"},
				{"HostIp": "127.0.0.1", "HostPort": "303"},
			}},
			portfw: true,
		},
		{
			tainr: &types.Container{
				HostIP:      "127.0.0.1",
				MappedPorts: map[int]int{303: 101},
			},
			out: gin.H{"101/tcp": []map[string]string{
				{"HostIp": "127.0.0.1", "HostPort": "303"},
			}},
			portfw: false,
		},
	}
	for i, tst := range tests {
		cr := &common.ContextRouter{Config: common.Config{PortForward: tst.portfw}}
		res := getNetworkSettingsPorts(cr, tst.tainr)
		if !reflect.DeepEqual(res, tst.out) {
			t.Errorf("failed test %d - expected %s, but got %s", i, tst.out, res)
		}
	}
}

func TestGetConfigExposedPorts(t *testing.T) {
	tests := []struct {
		tainr  *types.Container
		endp   EndpointConfig
		out    gin.H
		portfw bool
	}{
		{
			tainr: &types.Container{
				HostIP:      "",
				MappedPorts: map[int]int{303: 101},
			},
			out:    gin.H{},
			portfw: true,
		},
		{
			tainr: &types.Container{
				HostIP:      "127.0.0.1",
				MappedPorts: map[int]int{303: 101},
			},
			out:    gin.H{"101/tcp": gin.H{}},
			portfw: true,
		},
		{
			tainr: &types.Container{
				HostIP:    "127.0.0.1",
				HostPorts: map[int]int{303: 101},
			},
			out:    gin.H{"101/tcp": gin.H{}},
			portfw: true,
		},
		{
			tainr: &types.Container{
				HostIP:      "127.0.0.1",
				MappedPorts: map[int]int{303: 101},
				HostPorts:   map[int]int{303: 101},
			},
			out:    gin.H{"101/tcp": gin.H{}},
			portfw: true,
		},
		{
			tainr: &types.Container{
				HostIP:      "127.0.0.1",
				MappedPorts: map[int]int{-303: 303},
			},
			out:    gin.H{},
			portfw: true,
		},
		{
			tainr: &types.Container{
				HostIP:      "127.0.0.1",
				MappedPorts: map[int]int{303: 101},
				HostPorts:   map[int]int{202: 101},
			},
			out:    gin.H{"101/tcp": gin.H{}},
			portfw: true,
		},
		{
			tainr: &types.Container{
				HostIP:      "127.0.0.1",
				MappedPorts: map[int]int{303: 101},
			},
			out:    gin.H{"101/tcp": gin.H{}},
			portfw: false,
		},
	}
	for i, tst := range tests {
		cr := &common.ContextRouter{Config: common.Config{PortForward: tst.portfw}}
		res := getConfigExposedPorts(cr, tst.tainr)
		if !reflect.DeepEqual(res, tst.out) {
			t.Errorf("failed test %d - expected %s, but got %s", i, tst.out, res)
		}
	}
}

func TestGetContainerPorts(t *testing.T) {
	tests := []struct {
		tainr *types.Container
		endp  EndpointConfig
		out   []map[string]interface{}
	}{
		{
			tainr: &types.Container{
				HostIP:      "",
				MappedPorts: map[int]int{303: 101},
			},
			out: []map[string]interface{}{},
		},
		{
			tainr: &types.Container{
				HostIP:      "127.0.0.1",
				MappedPorts: map[int]int{303: 101},
			},
			out: []map[string]interface{}{
				{"IP": "127.0.0.1", "PrivatePort": 101, "PublicPort": 303, "Type": "tcp"},
			},
		},
		{
			tainr: &types.Container{
				HostIP:    "127.0.0.1",
				HostPorts: map[int]int{303: 101},
			},
			out: []map[string]interface{}{
				{"IP": "127.0.0.1", "PrivatePort": 101, "PublicPort": 303, "Type": "tcp"},
			},
		},
		{
			tainr: &types.Container{
				HostIP:      "127.0.0.1",
				MappedPorts: map[int]int{303: 101},
				HostPorts:   map[int]int{303: 101},
			},
			out: []map[string]interface{}{
				{"IP": "127.0.0.1", "PrivatePort": 101, "PublicPort": 303, "Type": "tcp"},
			},
		},
		{
			tainr: &types.Container{
				HostIP:      "127.0.0.1",
				MappedPorts: map[int]int{-303: 303},
			},
			out: []map[string]interface{}{},
		},
		{
			tainr: &types.Container{
				HostIP:      "127.0.0.1",
				MappedPorts: map[int]int{303: 101},
				HostPorts:   map[int]int{202: 101},
			},
			out: []map[string]interface{}{
				{"IP": "127.0.0.1", "PrivatePort": 101, "PublicPort": 202, "Type": "tcp"},
				{"IP": "127.0.0.1", "PrivatePort": 101, "PublicPort": 303, "Type": "tcp"},
			},
		},
	}
	for i, tst := range tests {
		cr := &common.ContextRouter{Config: common.Config{PortForward: true}}
		res := getContainerPorts(cr, tst.tainr)
		if !reflect.DeepEqual(res, tst.out) {
			t.Errorf("failed test %d - expected %s, but got %s", i, tst.out, res)
		}
	}
}

func TestGetContainerNames(t *testing.T) {
	tests := []struct {
		tainr *types.Container
		out   []string
	}{
		{
			tainr: &types.Container{
				ID:             "12345678",
				ShortID:        "1234",
				Name:           "mrghost",
				NetworkAliases: []string{"mrghost", "metalgear"},
			},
			out: []string{"/mrghost", "/12345678", "/1234", "/metalgear"},
		},
	}
	for i, tst := range tests {
		res := getContainerNames(tst.tainr)
		if !reflect.DeepEqual(res, tst.out) {
			t.Errorf("failed test %d - expected %s, but got %s", i, tst.out, res)
		}
	}
}

func TestGetContainerCreateRequestLabelRequestMemory(t *testing.T) {
	tests := []struct {
		ignoreCtnrMem bool
		memoryAsLimit bool
		body          string
		expected      string
	}{
		{
			ignoreCtnrMem: false,
			body:          "{\"Name\": \"Foo\"}",
			expected:      "1Gi,2Gi",
		},
		{
			ignoreCtnrMem: false,
			body:          "{\"Name\": \"Foo\",\"HostConfig\":{\"Memory\": 1024}}",
			expected:      "1024",
		},
		{
			ignoreCtnrMem: true,
			body:          "{\"Name\": \"Foo\",\"HostConfig\":{\"Memory\": 1024}}",
			expected:      "1Gi,2Gi",
		},
		{
			// the memory of the container caps it as well as reserving it
			ignoreCtnrMem: false,
			memoryAsLimit: true,
			body:          "{\"Name\": \"Foo\",\"HostConfig\":{\"Memory\": 1024}}",
			expected:      "1024,1024",
		},
		{
			// without memory in the request, the configured request/limit
			// is used as it is
			ignoreCtnrMem: false,
			memoryAsLimit: true,
			body:          "{\"Name\": \"Foo\"}",
			expected:      "1Gi,2Gi",
		},
	}
	for i, tst := range tests {
		c := &gin.Context{
			Request: &http.Request{
				Body: io.NopCloser(strings.NewReader(tst.body)),
			},
		}
		cr := &common.ContextRouter{
			Config: common.Config{
				RequestMemory:         "1Gi,2Gi",
				IgnoreContainerMemory: tst.ignoreCtnrMem,
				MemoryAsLimit:         tst.memoryAsLimit,
			},
		}
		ccr, err := getContainerCreateRequest(c, cr)
		if err != nil {
			t.Errorf("failed test %d - error creating ContainerCreateRequerst: %s", i, err)
		}
		if ccr.Labels[types.LabelRequestMemory] != tst.expected {
			t.Errorf("failed test %d - expected %s, but got %s", i, tst.expected, ccr.Labels[types.LabelRequestMemory])
		}
	}
}

// this mostly checks that there are no mix ups between the labels
func TestGetContainerCreateRequestLabelRequestEphemeralStorage(t *testing.T) {
	tests := []struct {
		ignoreCtnrMem bool
		body          string
		expected      string
	}{
		{
			ignoreCtnrMem: false,
			body:          "{\"Name\": \"Foo\"}",
		},
		{
			ignoreCtnrMem: false,
			body:          "{\"Name\": \"Foo\",\"HostConfig\":{\"Memory\": 1024}}",
		},
		{
			ignoreCtnrMem: true,
			body:          "{\"Name\": \"Foo\",\"HostConfig\":{\"Memory\": 1024}}",
		},
	}
	for i, tst := range tests {
		c := &gin.Context{
			Request: &http.Request{
				Body: io.NopCloser(strings.NewReader(tst.body)),
			},
		}
		cr := &common.ContextRouter{
			Config: common.Config{
				RequestEphemeralStorage: "2Gi,3Gi",
				IgnoreContainerMemory:   tst.ignoreCtnrMem,
			},
		}
		ccr, err := getContainerCreateRequest(c, cr)
		if err != nil {
			t.Errorf("failed test %d - error creating ContainerCreateRequerst: %s", i, err)
		}
		if ccr.Labels[types.LabelRequestEphemeralStorage] != cr.Config.RequestEphemeralStorage {
			t.Errorf("failed test %d - expected %s, but got %s", i, tst.expected, ccr.Labels[types.LabelRequestEphemeralStorage])
		}
	}
}

func TestGetContainerCreateRequestStdin(t *testing.T) {
	tests := []struct {
		body      string
		openStdin bool
		stdinOnce bool
	}{
		{body: `{"Image": "alpine"}`},
		{body: `{"Image": "alpine", "OpenStdin": true}`, openStdin: true},
		{body: `{"Image": "alpine", "OpenStdin": true, "StdinOnce": true}`, openStdin: true, stdinOnce: true},
	}
	for i, tst := range tests {
		c := &gin.Context{
			Request: &http.Request{
				Body: io.NopCloser(strings.NewReader(tst.body)),
			},
		}
		ccr, err := getContainerCreateRequest(c, &common.ContextRouter{})
		if err != nil {
			t.Errorf("failed test %d - error creating ContainerCreateRequest: %s", i, err)
			continue
		}
		if ccr.OpenStdin != tst.openStdin || ccr.StdinOnce != tst.stdinOnce {
			t.Errorf("failed test %d - expected OpenStdin=%t StdinOnce=%t, but got OpenStdin=%t StdinOnce=%t", i, tst.openStdin, tst.stdinOnce, ccr.OpenStdin, ccr.StdinOnce)
		}
	}
}

func TestGetContainerInfoStdin(t *testing.T) {
	tests := []struct {
		openStdin bool
		stdinOnce bool
	}{
		{openStdin: false, stdinOnce: false},
		{openStdin: true, stdinOnce: false},
		{openStdin: true, stdinOnce: true},
	}
	db, err := model.New()
	if err != nil {
		t.Fatalf("unexpected error creating database: %s", err)
	}
	for i, tst := range tests {
		tainr := &types.Container{ID: "rc752", ShortID: "tb303", Name: "f1spirit", OpenStdin: tst.openStdin, StdinOnce: tst.stdinOnce}
		res := getContainerInfo(context.Background(), &common.ContextRouter{DB: db}, tainr, true)
		cfg, ok := res["Config"].(gin.H)
		if !ok {
			t.Fatalf("failed test %d - no Config in %v", i, res)
		}
		if cfg["OpenStdin"] != tst.openStdin || cfg["StdinOnce"] != tst.stdinOnce {
			t.Errorf("failed test %d - expected OpenStdin=%t StdinOnce=%t, but got OpenStdin=%v StdinOnce=%v", i, tst.openStdin, tst.stdinOnce, cfg["OpenStdin"], cfg["StdinOnce"])
		}
	}
}

func TestGetContainerCreateRequestWorkingDir(t *testing.T) {
	tests := []struct {
		body       string
		workingDir string
	}{
		{body: `{"Image": "alpine"}`},
		{body: `{"Image": "alpine", "WorkingDir": "/app"}`, workingDir: "/app"},
	}
	for i, tst := range tests {
		c := &gin.Context{
			Request: &http.Request{
				Body: io.NopCloser(strings.NewReader(tst.body)),
			},
		}
		ccr, err := getContainerCreateRequest(c, &common.ContextRouter{})
		if err != nil {
			t.Errorf("failed test %d - error creating ContainerCreateRequest: %s", i, err)
			continue
		}
		if ccr.WorkingDir != tst.workingDir {
			t.Errorf("failed test %d - expected WorkingDir=%q, but got %q", i, tst.workingDir, ccr.WorkingDir)
		}
	}
}

func TestGetContainerInfoWorkingDir(t *testing.T) {
	db, err := model.New()
	if err != nil {
		t.Fatalf("unexpected error creating database: %s", err)
	}
	for i, wd := range []string{"", "/app"} {
		tainr := &types.Container{ID: "rc752", ShortID: "tb303", Name: "f1spirit", WorkingDir: wd}
		res := getContainerInfo(context.Background(), &common.ContextRouter{DB: db}, tainr, true)
		cfg, ok := res["Config"].(gin.H)
		if !ok {
			t.Fatalf("failed test %d - no Config in %v", i, res)
		}
		if cfg["WorkingDir"] != wd {
			t.Errorf("failed test %d - expected WorkingDir=%q, but got %v", i, wd, cfg["WorkingDir"])
		}
	}
}

// A list spells the state of a container as docker does: the lifecycle word in
// State, and what happened to it in Status.
func TestGetContainerInfoListState(t *testing.T) {
	db, err := model.New()
	if err != nil {
		t.Fatalf("unexpected error creating database: %s", err)
	}
	now := time.Now()
	tests := []struct {
		tainr  *types.Container
		state  string
		prefix string
	}{
		{&types.Container{ID: "rc753", ShortID: "tb304", Name: "up", Running: true, Created: now.Add(-90 * time.Second)}, "running", "Up "},
		{&types.Container{ID: "rc754", ShortID: "tb305", Name: "gone", Completed: true, ExitCode: 7, Created: now.Add(-time.Hour), Finished: now.Add(-10 * time.Second)}, "exited", "Exited (7) "},
		{&types.Container{ID: "rc755", ShortID: "tb306", Name: "fresh", Created: now}, "created", "created"},
	}
	for i, tst := range tests {
		// the watch is on, so a list without detail does not poll the pod
		cr := &common.ContextRouter{DB: db}
		cr.SetWatching(true)
		res := getContainerInfo(context.Background(), cr, tst.tainr, false)
		if res["State"] != tst.state {
			t.Errorf("failed test %d - expected State %q, but got %v", i, tst.state, res["State"])
		}
		if s, ok := res["Status"].(string); !ok || !strings.HasPrefix(s, tst.prefix) {
			t.Errorf("failed test %d - expected Status %q..., but got %v", i, tst.prefix, res["Status"])
		}
	}
}
