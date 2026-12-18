// Package config loads deployment settings and resolves secrets only where required.
package config

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"lunarvow/internal/fault"
	"lunarvow/internal/memory/retriever"
	"lunarvow/internal/redline"
	"lunarvow/internal/telemetry"
	"lunarvow/internal/worker/digest"
)

type Config struct {
	PluginRunnerURL   string   `json:"plugin_runner_url"`
	PluginCallbackURL string   `json:"plugin_callback_url"`
	HTTP              HTTP     `json:"http"`
	Admin             Admin    `json:"admin"`
	Database          Database `json:"database"`
	Surf              struct {
		RSSURLs []string `json:"rss_urls"`
	} `json:"surf"`
	QQ        QQ               `json:"qq"`
	Model     Model            `json:"model"`
	Storage   Storage          `json:"storage"`
	Search    Search           `json:"search"`
	Memory    Memory           `json:"memory"`
	RSI       RSI              `json:"rsi"`
	Log       Log              `json:"log"`
	Telemetry telemetry.Config `json:"telemetry"`
	Redline   redline.Terms    `json:"redline"`
	dir       string
}
type Search struct {
	BraveBaseURL    string `json:"brave_base_url"`
	BraveProxyURL   string `json:"brave_proxy_url"`
	OpenSERPURL     string `json:"openserp_url"`
	OpenSERPEngines string `json:"openserp_engines"`
}
type Storage struct {
	SeaweedFS struct {
		FilerURL  string `json:"filer_url"`
		Prefix    string `json:"prefix"`
		NapCatURL string `json:"napcat_url"`
	} `json:"seaweedfs"`
}

type Log struct {
	Level  string `json:"level"`
	Format string `json:"format"`
}
type RSI struct {
	CriticMaxTokens      int    `json:"critic_max_tokens"`
	CriticTimeoutSeconds int    `json:"critic_timeout_seconds"`
	Enabled              bool   `json:"enabled"`
	AutoApplyGlobal      bool   `json:"auto_apply_global"`
	ProactiveGate        bool   `json:"proactive_gate"`
	CriticProvider       string `json:"critic_provider"`
	CriticModel          string `json:"critic_model"`
}
type Memory struct {
	Embedding       retriever.Endpoint `json:"embedding"`
	Reranker        retriever.Endpoint `json:"reranker"`
	StructuredIndex struct {
		Raptor bool `json:"raptor_enabled"`
		Graph  bool `json:"graph_enabled"`
	} `json:"structured_index"`
}
type HTTP struct {
	Listen string `json:"listen"`
}
type Admin struct {
	Username     string `json:"username"`
	PasswordFile string `json:"password_file"`
}
type Database struct {
	Host           string `json:"host"`
	Port           int    `json:"port"`
	Name           string `json:"name"`
	User           string `json:"user"`
	PasswordFile   string `json:"password_file"`
	SSLMode        string `json:"sslmode"`
	MaxConnections int    `json:"max_connections"`
}
type QQ struct {
	WeatherCity           string   `json:"weather_city"`
	ReverseWS             bool     `json:"reverse_ws"`
	TrialGroup            string   `json:"trial_group"`
	ProactiveDM           bool     `json:"proactive_dm"`
	LegacyFollowups       bool     `json:"followups,omitempty"` // Accepted in old JSON without enabling proactive chat.
	SendMedia             bool     `json:"send_media"`
	VisionProvider        string   `json:"vision_provider"`
	VisionModel           string   `json:"vision_model"`
	AdminID               string   `json:"admin_id"`
	StatusURL             string   `json:"status_url"`
	TokenFile             string   `json:"token_file"`
	WebSocketURL          string   `json:"websocket_url"`
	AccountID             string   `json:"account_id"`
	DisabledGroups        []string `json:"disabled_groups"`
	RequestTimeoutSeconds int      `json:"request_timeout_seconds"`
}
type Model struct {
	RouterProvider                string  `json:"router_provider"`
	RouterModel                   string  `json:"router_model"`
	RoleConcurrency               int     `json:"role_concurrency"`
	ChatTemperature               float64 `json:"chat_temperature"`
	ChatPresencePenalty           float64 `json:"chat_presence_penalty"`
	ChatFrequencyPenalty          float64 `json:"chat_frequency_penalty"`
	Mode                          string  `json:"mode"`
	ModelsURL                     string  `json:"models_url"`
	BaseURL                       string  `json:"base_url"`
	ID                            string  `json:"id"`
	APIKeyFile                    string  `json:"api_key_file"`
	ChatMaxTokens                 int     `json:"chat_max_tokens"`
	MemoryExtractMaxTokens        int     `json:"memory_extract_max_tokens"`
	MemoryTransformMaxTokens      int     `json:"memory_transform_max_tokens"`
	MemoryTransformTimeoutSeconds int     `json:"memory_transform_timeout_seconds"`
	StickerVisionTimeoutSeconds   int     `json:"sticker_vision_timeout_seconds"`
	RouteMaxTokens                int     `json:"route_max_tokens"`
}

