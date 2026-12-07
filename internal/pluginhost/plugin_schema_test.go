package pluginhost

import (
	"encoding/json"
	"lunarvow/internal/store"
	"lunarvow/internal/trace"
	"strings"
	"testing"
	"unicode/utf8"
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

func TestPluginListOptionsValidateValuesAndIndexPaths(t *testing.T) {
	for _, tc := range []struct {
		name, itemType  string
		options, values []any
		wantPaths       []string
	}{
		{name: "scalar strings", itemType: "string", options: []any{"news", "games"}, values: []any{"games", "news"}},
		{name: "labeled options", itemType: "string", options: []any{map[string]any{"value": "rss", "label": "RSS"}, map[string]any{"value": "hot", "title": "热榜"}}, values: []any{"rss", "hot"}},
		{name: "numeric scalars and labels", itemType: "int", options: []any{0.0, map[string]any{"value": 2.0, "label": "两个"}}, values: []any{2.0, 0.0}},
		{name: "boolean false", itemType: "bool", options: []any{false, map[string]any{"value": true, "label": "开"}}, values: []any{false, true}},
		{name: "clear selection", itemType: "string", options: []any{"news"}, values: []any{}},
		{name: "scalar out of range", itemType: "string", options: []any{"news"}, values: []any{"news", "missing"}, wantPaths: []string{"choices[1]"}},
		{name: "label is not value", itemType: "string", options: []any{map[string]any{"value": "rss", "label": "RSS"}}, values: []any{"rss", "RSS"}, wantPaths: []string{"choices[1]"}},
		{name: "numeric out of range", itemType: "int", options: []any{0.0, 2.0}, values: []any{0.0, 3.0}, wantPaths: []string{"choices[1]"}},
		{name: "item type still checked", itemType: "int", options: []any{"2"}, values: []any{"2"}, wantPaths: []string{"choices[0]"}},
		{name: "missing options", itemType: "string", values: []any{"any", "values"}},
		{name: "empty options", itemType: "string", options: []any{}, values: []any{"any", "values"}},
		{name: "unrestricted type check remains", itemType: "bool", values: []any{false, "true"}, wantPaths: []string{"choices[1]"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			schema := map[string]store.PluginField{"choices": {Type: "list", ItemType: tc.itemType, Options: tc.options}}
			errors := ValidatePluginConfigAll(schema, map[string]any{"choices": tc.values})
			if len(errors) != len(tc.wantPaths) {
				t.Fatalf("errors %v, want paths %v", errors, tc.wantPaths)
			}
			for i, err := range errors {
				if err.Path != tc.wantPaths[i] {
					t.Fatal(errors, tc.wantPaths)
				}
			}
		})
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

func TestPluginConfigAllPathsAndExplicitNull(t *testing.T) {
	order := 1
	schema := map[string]store.PluginField{"count": {Type: "int", Default: 3.0}, "sources": {Type: "list", ItemType: "object", Items: map[string]store.PluginField{"url": {Type: "string"}}}, "summary": {Type: "object", Items: map[string]store.PluginField{"language": {Type: "text", Order: &order, Group: "基础"}}}, "fallback": {Type: "list", ItemType: "unknown"}}
	values := MergePluginDefaults(schema, map[string]any{"count": nil, "sources": []any{map[string]any{"url": false}}, "summary": map[string]any{"language": 2.0}, "fallback": []any{"ok"}})
	got := ValidatePluginConfigAll(schema, values)
	want := []string{"count", "sources[0].url", "summary.language"}
	if len(got) != len(want) {
		t.Fatal(got)
	}
	for i, e := range got {
		if e.Path != want[i] {
			t.Fatal(got)
		}
	}
	if values["count"] != nil {
		t.Fatal("explicit null was replaced")
	}
	for _, key := range []string{"summary", "sources"} {
		v := MergePluginDefaults(schema, map[string]any{key: nil})
		if v[key] != nil {
			t.Fatal("null replaced", key)
		}
	}
}

func TestPluginSchemaEmptyObjectListSerializesAsJSONArray(t *testing.T) {
	schema := map[string]store.PluginField{
		"custom_sources": {
			Type:     "list",
			ItemType: "object",
			Default:  []any{},
			Items: map[string]store.PluginField{
				"name":    {Type: "string"},
				"url":     {Type: "string"},
				"enabled": {Type: "bool", Default: true},
			},
		},
	}
	merged := MergePluginDefaults(schema, nil)
	raw, err := json.Marshal(merged)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"custom_sources":[]`) {
		t.Fatalf("expected empty JSON array, got %s", raw)
	}
	var roundTripped map[string]any
	if err := json.Unmarshal(raw, &roundTripped); err != nil {
		t.Fatal(err)
	}
	if errs := ValidatePluginConfigAll(schema, roundTripped); len(errs) != 0 {
		t.Fatalf("unexpected validation errors after JSON round-trip: %v", errs)
	}
}
func TestPluginLogsMaskBeforeRuneTruncation(t *testing.T) {
	trace.RegisterSecret("fixture-secret")
	lines := make([]string, 20)
	for i := range lines {
		lines[i] = strings.Repeat("星", 310) + " fixture-secret"
	}
	lines[19] = "Bearer fixture-bearer fixture-secret"
	got := cleanPluginLogs([]*[]string{&lines})
	if len(*got) != 15 || len([]rune((*got)[0])) != 300 || strings.Contains((*got)[14], "fixture-") {
		t.Fatal(got)
	}
	if cleanPluginLogs(nil) != nil || cleanPluginLogs([]*[]string{nil}) != nil {
		t.Fatal("nil overwrote logs")
	}
	empty := []string{}
	if v := cleanPluginLogs([]*[]string{&empty}); v == nil || len(*v) != 0 {
		t.Fatal(v)
	}
}

func TestLifeFeedTextTruncationAndControlCharacters(t *testing.T) {
	text := CleanFeedText(strings.Repeat("星", 6000)+"\x00", 16384)
	if len(text) > 16384 || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		t.Fatal("bad truncation")
	}
	v := cleanFeedMeta(map[string]any{"key": []any{"正文\x00\n保留"}}).(map[string]any)
	if got := v["key"].([]any)[0]; got != "正文\n保留" {
		t.Fatal(got)
	}
}
