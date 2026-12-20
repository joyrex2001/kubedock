package libpod

import (
	"context"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"

	"github.com/joyrex2001/kubedock/internal/model/types"
	"github.com/joyrex2001/kubedock/internal/server/routes/common"
)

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