func invalid(detail string) error { return fault.New(fault.Config, detail) }

// Load applies defaults, then a JSON file, then explicitly supported environment variables.
func Load(path string) (Config, error) {
	c := Config{
		HTTP:     HTTP{Listen: "127.0.0.1:8080"},
		Admin:    Admin{Username: "admin"},
		Database: Database{Host: "127.0.0.1", Port: 5432, Name: "lunarvow", User: "lunarvow", SSLMode: "disable", MaxConnections: 16},
		Model: Model{Mode: "disabled", RoleConcurrency: 5, ChatTemperature: 0.9, ChatMaxTokens: 2048, MemoryExtractMaxTokens: 2048,
			MemoryTransformMaxTokens: 4096, MemoryTransformTimeoutSeconds: 45, StickerVisionTimeoutSeconds: 90, RouteMaxTokens: 1024},
		QQ:  QQ{RequestTimeoutSeconds: 10},
		Log: Log{Level: "info", Format: "text"},
	}
	if path != "" {
		f, err := os.Open(path)
		if err != nil {
			return c, invalid("cannot open configuration file (-config / LUNARVOW_CONFIG)")
		}
		defer f.Close()
		const maxConfig = 64 << 10
		data, err := io.ReadAll(io.LimitReader(f, maxConfig+1))
		if err != nil || len(data) > maxConfig {
			return c, invalid("cannot read configuration file (maximum 64 KiB)")
		}
		d := json.NewDecoder(strings.NewReader(string(data)))
		d.DisallowUnknownFields()
		if err := d.Decode(&c); err != nil {
			var mismatch *json.UnmarshalTypeError
			if errors.As(err, &mismatch) && mismatch.Field != "" {
				// A struct field path is controlled by this program, unlike the JSON values.
				return c, invalid("invalid configuration type for " + mismatch.Field)
			}
			return c, invalid("configuration must be a JSON object with supported fields and valid values")
		}
		if d.Decode(new(any)) != io.EOF || !strings.HasPrefix(strings.TrimSpace(string(data)), "{") {
			return c, invalid("configuration must contain exactly one JSON object")
		}
		c.dir = filepath.Dir(path)
	}
	for name, target := range map[string]*string{
		"PLUGIN_RUNNER_URL":            &c.PluginRunnerURL,
		"PLUGIN_CALLBACK_URL":          &c.PluginCallbackURL,
		"OTEL_EXPORTER_OTLP_ENDPOINT":  &c.Telemetry.OTLPEndpoint,
		"OTEL_EXPORTER_OTLP_PROTOCOL":  &c.Telemetry.OTLPProtocol,
		"STORAGE_SEAWEEDFS_FILER_URL":  &c.Storage.SeaweedFS.FilerURL,
		"SEARCH_BRAVE_BASE_URL":        &c.Search.BraveBaseURL,
		"SEARCH_BRAVE_PROXY_URL":       &c.Search.BraveProxyURL,
		"SEARCH_OPENSERP_URL":          &c.Search.OpenSERPURL,
		"SEARCH_OPENSERP_ENGINES":      &c.Search.OpenSERPEngines,
		"STORAGE_SEAWEEDFS_PREFIX":     &c.Storage.SeaweedFS.Prefix,
		"STORAGE_SEAWEEDFS_NAPCAT_URL": &c.Storage.SeaweedFS.NapCatURL,
		"LOG_LEVEL":                    &c.Log.Level, "LOG_FORMAT": &c.Log.Format,
		"HTTP_LISTEN":          &c.HTTP.Listen,
		"MEMORY_EMBEDDING_URL": &c.Memory.Embedding.URL, "MEMORY_EMBEDDING_MODEL": &c.Memory.Embedding.Model,
		"MEMORY_RERANKER_URL": &c.Memory.Reranker.URL, "MEMORY_RERANKER_MODEL": &c.Memory.Reranker.Model,
		"ADMIN_USERNAME": &c.Admin.Username, "ADMIN_PASSWORD_FILE": &c.Admin.PasswordFile,
		"DB_HOST": &c.Database.Host, "DB_NAME": &c.Database.Name, "DB_USER": &c.Database.User,
		"DB_PASSWORD_FILE": &c.Database.PasswordFile, "DB_SSLMODE": &c.Database.SSLMode,
		"QQ_STATUS_URL": &c.QQ.StatusURL, "QQ_TOKEN_FILE": &c.QQ.TokenFile,
		"QQ_WEBSOCKET_URL": &c.QQ.WebSocketURL, "QQ_ACCOUNT_ID": &c.QQ.AccountID, "QQ_ADMIN_ID": &c.QQ.AdminID,
		"QQ_WEATHER_CITY": &c.QQ.WeatherCity,
		"QQ_TRIAL_GROUP":  &c.QQ.TrialGroup,
		"QQ_VISION_MODEL": &c.QQ.VisionModel, "QQ_VISION_PROVIDER": &c.QQ.VisionProvider,
		"ROUTER_PROVIDER": &c.Model.RouterProvider, "ROUTER_MODEL": &c.Model.RouterModel,
		"RSI_CRITIC_PROVIDER": &c.RSI.CriticProvider, "RSI_CRITIC_MODEL": &c.RSI.CriticModel,
		"MODEL_MODE": &c.Model.Mode, "MODEL_MODELS_URL": &c.Model.ModelsURL, "MODEL_BASE_URL": &c.Model.BaseURL,
		"MODEL_ID": &c.Model.ID, "MODEL_API_KEY_FILE": &c.Model.APIKeyFile,
	} {
		if v, ok := os.LookupEnv("LUNARVOW_" + name); ok {
			*target = v
		}
	}
	for name, target := range map[string]*bool{"RSI_ENABLED": &c.RSI.Enabled, "RSI_AUTO_APPLY_GLOBAL": &c.RSI.AutoApplyGlobal, "RSI_PROACTIVE_GATE": &c.RSI.ProactiveGate, "MEMORY_RAPTOR_ENABLED": &c.Memory.StructuredIndex.Raptor, "MEMORY_GRAPH_ENABLED": &c.Memory.StructuredIndex.Graph, "QQ_REVERSE_WS": &c.QQ.ReverseWS, "QQ_PROACTIVE_DM": &c.QQ.ProactiveDM, "QQ_SEND_MEDIA": &c.QQ.SendMedia} {
		if v, ok := os.LookupEnv("LUNARVOW_" + name); ok && v != "" {
			enabled, err := strconv.ParseBool(v)
			if err != nil {
				return c, invalid("LUNARVOW_" + name + " must be true or false")
			}
			*target = enabled
		}
	}
	if c.QQ.TrialGroup != "" {
		id, err := strconv.ParseInt(c.QQ.TrialGroup, 10, 64)
		if err != nil || id <= 0 || strconv.FormatInt(id, 10) != c.QQ.TrialGroup {
			return c, invalid("LUNARVOW_QQ_TRIAL_GROUP must be one positive QQ group ID")
		}
	}
	for name, target := range map[string]*int{
		"DB_PORT": &c.Database.Port, "DB_MAX_CONNECTIONS": &c.Database.MaxConnections, "QQ_REQUEST_TIMEOUT_SECONDS": &c.QQ.RequestTimeoutSeconds,
		"MODEL_ROLE_CONCURRENCY": &c.Model.RoleConcurrency,
		"MODEL_CHAT_MAX_TOKENS":  &c.Model.ChatMaxTokens, "MODEL_MEMORY_EXTRACT_MAX_TOKENS": &c.Model.MemoryExtractMaxTokens,
		"MODEL_MEMORY_TRANSFORM_MAX_TOKENS": &c.Model.MemoryTransformMaxTokens, "MODEL_MEMORY_TRANSFORM_TIMEOUT_SECONDS": &c.Model.MemoryTransformTimeoutSeconds,
		"MODEL_STICKER_VISION_TIMEOUT_SECONDS": &c.Model.StickerVisionTimeoutSeconds,
		"MODEL_ROUTE_MAX_TOKENS":               &c.Model.RouteMaxTokens,
		"RSI_CRITIC_MAX_TOKENS":                &c.RSI.CriticMaxTokens, "RSI_CRITIC_TIMEOUT_SECONDS": &c.RSI.CriticTimeoutSeconds,
	} {
		if v, ok := os.LookupEnv("LUNARVOW_" + name); ok {
			i, err := strconv.Atoi(v)
			if err != nil {
				return c, invalid("LUNARVOW_" + name + " must be an integer")
			}
			*target = i
		}
	}
	for name, target := range map[string]*float64{"MODEL_CHAT_TEMPERATURE": &c.Model.ChatTemperature, "MODEL_CHAT_PRESENCE_PENALTY": &c.Model.ChatPresencePenalty, "MODEL_CHAT_FREQUENCY_PENALTY": &c.Model.ChatFrequencyPenalty} {
		if raw, ok := os.LookupEnv("LUNARVOW_" + name); ok {
			value, err := strconv.ParseFloat(raw, 64)
			if err != nil {
				return c, invalid("LUNARVOW_" + name + " must be a number")
			}
			*target = value
		}
	}
	for _, field := range []struct {
		name            string
		value, min, max float64
	}{
		{"chat_temperature", c.Model.ChatTemperature, 0, 2}, {"chat_presence_penalty", c.Model.ChatPresencePenalty, -2, 2}, {"chat_frequency_penalty", c.Model.ChatFrequencyPenalty, -2, 2},
	} {
		if math.IsNaN(field.value) || math.IsInf(field.value, 0) || field.value < field.min || field.value > field.max {
			return c, invalid("model." + field.name + " is outside its supported sampling range")
		}
	}
	for name, value := range map[string]int{
		"chat_max_tokens": c.Model.ChatMaxTokens, "memory_extract_max_tokens": c.Model.MemoryExtractMaxTokens,
		"memory_transform_max_tokens": c.Model.MemoryTransformMaxTokens, "route_max_tokens": c.Model.RouteMaxTokens,
	} {
		if value < 64 || value > 32768 {
			return c, invalid("model." + name + " must be between 64 and 32768")
		}
	}
	if c.Model.MemoryTransformTimeoutSeconds < 5 || c.Model.MemoryTransformTimeoutSeconds > 120 {
		return c, invalid("model.memory_transform_timeout_seconds must be between 5 and 120")
	}
	if c.Model.StickerVisionTimeoutSeconds < 30 || c.Model.StickerVisionTimeoutSeconds > 300 {
		return c, invalid("model.sticker_vision_timeout_seconds must be between 30 and 300")
	}
	for name, target := range map[string]*[]string{"MILD": &c.Redline.Mild, "SEVERE": &c.Redline.Severe} {
		if raw, ok := os.LookupEnv("LUNARVOW_REDLINE_" + name + "_TERMS"); ok {
			*target = nil
			for _, term := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == '，' || r == '\n' }) {
				if word := strings.TrimSpace(term); word != "" {
					*target = append(*target, word)
				}
			}
		}
	}
	if value, ok := os.LookupEnv("LUNARVOW_SURF_RSS_URLS"); ok {
		c.Surf.RSSURLs = nil
		for _, raw := range strings.Split(value, ",") {
			if v := strings.TrimSpace(raw); v != "" {
				c.Surf.RSSURLs = append(c.Surf.RSSURLs, v)
			}
		}
	}
	if value, ok := os.LookupEnv("LUNARVOW_QQ_DISABLED_GROUPS"); ok {
		c.QQ.DisabledGroups = nil
		if strings.TrimSpace(value) != "" {
			for _, id := range strings.Split(value, ",") {
				c.QQ.DisabledGroups = append(c.QQ.DisabledGroups, strings.TrimSpace(id))
			}
		}
	}
	for name, p := range map[string]retriever.Endpoint{"embedding": c.Memory.Embedding, "reranker": c.Memory.Reranker} {
		if (p.URL != "" || p.Model != "") && (!endpoint(p.URL) || strings.TrimSpace(p.Model) == "" || len(p.Model) > 128) {
			return c, invalid("memory." + name + " requires an HTTP(S) URL and model")
		}
	}
	if c.RSI.CriticMaxTokens < 0 || c.RSI.CriticTimeoutSeconds < 0 {
		return c, invalid("RSI critic budgets must be positive or zero for defaults")
	}
	if (c.Model.RouterProvider != "" && c.Model.RouterProvider != "disabled" && c.Model.RouterModel == "") || len(c.Model.RouterModel) > 128 {
		return c, invalid("invalid router model")
	}
	if (c.RSI.CriticProvider != "" && c.RSI.CriticProvider != "disabled" && c.RSI.CriticModel == "") || len(c.RSI.CriticModel) > 128 {
		return c, invalid("rsi.critic_model is required for a configured critic provider (maximum 128 bytes)")
	}
	for name, value := range map[string]string{"plugin_callback_url": c.PluginCallbackURL, "plugin_runner_url": c.PluginRunnerURL, "storage.seaweedfs.filer_url": c.Storage.SeaweedFS.FilerURL, "storage.seaweedfs.napcat_url": c.Storage.SeaweedFS.NapCatURL, "search.brave_base_url": c.Search.BraveBaseURL, "search.openserp_url": c.Search.OpenSERPURL} {
		if value != "" && !endpoint(value) {
			return c, invalid(name + " requires an HTTP(S) URL")
		}
	}
	if c.Search.BraveProxyURL != "" && !proxyEndpoint(c.Search.BraveProxyURL) {
		return c, invalid("search.brave_proxy_url requires an http(s) or socks5(h) proxy URL")
	}
	if value, ok := os.LookupEnv("LUNARVOW_OTEL_EXPORTER_OTLP_HEADERS"); ok {
		headers, err := telemetry.ParseHeaders(value)
		if err != nil {
			return c, invalid(err.Error())
		}
		c.Telemetry.OTLPHeaders = headers
	}
	c.Telemetry.OTLPProtocol = strings.ToLower(strings.TrimSpace(c.Telemetry.OTLPProtocol))
	if c.Telemetry.OTLPProtocol == "" {
		c.Telemetry.OTLPProtocol = "http"
	}
	if n, err := digest.Concurrency(c.Model.RoleConcurrency); err != nil {
		return c, invalid(err.Error())
	} else {
		c.Model.RoleConcurrency = n
	}
	if err := c.Telemetry.Validate(); err != nil {
		return c, invalid(err.Error())
	}
	c.Log.Level = strings.ToLower(strings.TrimSpace(c.Log.Level))
	c.Log.Format = strings.ToLower(strings.TrimSpace(c.Log.Format))
	if c.Log.Level != "debug" && c.Log.Level != "info" && c.Log.Level != "warn" && c.Log.Level != "error" {
		return c, invalid("log.level must be debug, info, warn or error")
	}
	if c.Log.Format != "text" && c.Log.Format != "json" {
		return c, invalid("log.format must be text or json")
	}
	return c, nil
}

