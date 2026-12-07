package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"lunarvow/internal/pluginrunner"
	"lunarvow/internal/store"
)

func TestManagedNewInstallCleansOrphansAndPreservesValidSlots(t *testing.T) {
	for _, tc := range []struct {
		name                                                                                         string
		wrongID, wrongVersion, unavailable, cancelManifest, connectFailure, configFailure, installed bool
		wantDelete                                                                                   bool
		readFailure                                                                                  bool
	}{
		{name: "wrong ID", wrongID: true, wantDelete: true},
		{name: "wrong version", wrongVersion: true, wantDelete: true},
		{name: "manifest unavailable", unavailable: true, wantDelete: true},
		{name: "canceled request", cancelManifest: true, wantDelete: true},
		{name: "connect failed before insert", connectFailure: true, wantDelete: true},
		{name: "insert and readback failed", connectFailure: true, readFailure: true, wantDelete: true},
		{name: "valid insert then readback failed", readFailure: true},
		{name: "config failed after valid insert", configFailure: true},
		{name: "upgrade mismatch keeps existing process", wrongVersion: true, installed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, regs, repo := fixtureStore()
			p := fixtureEntry()
			p.Runtime = "managed_binary"
			p.Artifacts = map[string]StoreArtifact{"linux/amd64": {URL: "http://artifact.test/demo.tar.gz", SHA256: strings.Repeat("1", 64), Size: 10}}
			r := regs.regs[1]
			r.CachedIndex = entryIndex(p)
			regs.regs[1] = r
			if tc.connectFailure {
				repo.createErr = errors.New("insert failed")
			}
			if tc.installed {
				rid := int64(1)
				repo.plugins[p.PluginID] = store.ExternalPlugin{ExternalManifest: store.ExternalManifest{PluginID: p.PluginID, Name: p.Name, Version: "0.9.0", Mode: "http"}, InstallSource: "registry", RegistryID: &rid, InstalledRuntime: "managed_binary", ManagedByRunner: true}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var deleted atomic.Int32
			var readUnavailable atomic.Bool
			repo.readHook = func() error {
				if readUnavailable.Load() {
					return errors.New("database unavailable")
				}
				return nil
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/runner/v1/health":
					json.NewEncoder(w).Encode(pluginrunner.Health{OK: true, Platform: "linux/amd64"})
				case "/runner/v1/plugins/demo/install":
					if tc.readFailure {
						readUnavailable.Store(true)
					}
					json.NewEncoder(w).Encode(pluginrunner.InstallResult{PluginID: p.PluginID, Version: p.Version, BearerToken: "fixture-outbound", Status: "running"})
				case "/p/demo/manifest":
					if tc.cancelManifest {
						cancel()
					}
					if tc.unavailable {
						w.WriteHeader(503)
						return
					}
					m := store.ExternalManifest{PluginID: p.PluginID, Name: p.Name, Version: p.Version, Capabilities: p.Capabilities}
					if tc.wrongID {
						m.PluginID = "different"
					}
					if tc.wrongVersion {
						m.Version = "9.0.0"
					}
					json.NewEncoder(w).Encode(m)
				case "/p/demo/config":
					if tc.configFailure {
						w.WriteHeader(503)
					} else {
						w.Write([]byte(`{}`))
					}
				case "/runner/v1/plugins/demo":
					if r.Method != "DELETE" || r.URL.Query().Get("purge_data") != "false" || r.Header.Get("Authorization") != "Bearer control" {
						t.Error("unexpected cleanup", r.Method, r.URL)
					}
					deleted.Add(1)
					w.Write([]byte(`{}`))
				default:
					t.Error(r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer srv.Close()
			s.Runner = &RunnerClient{BaseURL: srv.URL, Token: "control"}
			preview, e := s.PrepareStoreInstall(t.Context(), PrepareInstall{RegistryID: 1, PluginID: p.PluginID})
			if e != nil {
				t.Fatal(e)
			}
			if _, e = s.ConfirmStoreInstall(ctx, ConfirmInstall{StageToken: preview.StageToken}); e == nil {
				t.Fatal("failed installation succeeded")
			}
			readUnavailable.Store(false)
			if (deleted.Load() == 1) != tc.wantDelete {
				t.Fatalf("cleanup count %d, want delete %v", deleted.Load(), tc.wantDelete)
			}
			if tc.configFailure || (tc.readFailure && !tc.connectFailure) {
				slot, e := repo.Plugin(t.Context(), p.PluginID)
				if e != nil || !slot.ManagedByRunner || slot.InstallSource != "registry" {
					t.Fatal("valid partial slot lost install metadata", slot, e)
				}
			}
		})
	}
}

func TestCatalogAndInstallPreferSlashArtifactAndAcceptLegacyKeys(t *testing.T) {
	for _, legacyOnly := range []bool{false, true} {
		t.Run(map[bool]string{false: "canonical preferred", true: "legacy fallback"}[legacyOnly], func(t *testing.T) {
			s, regs, _ := fixtureStore()
			p := fixtureEntry()
			p.Runtime = "managed_binary"
			legacy := StoreArtifact{URL: "http://artifact.test/legacy.tar.gz", SHA256: strings.Repeat("1", 64)}
			canonical := legacy
			canonical.URL = "http://artifact.test/canonical.tar.gz"
			p.Artifacts = map[string]StoreArtifact{"linux_amd64": legacy}
			want := legacy.URL
			if !legacyOnly {
				p.Artifacts["linux/amd64"] = canonical
				want = canonical.URL
			}
			r := regs.regs[1]
			r.CachedIndex = entryIndex(p)
			regs.regs[1] = r
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/runner/v1/health":
					json.NewEncoder(w).Encode(pluginrunner.Health{OK: true, Platform: "linux/amd64"})
				case "/runner/v1/plugins/demo/install":
					var in pluginrunner.InstallRequest
					json.NewDecoder(r.Body).Decode(&in)
					if in.ArtifactURL != want {
						t.Error(in.ArtifactURL, want)
					}
					json.NewEncoder(w).Encode(pluginrunner.InstallResult{BearerToken: "fixture"})
				case "/p/demo/manifest":
					json.NewEncoder(w).Encode(store.ExternalManifest{PluginID: p.PluginID, Name: p.Name, Version: p.Version, Capabilities: p.Capabilities})
				case "/p/demo/config":
					w.Write([]byte(`{}`))
				default:
					t.Error(r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer srv.Close()
			s.Runner = &RunnerClient{BaseURL: srv.URL, Token: "control"}
			catalog, e := s.Catalog(t.Context())
			if e != nil || len(catalog.Plugins) != 1 || !catalog.Plugins[0].Compatible {
				t.Fatal(catalog, e)
			}
			preview, e := s.PrepareStoreInstall(t.Context(), PrepareInstall{RegistryID: 1, PluginID: p.PluginID})
			if e != nil {
				t.Fatal(e)
			}
			if _, e = s.ConfirmStoreInstall(t.Context(), ConfirmInstall{StageToken: preview.StageToken}); e != nil {
				t.Fatal(e)
			}
		})
	}
}

func TestRegistrySyncJoinsProxyWithoutTrailingSlash(t *testing.T) {
	s, regs, _ := fixtureStore()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/https://registry.test/plugins.json" || r.URL.Query().Get("channel") != "stable" {
			t.Error(r.URL)
		}
		w.Write(entryIndex(fixtureEntry()))
	}))
	defer srv.Close()
	r := regs.regs[1]
	r.DownloadProxy = srv.URL
	r.IndexURL = "https://registry.test/plugins.json?channel=stable"
	regs.regs[1] = r
	results, e := s.Sync(t.Context(), 1)
	if e != nil || len(results) != 1 || results[0].Error != "" {
		t.Fatal(results, e)
	}
}

