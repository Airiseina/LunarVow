package pluginhost

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"lunarvow/internal/pluginrunner"
	"lunarvow/internal/store"
	"lunarvow/internal/trace"
)

type StoreService struct {
	Registries RegistryRepository
	External   *ExternalService
	Runner     *RunnerClient
	HTTPClient *http.Client
	BuiltinIDs func(context.Context) ([]string, error)
	mu         sync.Mutex
	stages     map[string]installStage
	operations sync.Map
}
type PrepareInstall struct {
	RegistryID int64  `json:"registry_id"`
	PluginID   string `json:"plugin_id"`
	RepoURL    string `json:"repo_url"`
}
type InstallPreview struct {
	StageToken          string     `json:"stage_token"`
	ExpiresAt           time.Time  `json:"expires_at"`
	Entry               StoreEntry `json:"entry"`
	AddedCapabilities   []string   `json:"added_capabilities"`
	RemovedCapabilities []string   `json:"removed_capabilities"`
	GrantedCapabilities []string   `json:"granted_capabilities"`
	RecommendedGrants   []string   `json:"recommended_grants"`
}
type installStage struct {
	Entry         StoreEntry
	RegistryID    *int64
	Source, Proxy string
	Expires       time.Time
}
type ConfirmInstall struct {
	StageToken          string   `json:"stage_token"`
	GrantedCapabilities []string `json:"granted_capabilities"`
	BotURL              string   `json:"-"`
	Actor               string   `json:"-"`
}
type StoreInstallResult struct {
	PluginID    string                   `json:"plugin_id"`
	Runtime     string                   `json:"runtime"`
	EndpointURL string                   `json:"endpoint_url,omitempty"`
	PluginToken string                   `json:"plugin_token,omitempty"`
	BearerToken string                   `json:"bearer_token,omitempty"`
	Downloads   map[string]StoreArtifact `json:"downloads,omitempty"`
	Commands    map[string]string        `json:"commands,omitempty"`
	Compose     string                   `json:"docker_compose_override,omitempty"`
	Warning     string                   `json:"warning,omitempty"`
}

func (s *StoreService) installRepo(ctx context.Context) (InstallRepository, error) {
	p, e := s.External.Platform(ctx)
	if e != nil {
		return nil, e
	}
	r, ok := p.(InstallRepository)
	if !ok {
		return nil, errors.New("插件商店存储不可用")
	}
	return r, nil
}
func (s *StoreService) fetch(ctx context.Context, endpoint string) ([]byte, error) {
	if !pluginrunner.HTTPURL(endpoint) {
		return nil, store.InputError("无效的 HTTP(S) 下载地址")
	}
	work, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, e := http.NewRequestWithContext(work, "GET", endpoint, nil)
	if e != nil {
		return nil, store.InputError("无效下载地址")
	}
	req.Header.Set("Accept", "application/json")
	client := s.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	// Release assets redirect to GitHub's asset CDN. No credentials are attached
	// to catalog fetches, so use the standard bounded redirect behavior.
	copyClient := *client
	copyClient.CheckRedirect = nil
	client = &copyClient
	res, e := client.Do(req)
	if e != nil {
		return nil, errors.New("无法读取插件源")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("插件源返回 HTTP %d", res.StatusCode)
	}
	raw, e := io.ReadAll(io.LimitReader(res.Body, (2<<20)+1))
	if e != nil || len(raw) > 2<<20 {
		return nil, errors.New("插件源读取失败或超过 2 MiB")
	}
	return raw, nil
}
func validateEntry(id string, p StoreEntry) error {
	if id != p.PluginID || !ValidPluginID(id) || strings.TrimSpace(p.Name) == "" || parseVersion(p.Version) == nil {
		return store.InputError("商店插件 ID、名称或语义化版本无效")
	}
	if e := ValidateCapabilities(p.Capabilities); e != nil {
		return e
	}
	if e := ValidateCapabilities(p.RecommendedGrants); e != nil {
		return e
	}
	for _, c := range p.RecommendedGrants {
		if !slices.Contains(p.Capabilities, c) {
			return store.InputError("推荐授权未包含在插件声明中")
		}
	}
	if p.Runtime != "managed_binary" && p.Runtime != "local_pull" && p.Runtime != "docker_compose" {
		return store.InputError("未知插件运行方式")
	}
	if p.Runtime != "docker_compose" {
		binary := p.Entrypoint.Binary
		if binary == "" || strings.HasPrefix(binary, "/") || strings.ContainsAny(binary, `\:`) {
			return store.InputError("插件入口必须为版本目录内的相对路径")
		}
		for _, part := range strings.Split(binary, "/") {
			if part == ".." {
				return store.InputError("插件入口不能跨出版本目录")
			}
		}
	}
	for _, a := range p.Artifacts {
		hash, err := hex.DecodeString(a.SHA256)
		if !pluginrunner.HTTPURL(a.URL) || err != nil || len(hash) != 32 || a.Size < 0 || a.Size > 64<<20 {
			return store.InputError("插件产物地址、SHA-256 或大小无效")
		}
	}
	return nil
}
func parseIndex(raw []byte) (StoreIndex, error) {
	var idx StoreIndex
	if json.Unmarshal(raw, &idx) != nil || idx.Meta.SchemaVersion != 1 || idx.Plugins == nil {
		return idx, store.InputError("插件目录必须为 schema_version=1 的 plugins map")
	}
	for id, p := range idx.Plugins {
		if e := validateEntry(id, p); e != nil {
			return idx, e
		}
	}
	return idx, nil
}

