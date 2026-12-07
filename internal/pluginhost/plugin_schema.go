package pluginhost

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"sort"
	"time"

	"lunarvow/internal/store"
)

// Missing defaults are merged recursively; existing false/zero/empty values
// are user choices and survive a plugin's manifest refresh.
func MergePluginDefaults(schema map[string]store.PluginField, values map[string]any) map[string]any {
	result := map[string]any{}
	for k, v := range values {
		result[k] = v
	}
	for k, field := range schema {
		v, ok := result[k]
		if !ok {
			v = field.Default
			if v == nil {
				switch field.Type {
				case "bool":
					v = false
				case "int", "float":
					v = float64(0)
					if field.Min != nil {
						v = *field.Min
					}
				case "time":
					v = "00:00"
				case "select":
					v = ""
					if len(field.Options) > 0 {
						v = field.Options[0]
						if option, ok := v.(map[string]any); ok {
							v = option["value"]
						}
					}
				case "list":
					v = []any{}
				case "object":
					v = map[string]any{}
				default:
					v = ""
				}
			}
			// Copy defaults so later edits cannot mutate the schema.
			raw, _ := json.Marshal(v)
			_ = json.Unmarshal(raw, &v)
		}
		if field.Type == "object" && v != nil {
			if object, yes := v.(map[string]any); yes {
				v = MergePluginDefaults(field.Items, object)
			}
		}
		if field.Type == "list" && field.ItemType == "object" {
			if list, yes := v.([]any); yes {
				copied := make([]any, len(list))
				copy(copied, list)
				for i, item := range copied {
					if object, yes := item.(map[string]any); yes {
						copied[i] = MergePluginDefaults(field.Items, object)
					}
				}
				v = copied
			}
		}
		result[k] = v
	}
	return result
}

type FieldError struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}
type ConfigErrors []FieldError

func (e ConfigErrors) Error() string { return "配置校验失败" }
func ValidatePluginConfig(schema map[string]store.PluginField, values map[string]any) error {
	if e := ValidatePluginConfigAll(schema, values); len(e) > 0 {
		return store.InputError(fmt.Sprintf("配置项 %s：%s", e[0].Path, e[0].Message))
	}
	return nil
}
func ValidatePluginConfigAll(schema map[string]store.PluginField, values map[string]any) []FieldError {
	var out []FieldError
	var validate func(store.PluginField, any, string)
	var object func(map[string]store.PluginField, map[string]any, string)
	object = func(fields map[string]store.PluginField, vals map[string]any, prefix string) {
		keys := make([]string, 0, len(fields))
		for k := range fields {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			path := k
			if prefix != "" {
				path = prefix + "." + k
			}
			validate(fields[k], vals[k], path)
		}
	}
	validate = func(f store.PluginField, v any, path string) {
		bad := func() { out = append(out, FieldError{path, "类型或范围无效"}) }
		switch f.Type {
		case "string", "secret", "text":
			if _, ok := v.(string); !ok {
				bad()
			}
		case "time":
			x, ok := v.(string)
			t, e := time.Parse("15:04", x)
			if !ok || e != nil || t.Format("15:04") != x {
				bad()
			}
		case "int", "float":
			n, ok := v.(float64)
			if !ok || math.IsNaN(n) || math.IsInf(n, 0) || f.Type == "int" && math.Trunc(n) != n || f.Min != nil && n < *f.Min || f.Max != nil && n > *f.Max {
				bad()
			}
		case "bool":
			if _, ok := v.(bool); !ok {
				bad()
			}
		case "select":
			if f.Special == "select_provider" {
				if _, ok := v.(string); !ok {
					bad()
				}
				return
			}
			for _, x := range f.Options {
				if m, ok := x.(map[string]any); ok {
					x = m["value"]
				}
				if reflect.DeepEqual(v, x) {
					return
				}
			}
			bad()
		case "object":
			if m, ok := v.(map[string]any); ok {
				object(f.Items, m, path)
			} else {
				bad()
			}
		case "list":
			items, ok := v.([]any)
			if !ok {
				bad()
				return
			}
			typ := f.ItemType
			switch typ {
			case "object", "string", "text", "secret", "time", "int", "float", "bool":
			default:
				typ = "string"
			}
			for i, x := range items {
				itemPath := fmt.Sprintf("%s[%d]", path, i)
				validate(store.PluginField{Type: typ, Items: f.Items}, x, itemPath)
				if len(f.Options) > 0 {
					validate(store.PluginField{Type: "select", Options: f.Options}, x, itemPath)
				}
			}
		default:
			out = append(out, FieldError{path, "不支持的配置类型：" + f.Type})
		}
	}
	object(schema, values, "")
	return out
}