func (c Config) DatabasePassword() (string, error) {
	switch {
	case strings.TrimSpace(c.Database.Host) == "":
		return "", invalid("database.host is required (LUNARVOW_DB_HOST)")
	case strings.TrimSpace(c.Database.Name) == "":
		return "", invalid("database.name is required (LUNARVOW_DB_NAME)")
	case strings.TrimSpace(c.Database.User) == "":
		return "", invalid("database.user is required (LUNARVOW_DB_USER)")
	case c.Database.Port < 1 || c.Database.Port > 65535:
		return "", invalid("database.port must be between 1 and 65535")
	case c.Database.MaxConnections < 1 || c.Database.MaxConnections > 64:
		return "", invalid("database.max_connections must be between 1 and 64")
	}
	switch c.Database.SSLMode {
	case "disable", "verify-full":
	default:
		return "", invalid("database.sslmode must be disable or verify-full")
	}
	return c.secret("LUNARVOW_DB_PASSWORD", c.Database.PasswordFile, "database.password_file (LUNARVOW_DB_PASSWORD_FILE)")
}

type ServiceSecrets struct {
	AdminPassword string
	QQToken       string
	ModelAPIKey   string
}

func (c Config) ServeSecrets() (s ServiceSecrets, err error) {
	_, port, err := net.SplitHostPort(c.HTTP.Listen)
	n, portErr := strconv.Atoi(port)
	if err != nil || portErr != nil || n < 1 || n > 65535 {
		return s, invalid("http.listen must be a host and numeric port (LUNARVOW_HTTP_LISTEN)")
	}
	if strings.TrimSpace(c.Admin.Username) == "" || strings.Contains(c.Admin.Username, ":") || strings.ContainsFunc(c.Admin.Username, unicode.IsControl) {
		return s, invalid("admin.username must be a nonempty name without ':' or control characters")
	}
	s.AdminPassword, err = c.secret("LUNARVOW_ADMIN_PASSWORD", c.Admin.PasswordFile, "admin.password_file (LUNARVOW_ADMIN_PASSWORD_FILE)")
	if err != nil {
		return s, err
	}
	if c.QQ.AdminID != "" && !qqID(c.QQ.AdminID) {
		return s, invalid("LUNARVOW_QQ_ADMIN_ID must be a positive numeric QQ account")
	}
	if c.QQ.WebSocketURL != "" {
		if c.QQ.ReverseWS {
			return s, invalid("choose either qq.reverse_ws or qq.websocket_url")
		}
		u, parseErr := url.Parse(c.QQ.WebSocketURL)
		if parseErr != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || (u.Scheme != "ws" && u.Scheme != "wss") {
			return s, invalid("qq.websocket_url must be a WS(S) URL without embedded credentials or fragment")
		}
	}
	if (c.QQ.WebSocketURL != "" || c.QQ.ReverseWS) && !qqID(c.QQ.AccountID) {
		return s, invalid("qq.account_id must be a positive numeric QQ account when WebSocket is enabled")
	}
	if c.QQ.RequestTimeoutSeconds < 1 || c.QQ.RequestTimeoutSeconds > 30 {
		return s, invalid("qq.request_timeout_seconds must be between 1 and 30")
	}
	if len(c.QQ.DisabledGroups) > 1024 {
		return s, invalid("qq.disabled_groups allows at most 1024 groups")
	}
	for _, group := range c.QQ.DisabledGroups {
		if !qqID(group) {
			return s, invalid("qq.disabled_groups must contain positive numeric group IDs")
		}
	}
	if c.QQ.StatusURL != "" || c.QQ.WebSocketURL != "" || c.QQ.ReverseWS {
		if !endpoint(c.QQ.StatusURL) {
			if c.QQ.StatusURL != "" {
				return s, invalid("qq.status_url must be an HTTP(S) URL without credentials, query, or fragment")
			}
		}
		s.QQToken, err = c.bearer("LUNARVOW_QQ_TOKEN", c.QQ.TokenFile, "qq.token_file (LUNARVOW_QQ_TOKEN_FILE)")
		if err != nil {
			return s, err
		}
	}
	switch c.Model.Mode {
	case "disabled", "mock":
	case "openai_compatible":
		if strings.TrimSpace(c.Model.ID) == "" {
			return s, invalid("model.id is required (LUNARVOW_MODEL_ID)")
		}
		s.ModelAPIKey, err = c.bearer("LUNARVOW_MODEL_API_KEY", c.Model.APIKeyFile, "model.api_key_file (LUNARVOW_MODEL_API_KEY_FILE)")
		if err != nil {
			return s, err
		}
	default:
		return s, invalid("model.mode must be disabled, mock, or openai_compatible")
	}
	return s, nil
}