func TestLocalReinstallPersistsGrantsAndUsesWindowsCommands(t *testing.T) {
	s, regs, repo := fixtureStore()
	p := fixtureEntry()
	a := StoreArtifact{URL: "http://artifact.test/windows.tar.gz", SHA256: strings.Repeat("1", 64)}
	p.Artifacts = map[string]StoreArtifact{"windows/amd64": a, "windows_arm64": a}
	r := regs.regs[1]
	r.CachedIndex = entryIndex(p)
	regs.regs[1] = r
	rid := int64(1)
	repo.plugins[p.PluginID] = store.ExternalPlugin{ExternalManifest: store.ExternalManifest{PluginID: p.PluginID, Name: p.Name, Version: p.Version, Mode: "pull"}, InstallSource: "registry", RegistryID: &rid, InstalledRuntime: "local_pull", GrantedCapabilities: []string{"push_forward", "life_feed"}, ConfigValues: map[string]any{"topic": "keep"}}
	for _, grants := range [][]string{{"pull_read"}, {"pull_read", "pull_read"}, {}} {
		preview, e := s.PrepareStoreInstall(t.Context(), PrepareInstall{RegistryID: 1, PluginID: p.PluginID})
		if e != nil {
			t.Fatal(e)
		}
		out, e := s.ConfirmStoreInstall(t.Context(), ConfirmInstall{StageToken: preview.StageToken, GrantedCapabilities: grants, Actor: "admin:local-review"})
		if e != nil {
			t.Fatal(e)
		}
		for key, command := range out.Commands {
			if !strings.HasPrefix(command, "$env:LUNARVOW_BASE_URL=") {
				t.Error("not PowerShell", key, command)
			}
		}
		got, e := repo.Plugin(t.Context(), p.PluginID)
		if e != nil || !sameCapabilities(got.GrantedCapabilities, grants) || got.ConfigValues["topic"] != "keep" {
			t.Fatal(got, e)
		}
	}
	if !slices.Equal(repo.grantActors, []string{"admin:local-review", "admin:local-review"}) {
		t.Fatal("unchanged grant sets should not create extra audit entries", repo.grantActors)
	}
}
