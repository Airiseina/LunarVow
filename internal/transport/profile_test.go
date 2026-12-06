package transport

import (
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProfileWriteEndpointRequiresGrantedCapability(t *testing.T) {
	for _, caps := range [][]string{nil, {"push_forward"}, {"life_feed"}} {
		r := gin.New()
		api := r.Group("/api/plugins/v1", func(c *gin.Context) { c.Set("granted_capabilities", caps) })
		registerProfilePluginAPI(api, nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", "/api/plugins/v1/profile-actions", strings.NewReader(`{"action":"set_self_longnick","params":{"longNick":"你好"}}`)))
		if w.Code != 403 {
			t.Fatal(caps, w.Code, w.Body.String())
		}
	}
}
