package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestChatSamplingConfiguration(t *testing.T) {
	c, err := Load("")
	if err != nil || c.Model.ChatTemperature != 0.9 || c.Model.ChatPresencePenalty != 0 || c.Model.ChatFrequencyPenalty != 0 {
		t.Fatal(c.Model, err)
	}
	path := filepath.Join(t.TempDir(), "sampling.json")
	if err := os.WriteFile(path, []byte(`{"model":{"chat_temperature":0,"chat_presence_penalty":-0.5,"chat_frequency_penalty":0.8}}`), 0600); err != nil {
		t.Fatal(err)
	}
	c, err = Load(path)
	if err != nil || c.Model.ChatTemperature != 0 || c.Model.ChatPresencePenalty != -0.5 || c.Model.ChatFrequencyPenalty != 0.8 {
		t.Fatal(c.Model, err)
	}
	t.Setenv("LUNARVOW_MODEL_CHAT_TEMPERATURE", "1.2")
	c, err = Load(path)
	if err != nil || c.Model.ChatTemperature != 1.2 {
		t.Fatal(c.Model, err)
	}
}

func TestChatSamplingRejectsUnsupportedValues(t *testing.T) {
	for _, v := range []struct{ key, value string }{
		{"TEMPERATURE", "-0.1"}, {"TEMPERATURE", "2.1"}, {"TEMPERATURE", "NaN"}, {"PRESENCE_PENALTY", "Inf"}, {"PRESENCE_PENALTY", "-2.1"}, {"FREQUENCY_PENALTY", "2.1"}, {"FREQUENCY_PENALTY", "oops"},
	} {
		t.Run(v.key+v.value, func(t *testing.T) {
			t.Setenv("LUNARVOW_MODEL_CHAT_"+v.key, v.value)
			if _, err := Load(""); err == nil {
				t.Fatal("invalid sampling accepted")
			}
		})
	}
}
