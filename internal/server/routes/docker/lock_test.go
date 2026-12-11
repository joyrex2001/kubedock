package docker

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"

	"github.com/joyrex2001/kubedock/internal/backend"
	"github.com/joyrex2001/kubedock/internal/events"
	"github.com/joyrex2001/kubedock/internal/model"
	"github.com/joyrex2001/kubedock/internal/model/types"
	"github.com/joyrex2001/kubedock/internal/server/routes/common"
)

// slowStartBackend is a backend whose StartContainer waits until released,
// like a start that waits for its pod.
type slowStartBackend struct {
	backend.Backend
	entered chan struct{}
	release chan struct{}
	mu      sync.Mutex
	deletes int
}

func (b *slowStartBackend) StartContainer(*types.Container) (backend.DeployState, error) {
	close(b.entered)
	<-b.release
	return backend.DeployRunning, nil
}

func (b *slowStartBackend) DeleteContainer(*types.Container) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.deletes++
	return nil
}

func TestRemoveDuringStart(t *testing.T) {
	db, err := model.New()
	if err != nil {
		t.Fatalf("unexpected error creating database: %s", err)
	}
	be := &slowStartBackend{entered: make(chan struct{}), release: make(chan struct{})}
	cr := &common.ContextRouter{DB: db, Backend: be, Events: events.New(), Limiter: rate.NewLimiter(1, 3)}
	wrap := func(fn func(*common.ContextRouter, *gin.Context)) gin.HandlerFunc {
		return func(c *gin.Context) { fn(cr, c) }
	}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/containers/:id/start", wrap(common.ContainerStart))
	router.DELETE("/containers/:id", wrap(ContainerDelete))

	tainr := &types.Container{Name: "remove-during-start"}
	if err := db.SaveContainer(tainr); err != nil {
		t.Fatalf("unexpected error saving container: %s", err)
	}

	do := func(method, path string) int {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		return w.Code
	}
	var wg sync.WaitGroup
	var start, remove int
	wg.Add(1)
	go func() { defer wg.Done(); start = do(http.MethodPost, "/containers/"+tainr.ID+"/start") }()
	<-be.entered
	wg.Add(1)
	go func() { defer wg.Done(); remove = do(http.MethodDelete, "/containers/"+tainr.ID) }()
	time.Sleep(200 * time.Millisecond) // the remove reaches the container
	close(be.release)
	wg.Wait()

	if start != http.StatusNoContent || remove != http.StatusNoContent {
		t.Fatalf("expected 204 for start and remove, got %d and %d", start, remove)
	}
	if _, err := db.GetContainer(tainr.ID); err == nil {
		t.Errorf("container is back in the database after it was removed")
	}
	if be.deletes != 1 {
		t.Errorf("expected the pod to be deleted once, after the start, got %d deletes", be.deletes)
	}
}
