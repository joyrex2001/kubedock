package common

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"

	"github.com/joyrex2001/kubedock/internal/backend"
	"github.com/joyrex2001/kubedock/internal/model"
	"github.com/joyrex2001/kubedock/internal/model/types"
)

func TestCheckExecUser(t *testing.T) {
	root := &backend.ContainerUser{UID: 0, GID: 0}
	app := &backend.ContainerUser{UID: 1000, GID: 2000}
	tests := []struct {
		user       string
		running    *backend.ContainerUser
		configured string
		ok         bool
	}{
		{user: "", ok: true},
		{user: "", running: app, ok: true},
		// the user the container runs as, as the kubelet reports it
		{user: "root", running: root, ok: true},
		{user: "0", running: root, ok: true},
		{user: "0:0", running: root, ok: true},
		{user: "root:root", running: root, ok: true},
		{user: "1000", running: app, ok: true},
		{user: "1000:2000", running: app, ok: true},
		// another user or group
		{user: "1001", running: root, ok: false},
		{user: "root", running: app, ok: false},
		{user: "1000:0", running: app, ok: false},
		// names other than root cannot be compared
		{user: "nobody", running: root, ok: false},
		{user: "1000:staff", running: app, ok: false},
		{user: "-1", running: root, ok: false},
		// the cluster does not report it: the uid kubedock set for the pod
		{user: "1000", configured: "1000", ok: true},
		{user: "root", configured: "0", ok: true},
		{user: "0", configured: "root", ok: true},
		{user: "1001", configured: "1000", ok: false},
		{user: "1000:1000", configured: "1000", ok: false},
		{user: "root", ok: false},
		{user: "1000", ok: false},
		// what the kubelet reports wins over the label
		{user: "1000", running: root, configured: "1000", ok: false},
	}
	for i, tst := range tests {
		err := checkExecUser(tst.user, tst.running, tst.configured)
		if tst.ok && err != nil {
			t.Errorf("failed test %d (%q) - unexpected error: %s", i, tst.user, err)
		}
		if !tst.ok && err == nil {
			t.Errorf("failed test %d (%q) - expected an error, but it was accepted", i, tst.user)
		}
	}
}

// userBackend reports the pod of a container as running, as the given user.
type userBackend struct {
	runningStatusBackend
	user *backend.ContainerUser
}

func (b *userBackend) GetContainerUser(*types.Container) (*backend.ContainerUser, error) {
	return b.user, nil
}

func TestContainerExecUserAndWorkingDir(t *testing.T) {
	db, err := model.New()
	if err != nil {
		t.Fatalf("unexpected error creating database: %s", err)
	}
	cr := &ContextRouter{
		DB:      db,
		Backend: &userBackend{user: &backend.ContainerUser{UID: 1000, GID: 1000}},
		Limiter: rate.NewLimiter(rate.Limit(10), 1),
	}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/containers/:id/exec", func(c *gin.Context) { ContainerExec(cr, c) })

	tainr := &types.Container{Name: "running", Running: true}
	if err := db.SaveContainer(tainr); err != nil {
		t.Fatalf("unexpected error saving container: %s", err)
	}

	tests := []struct {
		body string
		code int
	}{
		{body: `{"Cmd":["pwd"]}`, code: http.StatusCreated},
		{body: `{"Cmd":["pwd"],"WorkingDir":"/tmp"}`, code: http.StatusCreated},
		{body: `{"Cmd":["pwd"],"WorkingDir":"tmp"}`, code: http.StatusBadRequest},
		{body: `{"Cmd":["id"],"User":"1000"}`, code: http.StatusCreated},
		{body: `{"Cmd":["id"],"User":"1000:1000"}`, code: http.StatusCreated},
		{body: `{"Cmd":["id"],"User":"0"}`, code: http.StatusBadRequest},
		{body: `{"Cmd":["id"],"User":"nobody"}`, code: http.StatusBadRequest},
	}
	for _, tst := range tests {
		req := httptest.NewRequest(http.MethodPost, "/containers/"+tainr.ID+"/exec", strings.NewReader(tst.body))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != tst.code {
			t.Errorf("%s: expected %d, but got %d %s", tst.body, tst.code, w.Code, w.Body.String())
		}
	}

	// the working directory and the user are kept with the exec
	req := httptest.NewRequest(http.MethodPost, "/containers/"+tainr.ID+"/exec", strings.NewReader(`{"Cmd":["pwd"],"WorkingDir":"/tmp","User":"1000"}`))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, but got %d %s", w.Code, w.Body.String())
	}
	id := strings.Split(strings.Split(w.Body.String(), `"Id":"`)[1], `"`)[0]
	exec, err := db.GetExec(id)
	if err != nil {
		t.Fatalf("unexpected error reading the exec: %s", err)
	}
	if exec.WorkingDir != "/tmp" || exec.User != "1000" {
		t.Errorf("expected WorkingDir /tmp and User 1000, but got %q and %q", exec.WorkingDir, exec.User)
	}
}
