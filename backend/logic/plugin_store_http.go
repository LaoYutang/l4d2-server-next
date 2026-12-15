package logic

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"strings"
	"syscall"
	"time"
)

type storeSource struct {
	repo  string
	proxy string
}

var storeRepoPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,38}/[a-zA-Z0-9_.-]{1,100}$`)

func normalizeStoreRepo(repo string) string {
	repo = strings.TrimSpace(repo)
	if repo == "" || strings.EqualFold(repo, DefaultPluginStoreRepo) {
		return DefaultPluginStoreRepo
	}
	return repo
}

func newStoreSource(repo, proxy string) (storeSource, error) {
	repo = normalizeStoreRepo(repo)
	if !storeRepoPattern.MatchString(repo) || path.Clean(repo) != repo {
		return storeSource{}, errors.New("无效的 GitHub 仓库")
	}
	proxy = strings.TrimRight(strings.TrimSpace(proxy), "/")
	if proxy != "" {
		u, err := url.Parse(proxy)
		if err != nil || !validStoreURL(u) || u.RawQuery != "" || u.ForceQuery ||
			strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), "gh.llkk.cc") {
			return storeSource{}, errors.New("无效的加速源，请选择公网 HTTPS 地址")
		}
		if repo != DefaultPluginStoreRepo && strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), "gh-proxy.laoyutang.cn") {
			return storeSource{}, errors.New("官方镜像仅支持官方仓库，请选择 GitHub 直连或其他加速源")
		}
	}
	return storeSource{repo: repo, proxy: proxy}, nil
}

func validStoreURL(u *url.URL) bool {
	return u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == "" &&
		(u.Path == "" || path.Clean(u.Path) == u.Path) &&
		!strings.ContainsAny(u.Path, "\\\x00\r\n") && !strings.Contains(strings.ToLower(u.EscapedPath()), "%2f")
}

func (s storeSource) repoPath(u *url.URL, host string) (string, bool) {
	prefix := "/" + s.repo + "/"
	if !validStoreURL(u) || !strings.EqualFold(u.Host, host) || u.RawQuery != "" || u.ForceQuery ||
		len(u.Path) <= len(prefix) || !strings.EqualFold(u.Path[:len(prefix)], prefix) {
		return "", false
	}
	return u.Path[len(prefix):], true
}

func (s storeSource) releaseAsset(u *url.URL) (string, bool) {
	p, ok := s.repoPath(u, "github.com")
	if !ok || !strings.HasPrefix(p, "releases/download/") {
		return "", false
	}
	tag, asset, found := strings.Cut(strings.TrimPrefix(p, "releases/download/"), "/")
	return asset, found && tag != "" && asset != "" && !strings.Contains(asset, "/")
}

func (s storeSource) manifestURL() string {
	return "https://github.com/" + s.repo + "/releases/latest/download/plugins.json"
}

// GitHub resolves latest to a tag, then to a signed asset URL. A proxy may
// serve the body itself or redirect to that same chain. Raw documents stay pinned.
func (s storeSource) allowRedirect(target *url.URL, original string) bool {
	raw := target.String()
	if s.proxy != "" {
		raw = strings.TrimPrefix(raw, s.proxy+"/")
	}
	if raw == original {
		return true
	}
	u, err := url.Parse(raw)
	if err != nil || !validStoreURL(u) || !strings.HasPrefix(original, "https://github.com/") {
		return false
	}
	if asset, ok := s.releaseAsset(u); ok {
		return original == s.manifestURL() && asset == "plugins.json"
	}
	return (u.Host == "release-assets.githubusercontent.com" || u.Host == "objects.githubusercontent.com") &&
		strings.HasPrefix(u.Path, "/github-production-release-asset/")
}

// Check the actual destination after DNS resolution, including redirects.
func storePublicAddress(addr netip.Addr) bool {
	addr = addr.Unmap()
	return addr.IsGlobalUnicast() && !addr.IsPrivate() && !addr.IsLoopback() &&
		!netip.MustParsePrefix("100.64.0.0/10").Contains(addr) &&
		!netip.MustParsePrefix("198.18.0.0/15").Contains(addr)
}

var storeTransport http.RoundTripper = &http.Transport{
	DialContext: (&net.Dialer{
		Timeout: 15 * time.Second,
		ControlContext: func(_ context.Context, _, address string, _ syscall.RawConn) error {
			dst, err := netip.ParseAddrPort(address)
			if err != nil || !storePublicAddress(dst.Addr()) {
				return errors.New("商店只允许访问公网地址")
			}
			return nil
		},
	}).DialContext,
	ForceAttemptHTTP2:     true,
	TLSHandshakeTimeout:   15 * time.Second,
	ResponseHeaderTimeout: 30 * time.Second,
	IdleConnTimeout:       60 * time.Second,
	MaxIdleConns:          16,
}

func (s storeSource) get(ctx context.Context, original string) (io.ReadCloser, error) {
	client := &http.Client{
		Transport: storeTransport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 6 || !s.allowRedirect(req.URL, original) {
				return errors.New("不允许的商店重定向")
			}
			req.Header.Del("Referer")
			return nil
		},
	}
	target := original
	if s.proxy != "" {
		target = s.proxy + "/" + original
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, errors.New("无效的商店请求地址")
	}
	resp, err := client.Do(req)
	if err != nil {
		// A redirect can contain a temporary signature. Never echo the request URL.
		var requestError *url.Error
		if errors.As(err, &requestError) {
			err = requestError.Err
		}
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("商店请求返回 HTTP %d", resp.StatusCode)
	}
	return resp.Body, nil
}

func (s storeSource) read(ctx context.Context, raw string, limit int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	body, err := s.get(ctx, raw)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if int64(len(data)) > limit {
		return nil, errors.New("商店响应过大")
	}
	return data, err
}
