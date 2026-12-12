package common

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/joyrex2001/kubedock/internal/backend"
	"github.com/joyrex2001/kubedock/internal/model"
	"github.com/joyrex2001/kubedock/internal/model/types"
)

// noWatchBackend is a backend whose watch for the delete of the pod fails.
type noWatchBackend struct {
	backend.Backend
	started chan struct{}
}

func (b *noWatchBackend) WatchDeleteContainer(*types.Container) (chan struct{}, error) {
	return nil, fmt.Errorf("watch failed")
}

func (b *noWatchBackend) DeleteContainer(*types.Container) error {
	return nil
}

func (b *noWatchBackend) StartContainer(*types.Container) (backend.DeployState, error) {
	close(b.started)
	return backend.DeployRunning, nil
}

func TestContainerRestartWithoutWatch(t *testing.T) {
	db, err := model.New()
	if err != nil {
		t.Fatalf("unexpected error creating database: %s", err)
	}
	be := &noWatchBackend{started: make(chan struct{})}
	cr := &ContextRouter{DB: db, Backend: be}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/containers/:id/restart", func(c *gin.Context) { ContainerRestart(cr, c) })

	tainr := &types.Container{Name: "restart", Running: true}
	if err := db.SaveContainer(tainr); err != nil {
		t.Fatalf("unexpected error saving container: %s", err)
	}

	done := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/containers/"+tainr.ID+"/restart", nil))
		done <- w.Code
	}()
	select {
	case code := <-done:
		if code != http.StatusNoContent {
			t.Errorf("expected 204, but got %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("restart did not return when the watch for the pod delete failed")
	}
}
