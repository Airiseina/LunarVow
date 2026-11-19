// Package config loads deployment settings and resolves secrets only where required.
package config

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"lunarvow/internal/fault"
)

type Config struct {
	HTTP     HTTP     `json:"http"`
	Admin    Admin    `json:"admin"`
	Database Database `json:"database"`
	QQ       QQ       `json:"qq"`
	Model    Model    `json:"model"`
	dir      string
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
	AdminID               string   `json:"admin_id"`
	StatusURL             string   `json:"status_url"`
	TokenFile             string   `json:"token_file"`
	WebSocketURL          string   `json:"websocket_url"`
	AccountID             string   `json:"account_id"`
	DisabledGroups        []string `json:"disabled_groups"`
	RequestTimeoutSeconds int      `json:"request_timeout_seconds"`
}
type Model struct {
	Mode       string `json:"mode"`
	ModelsURL  string `json:"models_url"`
	BaseURL    string `json:"base_url"`
	ID         string `json:"id"`
	APIKeyFile string `json:"api_key_file"`
}

func invalid(detail string) error { return fault.New(fault.Config, detail) }

// Load applies defaults, then a JSON file, then explicitly supported environment variables.
func Load(path string) (Config, error) {
	c := Config{
		HTTP:     HTTP{Listen: "127.0.0.1:8080"},
		Admin:    Admin{Username: "admin"},
		Database: Database{Host: "127.0.0.1", Port: 5432, Name: "lunarvow", User: "lunarvow", SSLMode: "disable", MaxConnections: 8},
		Model:    Model{Mode: "disabled"},
		QQ:       QQ{RequestTimeoutSeconds: 10},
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
		"HTTP_LISTEN":    &c.HTTP.Listen,
		"ADMIN_USERNAME": &c.Admin.Username, "ADMIN_PASSWORD_FILE": &c.Admin.PasswordFile,
		"DB_HOST": &c.Database.Host, "DB_NAME": &c.Database.Name, "DB_USER": &c.Database.User,
		"DB_PASSWORD_FILE": &c.Database.PasswordFile, "DB_SSLMODE": &c.Database.SSLMode,
		"QQ_STATUS_URL": &c.QQ.StatusURL, "QQ_TOKEN_FILE": &c.QQ.TokenFile,
		"QQ_WEBSOCKET_URL": &c.QQ.WebSocketURL, "QQ_ACCOUNT_ID": &c.QQ.AccountID, "QQ_ADMIN_ID": &c.QQ.AdminID,
		"MODEL_MODE": &c.Model.Mode, "MODEL_MODELS_URL": &c.Model.ModelsURL, "MODEL_BASE_URL": &c.Model.BaseURL,
		"MODEL_ID": &c.Model.ID, "MODEL_API_KEY_FILE": &c.Model.APIKeyFile,
	} {
		if v, ok := os.LookupEnv("LUNARVOW_" + name); ok {
			*target = v
		}
	}
	for name, target := range map[string]*int{"DB_PORT": &c.Database.Port, "DB_MAX_CONNECTIONS": &c.Database.MaxConnections, "QQ_REQUEST_TIMEOUT_SECONDS": &c.QQ.RequestTimeoutSeconds} {
		if v, ok := os.LookupEnv("LUNARVOW_" + name); ok {
			i, err := strconv.Atoi(v)
			if err != nil {
				return c, invalid("LUNARVOW_" + name + " must be an integer")
			}
			*target = i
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
	case c.Database.MaxConnections < 1 || c.Database.MaxConnections > 8:
		return "", invalid("database.max_connections must be between 1 and 8")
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
		u, parseErr := url.Parse(c.QQ.WebSocketURL)
		if parseErr != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(c.QQ.WebSocketURL, "#") || (u.Scheme != "ws" && u.Scheme != "wss") || (u.Path != "" && u.Path != "/") {
			return s, invalid("qq.websocket_url must be a WS(S) combined endpoint '/' without credentials, query, or fragment")
		}
		if !qqID(c.QQ.AccountID) {
			return s, invalid("qq.account_id must be a positive numeric QQ account when WebSocket is enabled")
		}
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
	if c.QQ.StatusURL != "" || c.QQ.WebSocketURL != "" {
		if !endpoint(c.QQ.StatusURL, false) {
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
	return strings.TrimSuffix(strings.TrimRight(m.ModelsURL, "/"), "/models")
}

func qqID(s string) bool {
	n, err := strconv.ParseInt(s, 10, 64)
	return err == nil && n > 0 && strconv.FormatInt(n, 10) == s
}

func endpoint(value string, httpsOnly bool) bool {
	u, err := url.Parse(value)
	return err == nil && u.Hostname() != "" && u.User == nil && u.RawQuery == "" &&
		!u.ForceQuery && !strings.Contains(value, "#") &&
		(u.Scheme == "https" || (!httpsOnly && u.Scheme == "http"))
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
