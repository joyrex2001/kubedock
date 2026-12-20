package common

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"

	"github.com/joyrex2001/kubedock/internal/model"
	"github.com/joyrex2001/kubedock/internal/model/types"
)

func TestContainerExecNotRunning(t *testing.T) {
	db, err := model.New()
	if err != nil {
		t.Fatalf("unexpected error creating database: %s", err)
	}
	cr := &ContextRouter{DB: db, Backend: &runningStatusBackend{}, Limiter: rate.NewLimiter(rate.Limit(10), 1)}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/containers/:id/exec", func(c *gin.Context) { ContainerExec(cr, c) })

	tests := []struct {
		tainr *types.Container
		code  int
	}{
		{tainr: &types.Container{Name: "created"}, code: http.StatusConflict},
		{tainr: &types.Container{Name: "exited", Completed: true}, code: http.StatusConflict},
		{tainr: &types.Container{Name: "running", Running: true}, code: http.StatusCreated},
	}
	for _, tst := range tests {
		if err := db.SaveContainer(tst.tainr); err != nil {
			t.Fatalf("unexpected error saving container: %s", err)
		}
		req := httptest.NewRequest(http.MethodPost, "/containers/"+tst.tainr.ID+"/exec", strings.NewReader(`{"Cmd":["true"]}`))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != tst.code {
			t.Errorf("%s: expected %d, but got %d %s", tst.tainr.Name, tst.code, w.Code, w.Body.String())
		}
	}
}