func (m Model) GatewayURL() string {
	if m.BaseURL != "" {
		return m.BaseURL
	}
	u, err := url.Parse(m.ModelsURL)
	if err != nil {
		return ""
	}
	u.Path = strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/models")
	return u.String()
}

func qqID(s string) bool {
	n, err := strconv.ParseInt(s, 10, 64)
	return err == nil && n > 0 && strconv.FormatInt(n, 10) == s
}

func endpoint(value string) bool {
	u, err := url.Parse(value)
	return err == nil && u.Hostname() != "" && u.User == nil &&
		(u.Scheme == "https" || u.Scheme == "http")
}

func proxyEndpoint(value string) bool {
	if strings.ContainsFunc(value, unicode.IsControl) {
		return false
	}
	u, err := url.Parse(value)
	if err != nil || u.Hostname() == "" || u.Fragment != "" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
		return true
	}
	return false
}

func (c Config) bearer(env, path, field string) (string, error) {
	s, err := c.secret(env, path, field)
	if err == nil && strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r >= 127 }) {
		return "", invalid(env + " or " + field + " must contain a single ASCII token without spaces")
	}
	return s, err
}

func (c Config) secret(env, path, field string) (string, error) {
	if value, ok := os.LookupEnv(env); ok {
		return validateSecret(value, env)
	}
	if path == "" {
		return "", invalid(env + " or " + field + " is required")
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(c.dir, path)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", invalid("cannot open secret referenced by " + field)
	}
	defer f.Close()
	const maxSecret = 4096
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", invalid(field + " must refer to a regular file")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxSecret+1))
	if err != nil || len(b) > maxSecret {
		return "", invalid(field + " must contain at most 4096 bytes")
	}
	return validateSecret(strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r"), field)
}

func validateSecret(s, field string) (string, error) {
	if len(s) > 4096 || strings.TrimSpace(s) == "" || strings.ContainsFunc(s, unicode.IsControl) {
		return "", invalid(field + " must contain a nonempty single line")
	}
	return s, nil
}
