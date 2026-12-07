package pluginhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"strings"

	"gopkg.in/yaml.v3"
	"lunarvow/internal/store"
)

// GitHub discovery accepts owner/repo and repository/tree/branch/subdir URLs.
// Multi-plugin repositories can publish a release plugins.json as this repository does.
func (s *StoreService) discoverGitHub(ctx context.Context, raw, id string) (StoreEntry, string, error) {
	name := raw
	if strings.Contains(raw, "://") {
		u, e := url.Parse(raw)
		if e != nil || u.Scheme != "https" || u.Host != "github.com" || u.User != nil || u.RawQuery != "" {
			return StoreEntry{}, "", store.InputError("请填写 GitHub 仓库地址或 owner/repo")
		}
		name = strings.Trim(u.Path, "/")
	}
	parts := strings.Split(name, "/")
	if len(parts) < 2 || !githubPart(parts[0]) || !githubPart(strings.TrimSuffix(parts[1], ".git")) {
		return StoreEntry{}, "", store.InputError("无效 GitHub 仓库")
	}
	repo := parts[0] + "/" + strings.TrimSuffix(parts[1], ".git")
	var meta struct {
		DefaultBranch string `json:"default_branch"`
	}
	b, e := s.fetch(ctx, "https://api.github.com/repos/"+repo)
	if e != nil {
		return StoreEntry{}, "", e
	}
	if json.Unmarshal(b, &meta) != nil || meta.DefaultBranch == "" {
		return StoreEntry{}, "", errors.New("GitHub 仓库信息无效")
	}
	branch, subdir := meta.DefaultBranch, ""
	if len(parts) > 2 {
		if len(parts) < 5 || parts[2] != "tree" {
			return StoreEntry{}, "", store.InputError("请使用仓库地址或 tree/branch/subdir 地址")
		}
		branch = parts[3]
		subdir = strings.Join(parts[4:], "/")
		for _, p := range parts[3:] {
			if p == ".." || p == "." || p == "" {
				return StoreEntry{}, "", store.InputError("无效仓库路径")
			}
		}
	}
	var release struct {
		TagName    string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
		Assets     []struct {
			Name   string `json:"name"`
			URL    string `json:"browser_download_url"`
			Size   int64  `json:"size"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	b, e = s.fetch(ctx, "https://api.github.com/repos/"+repo+"/releases/latest")
	if e != nil {
		return StoreEntry{}, "", e
	}
	if json.Unmarshal(b, &release) != nil || release.Draft || release.Prerelease {
		return StoreEntry{}, "", errors.New("仓库尚无正式 Release")
	}
	canonical := "https://github.com/" + repo
	if subdir != "" {
		canonical += "/tree/" + branch + "/" + subdir
	}
	source := "github:" + canonical
	descriptor := "https://raw.githubusercontent.com/" + repo + "/" + branch + "/"
	if subdir != "" {
		descriptor += subdir + "/"
	}
	descriptor += "plugin.yaml"
	b, descriptorErr := s.fetch(ctx, descriptor)
	var p StoreEntry
	if descriptorErr == nil {
		var d struct {
			SchemaVersion int `yaml:"schema_version"`
			StoreEntry    `yaml:",inline"`
		}
		decoder := yaml.NewDecoder(bytes.NewReader(b))
		if decoder.Decode(&d) != nil || d.SchemaVersion != 1 || decoder.Decode(new(any)) != io.EOF {
			return p, "", store.InputError("plugin.yaml 无效")
		}
		p = d.StoreEntry
		if id != "" && id != p.PluginID {
			return p, "", store.InputError("仓库插件 ID 不匹配")
		}
	} else {
		// The official monorepo has descriptors in subdirectories, and releases an aggregate index.
		for _, a := range release.Assets {
			if a.Name == "plugins.json" {
				indexRaw, e := s.fetch(ctx, a.URL)
				if e != nil {
					return p, "", e
				}
				idx, e := parseIndex(indexRaw)
				if e != nil {
					return p, "", e
				}
				if id == "" && len(idx.Plugins) == 1 {
					for key := range idx.Plugins {
						id = key
					}
				}
				var ok bool
				p, ok = idx.Plugins[id]
				if !ok {
					return p, "", store.InputError("此仓库包含多个插件，请同时指定 plugin_id")
				}
				return p, source, nil
			}
		}
		return p, "", descriptorErr
	}
	p.RepoURL = "https://github.com/" + repo
	// The latest release is authoritative for direct installs, even if main has advanced.
	version := strings.TrimPrefix(release.TagName, "v")
	if parseVersion(version) == nil {
		return p, "", store.InputError("Release 标签须为语义化版本")
	}
	p.Version = version
	p.Artifacts = map[string]StoreArtifact{}
	for _, a := range release.Assets {
		prefix := p.PluginID + "_" + version + "_"
		if !strings.HasPrefix(a.Name, prefix) || !strings.HasSuffix(a.Name, ".tar.gz") {
			continue
		}
		platform := strings.TrimSuffix(strings.TrimPrefix(a.Name, prefix), ".tar.gz")
		platform = strings.Replace(platform, "_", "/", 1)
		checksum := strings.TrimPrefix(a.Digest, "sha256:")
		if checksum == "" {
			for _, sum := range release.Assets {
				if sum.Name == a.Name+".sha256" {
					content, e := s.fetch(ctx, sum.URL)
					if e != nil {
						return p, "", e
					}
					fields := strings.Fields(string(content))
					if len(fields) > 0 {
						checksum = fields[0]
					}
					break
				}
			}
		}
		p.Artifacts[platform] = StoreArtifact{URL: a.URL, SHA256: checksum, Size: a.Size}
	}
	return p, source, nil
}
func githubPart(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}
