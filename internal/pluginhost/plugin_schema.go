package pluginhost

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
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
		if field.Type == "object" {
			object, _ := v.(map[string]any)
			v = MergePluginDefaults(field.Items, object)
		}
		if field.Type == "list" && field.ItemType == "object" {
			if list, yes := v.([]any); yes {
				copy := append([]any(nil), list...)
				for i, item := range copy {
					object, _ := item.(map[string]any)
					copy[i] = MergePluginDefaults(field.Items, object)
				}
				v = copy
			}
		}
		result[k] = v
	}
	return result
}
func ValidatePluginConfig(schema map[string]store.PluginField, values map[string]any) error {
	for key, field := range schema {
		value, ok := values[key]
		if !ok {
			return store.InputError("缺少配置项：" + key)
		}
		invalid := func() error { return store.InputError(fmt.Sprintf("配置项 %s 的类型或范围无效", key)) }
		switch field.Type {
		case "string", "secret":
			if _, ok := value.(string); !ok {
				return invalid()
			}
		case "time":
			v, ok := value.(string)
			if !ok {
				return invalid()
			}
			parsed, err := time.Parse("15:04", v)
			if err != nil || parsed.Format("15:04") != v {
				return invalid()
			}
		case "int", "float":
			n, ok := value.(float64)
			if !ok || math.IsNaN(n) || math.IsInf(n, 0) || field.Type == "int" && math.Trunc(n) != n {
				return invalid()
			}
			if field.Min != nil && n < *field.Min || field.Max != nil && n > *field.Max {
				return invalid()
			}
		case "bool":
			if _, ok := value.(bool); !ok {
				return invalid()
			}
		case "select":
			if field.Special == "select_provider" {
				if _, ok := value.(string); !ok {
					return invalid()
				}
				continue
			}
			matched := false
			for _, option := range field.Options {
				if object, ok := option.(map[string]any); ok {
					option = object["value"]
				}
				matched = matched || reflect.DeepEqual(value, option)
			}
			if !matched {
				return invalid()
			}
		case "list":
			items, ok := value.([]any)
			if !ok {
				return invalid()
			}
			for _, item := range items {
				if field.ItemType == "object" {
					object, ok := item.(map[string]any)
					if !ok {
						return invalid()
					}
					if err := ValidatePluginConfig(field.Items, object); err != nil {
						return err
					}
				} else {
					itemType := field.ItemType
					if itemType == "" {
						itemType = "string"
					}
					if err := ValidatePluginConfig(map[string]store.PluginField{key: {Type: itemType}}, map[string]any{key: item}); err != nil {
						return err
					}
				}
			}
		case "object":
			object, ok := value.(map[string]any)
			if !ok {
				return invalid()
			}
			if err := ValidatePluginConfig(field.Items, object); err != nil {
				return err
			}
		default:
			return store.InputError("不支持的配置类型：" + field.Type)
		}
	}
	return nil
}
