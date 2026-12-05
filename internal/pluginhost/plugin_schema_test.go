package pluginhost

import (
	"lunarvow/internal/store"
	"testing"
)

func TestPluginSchemaDefaultsPreserveExplicitChoices(t *testing.T) {
	schema := map[string]store.PluginField{"enabled": {Type: "bool", Default: true}, "topics": {Type: "list", ItemType: "string", Default: []any{"科技"}}, "clock": {Type: "time", Default: "21:00"}, "source": {Type: "object", Items: map[string]store.PluginField{"url": {Type: "string", Default: "http://news:4444?topic=ai"}}}}
	got := MergePluginDefaults(schema, map[string]any{"enabled": false, "topics": []any{}})
	if got["enabled"] != false || len(got["topics"].([]any)) != 0 || got["clock"] != "21:00" {
		t.Fatal(got)
	}
	if err := ValidatePluginConfig(schema, got); err != nil {
		t.Fatal(err)
	}
	got["clock"] = "25:90"
	if ValidatePluginConfig(schema, got) == nil {
		t.Fatal("bad time accepted")
	}
}
func TestPluginSchemaValidatesObjectsListsAndNumericBounds(t *testing.T) {
	min, max := 1.0, 8.0
	schema := map[string]store.PluginField{"count": {Type: "int", Min: &min, Max: &max}, "sources": {Type: "list", ItemType: "object", Items: map[string]store.PluginField{"url": {Type: "string"}, "key": {Type: "secret"}}}, "style": {Type: "select", Options: []any{"short", "full"}}}
	values := map[string]any{"count": 3.0, "sources": []any{map[string]any{"url": "http://rss:1200?a=1", "key": "fixture"}}, "style": "short"}
	if err := ValidatePluginConfig(schema, values); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []any{0.0, 9.0, 1.5, "3"} {
		values["count"] = bad
		if ValidatePluginConfig(schema, values) == nil {
			t.Fatal("invalid count", bad)
		}
	}
}
func TestPluginHTTPURLPreservesInternalHTTPAndQuery(t *testing.T) {
	got, err := pluginURL("http://plugin:8080/base?api-version=2", "config")
	if err != nil || got != "http://plugin:8080/base/config?api-version=2" {
		t.Fatal(got, err)
	}
	for _, u := range []string{"file:///secret", "https://user:pass@host"} {
		if _, err = pluginURL(u, "manifest"); err == nil {
			t.Fatal(u)
		}
	}
}

func TestPluginSchemaImplicitDefaultsAndScalarLists(t *testing.T) {
	minimum := 2.0
	schema := map[string]store.PluginField{"clock": {Type: "time"}, "count": {Type: "int", Min: &minimum}, "choice": {Type: "select", Options: []any{map[string]any{"label": "短", "value": "short"}}}, "values": {Type: "list", ItemType: "bool"}, "provider": {Type: "select", Special: "select_provider"}}
	values := MergePluginDefaults(schema, nil)
	values["values"] = []any{false, true}
	values["provider"] = "internal-proxy"
	if err := ValidatePluginConfig(schema, values); err != nil {
		t.Fatal(values, err)
	}
	values["values"] = []any{"true"}
	if ValidatePluginConfig(schema, values) == nil {
		t.Fatal("invalid scalar list")
	}
}
