package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRouterEnvironment(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(`{"model":{"router_provider":"one","router_model":"small"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LUNARVOW_ROUTER_PROVIDER", "backup")
	t.Setenv("LUNARVOW_ROUTER_MODEL", "fast")
	c, err := Load(p)
	if err != nil || c.Model.RouterProvider != "backup" || c.Model.RouterModel != "fast" {
		t.Fatal(err)
	}
}
func TestTelemetryConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"telemetry":{"otlp_endpoint":"http://collector:4318/my/path?tenant=one&api-version=3","otlp_headers":{"x-client":"bot"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil || c.Telemetry.OTLPProtocol != "http" || c.Telemetry.OTLPEndpoint != "http://collector:4318/my/path?tenant=one&api-version=3" || c.Telemetry.OTLPHeaders["x-client"] != "bot" {
		t.Fatal("JSON telemetry", err)
	}
	if err := os.WriteFile(path, []byte(`{"telemetry":{"otlp_headers":"x-client=bot,authorization=Bearer fixture=="}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if cfg, err := Load(path); err != nil || cfg.Telemetry.OTLPHeaders["authorization"] != "Bearer fixture==" {
		t.Fatal("JSON header string", err)
	}
	t.Setenv("LUNARVOW_OTEL_EXPORTER_OTLP_ENDPOINT", "https://collector:4317")
	t.Setenv("LUNARVOW_OTEL_EXPORTER_OTLP_PROTOCOL", "grpc")
	t.Setenv("LUNARVOW_OTEL_EXPORTER_OTLP_HEADERS", "authorization=Bearer fixture==, x-client = lunar")
	c, err = Load(path)
	if err != nil || c.Telemetry.OTLPProtocol != "grpc" || c.Telemetry.OTLPEndpoint != "https://collector:4317" || c.Telemetry.OTLPHeaders["authorization"] != "Bearer fixture==" || c.Telemetry.OTLPHeaders["x-client"] != "lunar" {
		t.Fatal("telemetry overrides", err)
	}
	for _, tc := range []struct{ key, value string }{
		{"ENDPOINT", "ftp://collector"}, {"ENDPOINT", "http://user:fixture@collector:4318"}, {"ENDPOINT", "http:///path"},
		{"PROTOCOL", "udp"}, {"HEADERS", "missing-value"}, {"HEADERS", "x=fixture\r\ny=other"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			t.Setenv("LUNARVOW_OTEL_EXPORTER_OTLP_"+tc.key, tc.value)
			if _, err := Load(path); err == nil || strings.Contains(err.Error(), "fixture") {
				t.Fatal("invalid or leaking config", err)
			}
		})
	}
	t.Setenv("LUNARVOW_OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("LUNARVOW_OTEL_EXPORTER_OTLP_HEADERS", "")
	t.Setenv("LUNARVOW_OTEL_EXPORTER_OTLP_PROTOCOL", "")
	c, err = Load(path)
	if err != nil || c.Telemetry.OTLPEndpoint != "" || len(c.Telemetry.OTLPHeaders) != 0 || c.Telemetry.OTLPProtocol != "http" {
		t.Fatal("local-only", err)
	}
}

func TestMemoryEndpointsAndIndependentIndexFlags(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.json")
	if err := os.WriteFile(path, []byte(`{"memory":{"embedding":{"url":"http://one-api:3000/v1/embeddings?api-version=2026-01","model":"embed"},"structured_index":{"raptor_enabled":true,"graph_enabled":false}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil || !cfg.Memory.StructuredIndex.Raptor || cfg.Memory.StructuredIndex.Graph || cfg.Memory.Embedding.Model != "embed" {
		t.Fatal("JSON memory configuration", err)
	}
	t.Setenv("LUNARVOW_MEMORY_RAPTOR_ENABLED", "false")
	t.Setenv("LUNARVOW_MEMORY_GRAPH_ENABLED", "true")
	cfg, err = Load(path)
	if err != nil || cfg.Memory.StructuredIndex.Raptor || !cfg.Memory.StructuredIndex.Graph {
		t.Fatal("independent environment overrides", err)
	}
	t.Setenv("LUNARVOW_MEMORY_RERANKER_URL", "https://example.org/v2/rerank")
	t.Setenv("LUNARVOW_MEMORY_RERANKER_MODEL", "")
	if _, err = Load(path); err == nil {
		t.Fatal("accepted incomplete reranker configuration")
	}
}

func TestLoadPrecedenceAndSecretFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, data string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	path := write("config.json", `{"database":{"host":"file-host","password_file":"db-secret"},"admin":{"password_file":"admin-secret"},"model":{"mode":"mock"}}`)
	write("db-secret", "local-db-password\r\n")
	write("admin-secret", "local-console-password\n")
	t.Setenv("LUNARVOW_DB_HOST", "env-host")

	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Database.Host != "env-host" || cfg.Database.Port != 5432 || cfg.Model.Mode != "mock" {
		t.Fatal("defaults, JSON and environment were not applied in order")
	}
	if s, err := cfg.DatabasePassword(); err != nil || s != "local-db-password" {
		t.Fatalf("database secret could not be resolved relative to config: %v", err)
	}
	if _, err := cfg.ServeSecrets(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LUNARVOW_DB_PASSWORD_FILE", "")
	cfg, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.DatabasePassword(); err == nil || !strings.Contains(err.Error(), "database.password_file") {
		t.Fatalf("missing database secret reference should name its setting: %v", err)
	}
}

func TestConfigDoesNotAcceptInlineSecrets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"model":{"api_key":"must-never-appear-in-errors"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || strings.Contains(err.Error(), "must-never-appear-in-errors") {
		t.Fatalf("expected safe config error, got %v", err)
	}
}

func TestEnvCredentialsAndDisabledGroups(t *testing.T) {
	t.Setenv("LUNARVOW_DB_PASSWORD", "db-$literal")
	t.Setenv("LUNARVOW_ADMIN_PASSWORD", "local-admin-password")
	t.Setenv("LUNARVOW_QQ_STATUS_URL", "")
	t.Setenv("LUNARVOW_QQ_WEBSOCKET_URL", "ws://napcat:3001/")
	t.Setenv("LUNARVOW_QQ_ACCOUNT_ID", "10001")
	t.Setenv("LUNARVOW_QQ_TOKEN", "local-qq-token")
	t.Setenv("LUNARVOW_QQ_DISABLED_GROUPS", "20001, 20002")
	t.Setenv("LUNARVOW_MODEL_MODE", "openai_compatible")
	t.Setenv("LUNARVOW_MODEL_MODELS_URL", "https://models.example.test/v1/models")
	t.Setenv("LUNARVOW_MODEL_ID", "test-model")
	t.Setenv("LUNARVOW_MODEL_API_KEY", "local-model-token")

	c, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	c.Database.PasswordFile = "unused-legacy-file"
	if password, err := c.DatabasePassword(); err != nil || password != "db-$literal" {
		t.Fatalf("direct DB password did not take precedence: %v", err)
	}
	s, err := c.ServeSecrets()
	if err != nil || s.AdminPassword != "local-admin-password" || s.QQToken != "local-qq-token" || s.ModelAPIKey != "local-model-token" {
		t.Fatalf("could not load direct service credentials: %v", err)
	}
	if strings.Join(c.QQ.DisabledGroups, ",") != "20001,20002" {
		t.Fatal("comma-separated group IDs were not loaded")
	}
	t.Setenv("LUNARVOW_DB_PASSWORD", "")
	if _, err := c.DatabasePassword(); err == nil || !strings.Contains(err.Error(), "LUNARVOW_DB_PASSWORD") {
		t.Fatalf("an explicitly empty credential should fail validation: %v", err)
	}
}

func TestQQConnectionValidation(t *testing.T) {
	dir := t.TempDir()
	admin := filepath.Join(dir, "admin")
	token := filepath.Join(dir, "token")
	if err := os.WriteFile(admin, []byte("local-admin-password"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(token, []byte("local-token\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	c.Admin.PasswordFile = admin
	c.QQ.TokenFile = token
	c.QQ.AccountID = "10001"
	for _, url := range []string{"ws://user:secret@localhost/", "https://localhost/", "ws://localhost/ws#fragment"} {
		c.QQ.WebSocketURL = url
		if _, err := c.ServeSecrets(); err == nil || strings.Contains(err.Error(), "secret@") {
			t.Fatal("unsafe WS config accepted or echoed")
		}
	}
	for _, endpoint := range []string{"ws://localhost:3001/ws", "ws://localhost:3001/onebot/v11/ws?access_token=test"} {
		c.QQ.WebSocketURL = endpoint
		if _, err := c.ServeSecrets(); err != nil {
			t.Fatal("valid path or query rejected", err)
		}
	}
	c.QQ.WebSocketURL = "ws://localhost:3001/"
	if secrets, err := c.ServeSecrets(); err != nil || secrets.QQToken != "local-token" {
		t.Fatal("valid WS-only config failed", err)
	}
	c.QQ.ReverseWS = true
	if _, err := c.ServeSecrets(); err == nil {
		t.Fatal("conflicting WebSocket modes accepted")
	}
	c.QQ.WebSocketURL = ""
	if secrets, err := c.ServeSecrets(); err != nil || secrets.QQToken != "local-token" {
		t.Fatal("reverse WebSocket rejected", err)
	}
	c.QQ.AccountID = ""
	if _, err := c.ServeSecrets(); err == nil {
		t.Fatal("WS without account accepted")
	}
}
