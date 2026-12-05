package transport

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"

	"github.com/gin-gonic/gin"
	"lunarvow/internal/pluginhost"
	"lunarvow/internal/store"
)

func TestRequireCapUsesGrantNotDeclaration(t *testing.T) {
	for _, granted := range [][]string{nil, {"push_forward"}, {"life_feed"}} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set("granted_capabilities", granted)
		ok := requireCap(c, "life_feed")
		if ok != (len(granted) > 0 && granted[0] == "life_feed") {
			t.Fatal(granted)
		}
		if !ok && w.Code != 403 {
			t.Fatal(w.Code)
		}
	}
}
func TestPluginProtocolFixtures(t *testing.T) {
	for name, dest := range map[string]any{"manifest": &store.ExternalManifest{}, "sync": &pluginhost.PluginSync{}} {
		raw, e := os.ReadFile("../../sdk/external/testdata/protocol/" + name + ".json")
		if e != nil {
			t.Fatal(e)
		}
		if e = json.Unmarshal(raw, dest); e != nil {
			t.Fatal(e)
		}
		encoded, _ := json.Marshal(dest)
		var a, b map[string]any
		_ = json.Unmarshal(raw, &a)
		_ = json.Unmarshal(encoded, &b)
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("%s: %s", name, encoded)
		}
	}
	var feed store.LifeFeed
	raw, _ := os.ReadFile("../../sdk/external/testdata/protocol/life-feed.json")
	if e := json.Unmarshal(raw, &feed); e != nil || feed.Kind != "video" || len(feed.Images) != 1 {
		t.Fatal(feed, e)
	}
}
