package logic

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"
	"time"
)

const (
	DefaultPluginStoreRepo = "LaoYutang/l4d2-plugins-store"
	maxStoreZip            = 512 << 20
)

type StorePlugin struct {
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	Installed bool   `json:"installed"`
}

type storePackage struct {
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	DownloadURL string `json:"downloadUrl"`
	ReadmeURL   string `json:"readmeUrl"`
	SHA256      string `json:"sha256"`
}

type storeManifest struct {
	Commit  string         `json:"commit"`
	Plugins []storePackage `json:"plugins"`
	fetched time.Time
}

func validStoreDigest(value string, length int) bool {
	if len(value) != length {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func (s storeSource) validPackage(p storePackage) bool {
	if validatePluginName(p.Name) != nil || p.Size <= 0 || p.Size > maxStoreZip || !validStoreDigest(p.SHA256, 64) {
		return false
	}
	u, err := url.Parse(p.DownloadURL)
	if err != nil {
		return false
	}
	if file, ok := s.releaseAsset(u); !ok || !strings.EqualFold(path.Ext(file), ".zip") {
		return false
	}
	if p.ReadmeURL == "" {
		return true
	}
	u, err = url.Parse(p.ReadmeURL)
	if err != nil {
		return false
	}
	rel, ok := s.repoPath(u, "raw.githubusercontent.com")
	commit, doc, _ := strings.Cut(rel, "/")
	// Incremental releases can retain a previous commit's README as well as its ZIP.
	return ok && validStoreDigest(commit, 40) && path.Dir(doc) == "plugins/"+p.Name && isPluginRootMarkdown(path.Base(doc))
}

func (s storeSource) loadManifest(ctx context.Context) (*storeManifest, error) {
	started := time.Now()
	data, err := s.read(ctx, s.manifestURL(), 4<<20)
	if err != nil {
		return nil, err
	}
	var m storeManifest
	if err = json.Unmarshal(data, &m); err != nil || !validStoreDigest(m.Commit, 40) || m.Plugins == nil {
		return nil, errors.New("插件商店清单格式无效")
	}
	seen := make(map[string]bool, len(m.Plugins))
	for i, p := range m.Plugins {
		if seen[p.Name] || !s.validPackage(p) {
			return nil, fmt.Errorf("插件清单第 %d 项重复或无效", i+1)
		}
		seen[p.Name] = true
	}
	m.fetched = started
	return &m, nil
}

var storeCache = struct {
	sync.Mutex
	entries map[storeSource]*storeManifest
}{entries: make(map[storeSource]*storeManifest)}

// Only validated remote data is cached. Local installation state is read every time.
func (s storeSource) manifest(ctx context.Context, force bool) (*storeManifest, error) {
	storeCache.Lock()
	cached := storeCache.entries[s]
	storeCache.Unlock()
	if !force && cached != nil && time.Since(cached.fetched) < 10*time.Minute {
		return cached, nil
	}
	m, err := s.loadManifest(ctx)
	if err != nil {
		if !force && cached != nil && ctx.Err() == nil {
			return cached, nil
		}
		return nil, err
	}
	storeCache.Lock()
	defer storeCache.Unlock()
	// A slower request must not overwrite a more recent successful refresh.
	if current := storeCache.entries[s]; current != nil && current.fetched.After(m.fetched) {
		return current, nil
	}
	if len(storeCache.entries) >= 16 && storeCache.entries[s] == nil {
		var oldest storeSource
		for key, v := range storeCache.entries {
			if oldest.repo == "" || v.fetched.Before(storeCache.entries[oldest].fetched) {
				oldest = key
			}
		}
		delete(storeCache.entries, oldest)
	}
	storeCache.entries[s] = m
	return m, nil
}

func (s storeSource) findPackage(ctx context.Context, name string) (storePackage, error) {
	if err := validatePluginName(name); err != nil {
		return storePackage{}, err
	}
	m, err := s.manifest(ctx, false)
	if err != nil {
		return storePackage{}, err
	}
	for _, p := range m.Plugins {
		if p.Name == name {
			return p, nil
		}
	}
	return storePackage{}, errors.New("未在商店清单中找到该插件")
}

func FetchStorePlugins(ctx context.Context, force bool, proxy, repo string) ([]StorePlugin, error) {
	s, err := newStoreSource(repo, proxy)
	if err != nil {
		return nil, err
	}
	m, err := s.manifest(ctx, force)
	if err != nil {
		return nil, err
	}
	defer acquirePluginOperation()()
	installed := map[string]bool{}
	entries, err := os.ReadDir(getStorePath())
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	for _, e := range entries {
		if e.IsDir() {
			installed[e.Name()] = true
		}
	}
	items := make([]StorePlugin, 0, len(m.Plugins))
	for _, p := range m.Plugins {
		items = append(items, StorePlugin{Name: p.Name, Size: p.Size, Installed: installed[p.Name]})
	}
	return items, nil
}

func FetchStorePluginReadme(ctx context.Context, name, proxy, repo string) (string, string, error) {
	s, err := newStoreSource(repo, proxy)
	if err != nil {
		return "", "", err
	}
	p, err := s.findPackage(ctx, name)
	if err != nil || p.ReadmeURL == "" {
		return "", "", err
	}
	data, err := s.read(ctx, p.ReadmeURL, 2<<20)
	if err != nil {
		return "", "", err
	}
	u, _ := url.Parse(p.ReadmeURL)
	return string(data), path.Base(u.Path), nil
}