type RegistrySyncResult struct {
	RegistryID int64  `json:"registry_id"`
	Error      string `json:"error,omitempty"`
}

func (s *StoreService) Sync(ctx context.Context, id int64) ([]RegistrySyncResult, error) {
	regs, e := s.Registries.ListRegistries(ctx)
	if e != nil {
		return nil, e
	}
	results := []RegistrySyncResult{}
	// Up to four independent sources at once, with a 15s budget per source.
	slots := make(chan struct{}, 4)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var saveError error
	for _, r := range regs {
		if !r.Enabled || (id != 0 && r.ID != id) {
			continue
		}
		wg.Add(1)
		go func(r store.PluginRegistry) {
			defer wg.Done()
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-slots }()
			raw, err := s.fetch(ctx, pluginrunner.JoinProxy(r.DownloadProxy, r.IndexURL))
			if err == nil {
				_, err = parseIndex(raw)
			}
			result := RegistrySyncResult{RegistryID: r.ID}
			if err != nil {
				result.Error = err.Error()
				raw = nil
			}
			// HTTP has completed before the cache write begins.
			err = s.Registries.SaveRegistryCache(ctx, r.ID, raw, result.Error)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				saveError = err
			}
			results = append(results, result)
		}(r)
	}
	wg.Wait()
	sort.Slice(results, func(i, j int) bool { return results[i].RegistryID < results[j].RegistryID })
	return results, saveError
}
func sourceMatches(p store.ExternalPlugin, st installStage) bool {
	if p.InstallSource != st.Source {
		return false
	}
	if st.RegistryID == nil {
		return p.RegistryID == nil
	}
	return p.RegistryID != nil && *p.RegistryID == *st.RegistryID
}
func (s *StoreService) checkInstall(ctx context.Context, st installStage) (store.ExternalPlugin, bool, error) {
	if s.BuiltinIDs != nil {
		ids, e := s.BuiltinIDs(ctx)
		if e != nil {
			return store.ExternalPlugin{}, false, e
		}
		if slices.Contains(ids, st.Entry.PluginID) {
			return store.ExternalPlugin{}, false, store.ErrPluginBuiltin
		}
	}
	repo, e := s.installRepo(ctx)
	if e != nil {
		return store.ExternalPlugin{}, false, e
	}
	p, e := repo.Plugin(ctx, st.Entry.PluginID)
	if errors.Is(e, store.ErrPluginMissing) {
		return p, false, nil
	}
	if e != nil {
		return p, false, e
	}
	if !sourceMatches(p, st) {
		return p, true, store.InputError("此插件已由其他来源安装，请先卸载")
	}
	c, e := compareVersion(st.Entry.Version, p.Version)
	if e != nil {
		return p, true, e
	}
	if c < 0 {
		return p, true, store.InputError("不能降级插件版本")
	}
	if p.InstalledRuntime != st.Entry.Runtime {
		return p, true, store.InputError("切换运行方式前请先卸载")
	}
	return p, true, nil
}
func compatibleProtocol(p StoreEntry) bool {
	if p.MinProtocol == "" {
		return true
	}
	v := p.MinProtocol
	if strings.Count(v, ".") == 1 {
		v += ".0"
	}
	c, err := compareVersion(v, "2.4.0")
	return err == nil && c <= 0
}
func (s *StoreService) PrepareStoreInstall(ctx context.Context, in PrepareInstall) (InstallPreview, error) {
	var st installStage
	if in.RepoURL != "" {
		p, source, e := s.discoverGitHub(ctx, in.RepoURL, in.PluginID)
		if e != nil {
			return InstallPreview{}, e
		}
		st = installStage{Entry: p, Source: source}
	} else {
		r, e := s.Registries.GetRegistry(ctx, in.RegistryID)
		if e != nil {
			return InstallPreview{}, e
		}
		if !r.Enabled {
			return InstallPreview{}, store.InputError("插件源已停用")
		}
		idx, e := parseIndex(r.CachedIndex)
		if e != nil {
			return InstallPreview{}, store.InputError("请先同步此插件源")
		}
		p, ok := idx.Plugins[in.PluginID]
		if !ok {
			return InstallPreview{}, store.ErrPluginMissing
		}
		st = installStage{Entry: p, Source: "registry", RegistryID: &r.ID, Proxy: r.DownloadProxy}
	}
	if e := validateEntry(st.Entry.PluginID, st.Entry); e != nil {
		return InstallPreview{}, e
	}
	if !compatibleProtocol(st.Entry) {
		return InstallPreview{}, store.InputError("插件要求更高版本的外部协议")
	}
	p, _, e := s.checkInstall(ctx, st)
	if e != nil {
		return InstallPreview{}, e
	}
	out := InstallPreview{Entry: st.Entry, AddedCapabilities: []string{}, RemovedCapabilities: []string{}, GrantedCapabilities: append([]string{}, p.GrantedCapabilities...), RecommendedGrants: append([]string{}, st.Entry.RecommendedGrants...)}
	for _, c := range st.Entry.Capabilities {
		if !slices.Contains(p.Capabilities, c) {
			out.AddedCapabilities = append(out.AddedCapabilities, c)
		}
	}
	for _, c := range p.Capabilities {
		if !slices.Contains(st.Entry.Capabilities, c) {
			out.RemovedCapabilities = append(out.RemovedCapabilities, c)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stages == nil {
		s.stages = map[string]installStage{}
	}
	now := time.Now()
	for k, v := range s.stages {
		if !v.Expires.After(now) {
			delete(s.stages, k)
		}
	}
	if len(s.stages) >= 16 {
		return InstallPreview{}, store.InputError("安装预览已满，请稍后重试")
	}
	out.StageToken = rand.Text() + rand.Text()
	out.ExpiresAt = now.Add(10 * time.Minute)
	st.Expires = out.ExpiresAt
	s.stages[out.StageToken] = st
	return out, nil
}
func findArtifact(artifacts map[string]StoreArtifact, platform string) (StoreArtifact, bool) {
	if artifact, ok := artifacts[platform]; ok {
		return artifact, true
	}
	artifact, ok := artifacts[strings.Replace(platform, "/", "_", 1)]
	return artifact, ok
}

func sameCapabilities(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(slices.Compact(a), slices.Compact(b))
}

func (s *StoreService) ConfirmStoreInstall(ctx context.Context, in ConfirmInstall) (out StoreInstallResult, err error) {
	if e := ValidateCapabilities(in.GrantedCapabilities); e != nil {
		return StoreInstallResult{}, e
	}
	s.mu.Lock()
	st, ok := s.stages[in.StageToken]
	s.mu.Unlock()
	if !ok || !st.Expires.After(time.Now()) {
		return StoreInstallResult{}, store.InputError("安装预览已过期，请重新预览")
	}
	for _, c := range in.GrantedCapabilities {
		if !slices.Contains(st.Entry.Capabilities, c) {
			return StoreInstallResult{}, store.InputError("不能授予插件未声明的能力")
		}
	}
	lock, _ := s.operations.LoadOrStore(st.Entry.PluginID, &sync.Mutex{})
	mu := lock.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	s.mu.Lock()
	_, ok = s.stages[in.StageToken]
	if ok && st.Expires.After(time.Now()) {
		delete(s.stages, in.StageToken)
	} else {
		ok = false
	}
	s.mu.Unlock()
	if !ok {
		return StoreInstallResult{}, store.InputError("安装预览已使用")
	}
	old, installed, e := s.checkInstall(ctx, st)
	if e != nil {
		return StoreInstallResult{}, e
	}
	repo, e := s.installRepo(ctx)
	if e != nil {
		return StoreInstallResult{}, e
	}
	p := st.Entry
	out = StoreInstallResult{PluginID: p.PluginID, Runtime: p.Runtime}
	grants := append([]string{}, in.GrantedCapabilities...)
	switch p.Runtime {
	case "managed_binary":
		h, e := s.Runner.Health(ctx)
		if e != nil || !h.OK {
			return out, ErrRunnerUnavailable
		}
		a, ok := findArtifact(p.Artifacts, h.Platform)
		if !ok {
			return out, store.InputError("此版本尚无 Runner 平台产物：" + h.Platform)
		}

		// Commit the scoped credential before starting the plugin. Runner IO never holds a DB transaction.
		if installed {
			out.PluginToken, e = repo.RotatePluginToken(ctx, p.PluginID)
		} else {
			out.PluginToken, e = repo.CreatePlugin(ctx, store.ExternalManifest{PluginID: p.PluginID, Name: p.Name, Version: p.Version, Description: p.Description, Capabilities: p.Capabilities, Mode: "http", RepoURL: p.RepoURL}, "", grants)
		}
		if e != nil {
			return out, e
		}
		trace.RegisterSecret(out.PluginToken)
		if e = repo.UpdatePluginInstallMeta(ctx, p.PluginID, st.Source, st.RegistryID, true, p.Runtime); e != nil {
			return out, e
		}
		botURL := s.External.PluginCallbackURL(in.BotURL)
		run, e := s.Runner.Install(ctx, p.PluginID, pluginrunner.InstallRequest{Version: p.Version, ArtifactURL: a.URL, DownloadProxy: st.Proxy, SHA256: a.SHA256, MaxBytes: 64 << 20, Entrypoint: p.Entrypoint, BotBaseURL: botURL, PluginToken: out.PluginToken})
		if e != nil {
			// A failed upgrade may restore the previous binary; keep its callback in sync with DB.
			if installed {
				repair, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
				if updateErr := s.Runner.UpdateCallback(repair, p.PluginID, botURL, out.PluginToken); updateErr != nil {
					out.Warning = "Token 已轮换，但 Runner 回连更新失败，请重试轮换 Token"
				}
				cancel()
			}
			return out, e
		}
		out.EndpointURL = run.EndpointURL
		validated := false
		if !installed {
			defer func() {
				if err != nil && !validated {
					cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
					defer stop()
					_ = s.Runner.Operate(cleanup, p.PluginID, "delete", false)
				}
			}()
		}
		if e = repo.UpdateEndpoint(ctx, p.PluginID, run.EndpointURL, run.BearerToken, p.Version, st.Source); e != nil {
			return out, e
		}
		var manifest store.ExternalManifest
		if e = s.External.httpPlugin(ctx, run.EndpointURL, run.BearerToken, "GET", "manifest", nil, &manifest); e != nil {
			return out, e
		}
		if manifest.PluginID != p.PluginID || manifest.Version != p.Version {
			return out, store.InputError("运行中 Manifest 与预览版本不一致")
		}
		validated = true
		if _, e = s.External.RegisterManifest(ctx, p.PluginID, manifest); e != nil {
			return out, e
		}
		if installed && !sameCapabilities(grants, old.GrantedCapabilities) {
			if e = repo.GrantPluginCapabilities(ctx, p.PluginID, grants, in.Actor); e != nil {
				return out, e
			}
		}
		if e = s.External.SyncControl(ctx, p.PluginID); e != nil {
			return out, e
		}
		if installed && !old.Enabled {
			if e = s.Runner.Operate(ctx, p.PluginID, "disable", false); e != nil {
				return out, e
			}
		}

	case "local_pull":
		if installed {
			out.PluginToken, e = repo.RotatePluginToken(ctx, p.PluginID)
			if e == nil {
				e = repo.UpdateEndpoint(ctx, p.PluginID, "", "", p.Version, st.Source)
			}
		} else {
			out.PluginToken, _, e = s.External.Connect(ctx, PluginConnect{ExternalManifest: store.ExternalManifest{PluginID: p.PluginID, Name: p.Name, Version: p.Version, Description: p.Description, RepoURL: p.RepoURL, Capabilities: p.Capabilities, Mode: "pull"}, GrantedCapabilities: &grants})
		}
		if e != nil {
			return out, e
		}
		if installed && !sameCapabilities(grants, old.GrantedCapabilities) {
			if e = repo.GrantPluginCapabilities(ctx, p.PluginID, grants, in.Actor); e != nil {
				return out, e
			}
		}
		out.Downloads = p.Artifacts
		out.Commands = map[string]string{}
		botURL := in.BotURL
		if botURL == "" {
			botURL = "<Bot URL>"
		}
		shQuote := func(v string) string { return "'" + strings.ReplaceAll(v, "'", "'\"'\"'") + "'" }
		psQuote := func(v string) string { return "'" + strings.ReplaceAll(v, "'", "''") + "'" }
		for platform := range p.Artifacts {
			binary := p.Entrypoint.Binary
			if strings.HasPrefix(platform, "windows/") || strings.HasPrefix(platform, "windows_") {
				command := fmt.Sprintf("$env:LUNARVOW_BASE_URL=%s; $env:LUNARVOW_PLUGIN_ID='%s'; $env:LUNARVOW_PLUGIN_TOKEN='%s'; & %s", psQuote(botURL), p.PluginID, out.PluginToken, psQuote(".\\"+binary))
				for _, arg := range p.Entrypoint.Args {
					command += " " + psQuote(strings.ReplaceAll(arg, "{data_dir}", "./data/"+p.PluginID))
				}
				out.Commands[platform] = command
			} else {
				command := fmt.Sprintf("LUNARVOW_BASE_URL=%s LUNARVOW_PLUGIN_ID='%s' LUNARVOW_PLUGIN_TOKEN='%s' %s", shQuote(botURL), p.PluginID, out.PluginToken, shQuote("./"+binary))
				for _, arg := range p.Entrypoint.Args {
					command += " " + shQuote(strings.ReplaceAll(arg, "{data_dir}", "./data/"+p.PluginID))
				}
				out.Commands[platform] = command
			}
		}
	case "docker_compose":
		if p.DockerImage == "" {
			return out, store.InputError("插件未声明 docker_image")
		}
		var b [32]byte
		if _, e = rand.Read(b[:]); e != nil {
			return out, e
		}
		out.BearerToken = hex.EncodeToString(b[:])
		alias := "plugin-" + p.PluginID + "-" + rand.Text()[:8]
		// JSON strings are valid YAML scalars, including untrusted image names.
		quote := func(v string) string { b, _ := json.Marshal(v); return string(b) }
		out.EndpointURL = "http://" + alias + ":8080"

		if installed {
			out.PluginToken, e = repo.RotatePluginToken(ctx, p.PluginID)
			if e == nil {
				e = repo.UpdateEndpoint(ctx, p.PluginID, out.EndpointURL, out.BearerToken, p.Version, st.Source)
			}
			if e == nil && !sameCapabilities(grants, old.GrantedCapabilities) {
				e = repo.GrantPluginCapabilities(ctx, p.PluginID, grants, in.Actor)
			}
		} else {
			out.PluginToken, e = repo.CreatePlugin(ctx, store.ExternalManifest{PluginID: p.PluginID, Name: p.Name, Version: p.Version, Description: p.Description, Capabilities: p.Capabilities, Mode: "http", EndpointURL: out.EndpointURL, RepoURL: p.RepoURL}, out.BearerToken, grants)
		}
		if e != nil {
			return out, e
		}
		trace.RegisterSecret(out.PluginToken)
		trace.RegisterSecret(out.BearerToken)
		botURL := s.External.PluginCallbackURL(in.BotURL)
		// Escape Compose interpolation as well as YAML syntax.
		composeQuote := func(v string) string { return quote(strings.ReplaceAll(v, "$", "$$")) }
		out.Compose = fmt.Sprintf("services:\n  %s:\n    image: %s\n    environment:\n      PLUGIN_MODE: http\n      PLUGIN_AUTO_SCHEDULE: 'false'\n      PLUGIN_SERVER_HOST: 0.0.0.0\n      PLUGIN_SERVER_PORT: '8080'\n      PLUGIN_SERVER_BEARER_TOKEN: %s\n      LUNARVOW_BASE_URL: %s\n      LUNARVOW_PLUGIN_ID: %s\n      LUNARVOW_PLUGIN_TOKEN: %s\n    networks: [lunarvow_qq]\nnetworks:\n  lunarvow_qq:\n    external: true\n", alias, composeQuote(p.DockerImage), composeQuote(out.BearerToken), composeQuote(botURL), composeQuote(p.PluginID), composeQuote(out.PluginToken))
		out.Warning = "启动 Compose 服务后，插件使用内置回连凭据注册 Manifest 并调用宿主能力"

	}
	e = repo.UpdatePluginInstallMeta(ctx, p.PluginID, st.Source, st.RegistryID, p.Runtime == "managed_binary", p.Runtime)
	return out, e
}

type CatalogEntry struct {
	StoreEntry
	RegistryID      int64 `json:"registry_id"`
	Installed       bool  `json:"installed"`
	UpdateAvailable bool  `json:"update_available"`
	SourceConflict  bool  `json:"source_conflict"`
	Compatible      bool  `json:"compatible"`
}
type StoreCatalog struct {
	Plugins     []CatalogEntry      `json:"plugins"`
	Runner      pluginrunner.Health `json:"runner"`
	RunnerError string              `json:"runner_error,omitempty"`
}

func (s *StoreService) Catalog(ctx context.Context) (StoreCatalog, error) {
	out := StoreCatalog{Plugins: []CatalogEntry{}}
	h, e := s.Runner.Health(ctx)
	out.Runner = h
	if e != nil {
		out.RunnerError = e.Error()
	}
	regs, e := s.Registries.ListRegistries(ctx)
	if e != nil {
		return out, e
	}
	repo, e := s.installRepo(ctx)
	if e != nil {
		return out, e
	}
	installed, e := repo.List(ctx)
	if e != nil {
		return out, e
	}
	byID := map[string]store.ExternalPlugin{}
	for _, p := range installed {
		byID[p.PluginID] = p
	}
	builtins := []string{}
	if s.BuiltinIDs != nil {
		builtins, e = s.BuiltinIDs(ctx)
		if e != nil {
			return out, e
		}
	}
	for _, r := range regs {
		if !r.Enabled {
			continue
		}
		idx, e := parseIndex(r.CachedIndex)
		if e != nil {
			continue
		}
		for _, p := range idx.Plugins {
			c := CatalogEntry{StoreEntry: p, RegistryID: r.ID, Compatible: p.Runtime != "managed_binary"}
			if p.Runtime == "managed_binary" {
				_, c.Compatible = findArtifact(p.Artifacts, h.Platform)
				c.Compatible = c.Compatible && h.OK
			}
			c.Compatible = c.Compatible && compatibleProtocol(p)
			if slices.Contains(builtins, p.PluginID) {
				c.SourceConflict = true
				c.Compatible = false
			}
			if old, ok := byID[p.PluginID]; ok {
				c.Installed = true
				c.SourceConflict = !sourceMatches(old, installStage{Source: "registry", RegistryID: &r.ID})
				cmp, e := compareVersion(p.Version, old.Version)
				c.UpdateAvailable = e == nil && cmp > 0 && !c.SourceConflict
			}
			out.Plugins = append(out.Plugins, c)
		}
	}
	sort.Slice(out.Plugins, func(i, j int) bool {
		a, b := out.Plugins[i], out.Plugins[j]
		if a.PluginID == b.PluginID {
			return a.RegistryID < b.RegistryID
		}
		return a.PluginID < b.PluginID
	})
	return out, nil
}
func (s *StoreService) Upgrade(ctx context.Context, id, actor string) (StoreInstallResult, error) {
	repo, e := s.installRepo(ctx)
	if e != nil {
		return StoreInstallResult{}, e
	}
	p, e := repo.Plugin(ctx, id)
	if e != nil {
		return StoreInstallResult{}, e
	}
	if !p.ManagedByRunner {
		return StoreInstallResult{}, store.InputError("仅支持托管插件一键升级")
	}
	in := PrepareInstall{PluginID: id}
	if p.RegistryID != nil {
		in.RegistryID = *p.RegistryID
		results, syncErr := s.Sync(ctx, *p.RegistryID)
		if syncErr != nil {
			return StoreInstallResult{}, syncErr
		}
		if len(results) != 1 || results[0].Error != "" {
			e = store.InputError("插件源同步失败，请检查源状态后重试")
			return StoreInstallResult{}, e
		}
	} else if strings.HasPrefix(p.InstallSource, "github:") {
		in.RepoURL = strings.TrimPrefix(p.InstallSource, "github:")
	} else {
		return StoreInstallResult{}, store.InputError("插件安装来源不可用")
	}
	preview, e := s.PrepareStoreInstall(ctx, in)
	if e != nil {
		return StoreInstallResult{}, e
	}
	// New declarations remain ungranted during a one-click upgrade.
	grants := []string{}
	for _, c := range p.GrantedCapabilities {
		if slices.Contains(preview.Entry.Capabilities, c) {
			grants = append(grants, c)
		}
	}
	return s.ConfirmStoreInstall(ctx, ConfirmInstall{StageToken: preview.StageToken, GrantedCapabilities: grants, Actor: actor})
}
