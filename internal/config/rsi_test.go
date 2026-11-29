package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRSIDefaultsJSONAndEnvironment(t *testing.T) {
	c, err := Load("")
	if err != nil || c.RSI.Enabled || c.RSI.AutoApplyGlobal || c.RSI.ProactiveGate {
		t.Fatal(c.RSI, err)
	}
	p := filepath.Join(t.TempDir(), "config.json")
	if err = os.WriteFile(p, []byte(`{"rsi":{"enabled":true,"auto_apply_global":false,"proactive_gate":true,"critic_provider":"mock","critic_model":"judge"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LUNARVOW_RSI_ENABLED", "false")
	t.Setenv("LUNARVOW_RSI_AUTO_APPLY_GLOBAL", "true")
	c, err = Load(p)
	if err != nil || c.RSI.Enabled || !c.RSI.AutoApplyGlobal || !c.RSI.ProactiveGate || c.RSI.CriticModel != "judge" {
		t.Fatal(c.RSI, err)
	}
	t.Setenv("LUNARVOW_RSI_PROACTIVE_GATE", "invalid")
	if _, err = Load(p); err == nil {
		t.Fatal("invalid boolean accepted")
	}
	t.Setenv("LUNARVOW_RSI_PROACTIVE_GATE", "false")
	if err = os.WriteFile(p, []byte(`{"rsi":{"unknown":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = Load(p); err == nil {
		t.Fatal("unknown field accepted")
	}
}
