package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var budgetFields = []struct {
	field, env             string
	defaultValue, min, max int
	get                    func(Model) int
}{
	{"chat_max_tokens", "CHAT_MAX_TOKENS", 2048, 64, 32768, func(m Model) int { return m.ChatMaxTokens }},
	{"memory_extract_max_tokens", "MEMORY_EXTRACT_MAX_TOKENS", 2048, 64, 32768, func(m Model) int { return m.MemoryExtractMaxTokens }},
	{"memory_transform_max_tokens", "MEMORY_TRANSFORM_MAX_TOKENS", 4096, 64, 32768, func(m Model) int { return m.MemoryTransformMaxTokens }},
	{"memory_transform_timeout_seconds", "MEMORY_TRANSFORM_TIMEOUT_SECONDS", 45, 5, 120, func(m Model) int { return m.MemoryTransformTimeoutSeconds }},
	{"route_max_tokens", "ROUTE_MAX_TOKENS", 1024, 64, 32768, func(m Model) int { return m.RouteMaxTokens }},
}

func clearBudgetEnv(t *testing.T) {
	t.Helper()
	for _, f := range budgetFields {
		name := "LUNARVOW_MODEL_" + f.env
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
}

func TestModelBudgetDefaultsAndLegacyConfig(t *testing.T) {
	clearBudgetEnv(t)
	path := filepath.Join(t.TempDir(), "legacy.json")
	if err := os.WriteFile(path, []byte(`{"model":{"mode":"mock"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", path} {
		c, err := Load(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range budgetFields {
			if got := f.get(c.Model); got != f.defaultValue {
				t.Errorf("%s default = %d", f.field, got)
			}
		}
	}
}

func TestModelBudgetJSONEnvironmentAndRanges(t *testing.T) {
	for _, f := range budgetFields {
		t.Run(f.field, func(t *testing.T) {
			clearBudgetEnv(t)
			path := filepath.Join(t.TempDir(), "budget.json")
			write := func(value int) {
				t.Helper()
				if err := os.WriteFile(path, []byte(fmt.Sprintf(`{"model":{"%s":%d}}`, f.field, value)), 0600); err != nil {
					t.Fatal(err)
				}
			}
			for _, value := range []int{f.min, f.max} {
				write(value)
				c, err := Load(path)
				if err != nil || f.get(c.Model) != value {
					t.Fatalf("JSON boundary %d: %v", value, err)
				}
			}
			for _, value := range []int{0, f.min - 1, f.max + 1} {
				write(value)
				if _, err := Load(path); err == nil {
					t.Fatalf("accepted JSON boundary %d", value)
				}
			}
			write(f.min)
			name := "LUNARVOW_MODEL_" + f.env
			t.Setenv(name, fmt.Sprint(f.max))
			c, err := Load(path)
			if err != nil || f.get(c.Model) != f.max {
				t.Fatal("environment did not override JSON", err)
			}
			for _, value := range []string{"0", fmt.Sprint(f.min - 1), fmt.Sprint(f.max + 1), "invalid-budget-value"} {
				t.Setenv(name, value)
				if _, err := Load(path); err == nil || strings.Contains(err.Error(), "invalid-budget-value") {
					t.Fatal("invalid environment budget accepted or echoed", err)
				}
			}
		})
	}
}
