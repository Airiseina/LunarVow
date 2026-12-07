package pluginhost

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"

	"lunarvow/internal/pluginrunner"
	"lunarvow/internal/store"
)

type RegistryRepository interface {
	ListRegistries(context.Context) ([]store.PluginRegistry, error)
	GetRegistry(context.Context, int64) (store.PluginRegistry, error)
	CreateRegistry(context.Context, store.PluginRegistry) (store.PluginRegistry, error)
	UpdateRegistry(context.Context, store.PluginRegistry) (store.PluginRegistry, error)
	DeleteRegistry(context.Context, int64) error
	SaveRegistryCache(context.Context, int64, json.RawMessage, string) error
}
type InstallRepository interface {
	PlatformRepository
	UpdatePluginInstallMeta(context.Context, string, string, *int64, bool, string) error
	UpdateEndpoint(context.Context, string, string, string, string, string) error
}
type StoreArtifact struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}
type StoreEntry struct {
	PluginID          string   `json:"plugin_id" yaml:"plugin_id"`
	Name              string   `json:"name" yaml:"name"`
	Author            string   `json:"author" yaml:"author"`
	Version           string   `json:"version" yaml:"version"`
	Description       string   `json:"description" yaml:"description"`
	Tags              []string `json:"tags" yaml:"tags"`
	RepoURL           string   `json:"repo_url" yaml:"repo_url"`
	MinProtocol       string   `json:"min_protocol" yaml:"min_protocol"`
	Runtime           string   `json:"runtime" yaml:"runtime"`
	DefaultMode       string   `json:"default_mode" yaml:"default_mode"`
	Capabilities      []string `json:"capabilities" yaml:"capabilities"`
	RecommendedGrants []string `json:"recommended_grants" yaml:"recommended_grants"`
	Resources         struct {
		MemoryMB                 int      `json:"memory_mb" yaml:"memory_mb"`
		RequiresExternalServices []string `json:"requires_external_services" yaml:"requires_external_services"`
	} `json:"resources" yaml:"resources"`
	Entrypoint  pluginrunner.Entrypoint  `json:"entrypoint" yaml:"entrypoint"`
	Artifacts   map[string]StoreArtifact `json:"artifacts" yaml:"-"`
	DockerImage string                   `json:"docker_image,omitempty" yaml:"docker_image"`
}
type StoreIndex struct {
	Meta struct {
		SchemaVersion int    `json:"schema_version"`
		Name          string `json:"name"`
	} `json:"$meta"`
	Plugins map[string]StoreEntry `json:"plugins"`
}

// Compare numeric components as strings so large valid semantic versions do not overflow.
var semver = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?$`)
var numeric = regexp.MustCompile(`^[0-9]+$`)

func parseVersion(v string) []string {
	p := semver.FindStringSubmatch(v)
	if p == nil {
		return nil
	}
	for _, s := range strings.Split(p[4], ".") {
		if numeric.MatchString(s) && len(s) > 1 && s[0] == '0' {
			return nil
		}
	}
	return p
}
func cmpNumeric(a, b string) int {
	if len(a) < len(b) {
		return -1
	}
	if len(a) > len(b) {
		return 1
	}
	return strings.Compare(a, b)
}
func compareVersion(a, b string) (int, error) {
	x, y := parseVersion(a), parseVersion(b)
	if x == nil || y == nil {
		return 0, store.InputError("版本必须是语义化版本，例如 1.2.3")
	}
	for i := 1; i <= 3; i++ {
		if c := cmpNumeric(x[i], y[i]); c != 0 {
			return c, nil
		}
	}
	if x[4] == y[4] {
		return 0, nil
	}
	if x[4] == "" {
		return 1, nil
	}
	if y[4] == "" {
		return -1, nil
	}
	xp, yp := strings.Split(x[4], "."), strings.Split(y[4], ".")
	for i := 0; i < min(len(xp), len(yp)); i++ {
		a, b := xp[i], yp[i]
		an, bn := numeric.MatchString(a), numeric.MatchString(b)
		c := strings.Compare(a, b)
		if an && bn {
			c = cmpNumeric(a, b)
		} else if an {
			c = -1
		} else if bn {
			c = 1
		}
		if a == b {
			continue
		}
		return c, nil
	}
	if len(xp) < len(yp) {
		return -1, nil
	}
	return 1, nil
}
func ValidateRegistry(r store.PluginRegistry) error {
	if strings.TrimSpace(r.Name) == "" || !pluginrunner.HTTPURL(r.IndexURL) || (r.DownloadProxy != "" && !pluginrunner.HTTPURL(r.DownloadProxy)) {
		return store.InputError("请填写源名称与无内嵌凭据的 HTTP(S) 地址")
	}
	return nil
}
