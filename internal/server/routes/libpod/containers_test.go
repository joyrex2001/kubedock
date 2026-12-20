package libpod

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"

	"github.com/joyrex2001/kubedock/internal/backend"
	"github.com/joyrex2001/kubedock/internal/model"
	"github.com/joyrex2001/kubedock/internal/model/types"
	"github.com/joyrex2001/kubedock/internal/server/routes/common"
)

// infoBackend is a backend that is never asked: the containers of the test
// have ended, so no status check runs.
type infoBackend struct {
	backend.Backend
}

// The inspect of a container that ended reports the code it ended with, as
// the docker flavour does and as the wait of this flavour already did: it used
// to answer 0 for every container, whatever its state.
func TestContainerInfoReportsTheExitCode(t *testing.T) {
	db, err := model.New()
	if err != nil {
		t.Fatalf("unexpected error creating database: %s", err)
	}
	t.Cleanup(func() {
		for _, id := range []string{"rc7x1", "rc7x2"} {
			if tainr, err := db.GetContainer(id); err == nil {
				if err := db.DeleteContainer(tainr); err != nil {
					t.Errorf("unexpected error deleting container: %s", err)
				}
			}
		}
	})

	tests := []struct {
		id   string
		code int
		want int
	}{
		{id: "rc7x1", code: 7, want: 7},
		{id: "rc7x2", code: 0, want: 0},
	}
	gin.SetMode(gin.TestMode)
	for _, tst := range tests {
		tainr := &types.Container{
			ID: tst.id, ShortID: tst.id[2:], Name: "info", Image: "alpine:3.20",
			Created: time.Now(), Running: false, Completed: true, ExitCode: tst.code,
		}
		if err := db.SaveContainer(tainr); err != nil {
			t.Fatalf("unexpected error saving container: %s", err)
		}
		cr := &common.ContextRouter{DB: db, Backend: &infoBackend{}}
		router := gin.New()
		router.GET("/libpod/containers/:id/json", func(c *gin.Context) { ContainerInfo(cr, c) })

		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/libpod/containers/"+tst.id+"/json", strings.NewReader("")))
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 inspecting %s, but got %d: %s", tst.id, w.Code, w.Body.String())
		}
		res := struct{ State struct{ ExitCode int } }{}
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatalf("unexpected error decoding the inspect of %s: %s", tst.id, err)
		}
		if res.State.ExitCode != tst.want {
			t.Errorf("expected the inspect of %s to report %d, but got %d", tst.id, tst.want, res.State.ExitCode)
		}
	}
}

// TestContainerListDoesNotPoll checks that a list of containers answers from
// the database alone. A list that checks every container with kubernetes waits
// for a turn of the poll cap for each of them, so a list of more containers
// than the burst takes seconds, and reports the state of the last check for
// the ones whose turn never came.
func TestContainerListDoesNotPoll(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cr, err := common.NewContextRouter(nil, common.Config{})
	if err != nil {
		t.Fatalf("new context router: %s", err)
	}
	cr.SetWatching(true)
	// one turn every hour, and its one token taken: a wait for a turn does
	// not come back before the test does
	cr.Limiter = rate.NewLimiter(rate.Every(time.Hour), 1)
	cr.Limiter.Allow()

	tainr := &types.Container{ID: "abc", Name: "test", Running: true}
	done := make(chan gin.H, 1)
	go func() {
		done <- getContainerInfo(context.Background(), cr, tainr, false)
	}()

	select {
	case res := <-done:
		if res["Id"] != "abc" {
			t.Errorf("expected the container in the list, got %v", res)
		}
	case <-time.After(5 * time.Second):
		t.Error("expected the list of containers to answer without polling kubernetes")
	}
}
