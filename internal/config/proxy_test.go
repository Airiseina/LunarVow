package config

import "testing"

func TestBraveProxyAndStickerVisionTimeoutConfig(t *testing.T) {
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Model.StickerVisionTimeoutSeconds != 90 || cfg.Search.BraveProxyURL != "" {
		t.Fatal(cfg.Model.StickerVisionTimeoutSeconds, cfg.Search.BraveProxyURL)
	}
	t.Setenv("LUNARVOW_MODEL_STICKER_VISION_TIMEOUT_SECONDS", "120")
	t.Setenv("LUNARVOW_SEARCH_BRAVE_PROXY_URL", "socks5h://127.0.0.1:7891")
	cfg, err = Load("")
	if err != nil || cfg.Model.StickerVisionTimeoutSeconds != 120 || cfg.Search.BraveProxyURL != "socks5h://127.0.0.1:7891" {
		t.Fatal(cfg.Model.StickerVisionTimeoutSeconds, cfg.Search.BraveProxyURL, err)
	}
	t.Setenv("LUNARVOW_SEARCH_BRAVE_PROXY_URL", "ftp://127.0.0.1:21")
	if _, err := Load(""); err == nil {
		t.Fatal("expected invalid proxy scheme error")
	}
	t.Setenv("LUNARVOW_SEARCH_BRAVE_PROXY_URL", "")
	t.Setenv("LUNARVOW_MODEL_STICKER_VISION_TIMEOUT_SECONDS", "10")
	if _, err := Load(""); err == nil {
		t.Fatal("expected out-of-range sticker vision timeout error")
	}
}
