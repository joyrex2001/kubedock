package docker

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/joyrex2001/kubedock/internal/config"
	"github.com/joyrex2001/kubedock/internal/server/httputil"
	"github.com/joyrex2001/kubedock/internal/server/routes/common"
)

func TestReportedDockerAPIVersion(t *testing.T) {
	tests := []struct {
		configured string
		reported   string
	}{
		{configured: "", reported: config.DockerAPIVersion},
		{configured: config.DockerAPIVersion, reported: config.DockerAPIVersion},
		{configured: "1.41", reported: "1.41"},
		{configured: "1.25", reported: "1.25"},
	}
	for _, tst := range tests {
		cr := &common.ContextRouter{Config: common.Config{DockerAPIVersion: tst.configured}}
		gin.SetMode(gin.TestMode)
		router := gin.New()
		router.Use(httputil.VersionAliasMiddleware(router))
		router.GET("/version", func(c *gin.Context) { Version(cr, c) })
		router.GET("/_ping", func(c *gin.Context) { Ping(cr, c) })
		router.HEAD("/_ping", func(c *gin.Context) { Ping(cr, c) })

		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1.44/version", nil))
		res := struct {
			APIVersion    string `json:"ApiVersion"`
			MinAPIVersion string
		}{}
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatalf("%q: unexpected error decoding /version: %s", tst.configured, err)
		}
		if res.APIVersion != tst.reported || res.MinAPIVersion != config.DockerMinAPIVersion {
			t.Errorf("%q: expected ApiVersion %s, but got %s", tst.configured, tst.reported, w.Body.String())
		}

		for _, method := range []string{http.MethodGet, http.MethodHead} {
			w = httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(method, "/_ping", nil))
			if got := w.Header().Get("API-Version"); got != tst.reported {
				t.Errorf("%q: expected %s /_ping to report %s, but got %q", tst.configured, method, tst.reported, got)
			}
		}
	}
}
