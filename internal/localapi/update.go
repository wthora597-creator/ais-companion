package localapi

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Mag1cFall/AIStudio2API/companion/internal/core"
)

const (
	DefaultReleasesAPIURL     = "https://api.github.com/repos/wthora597-creator/ais-companion/releases?per_page=15"
	DefaultCheckIntervalHours = 24
	MinCheckIntervalHours     = 1
	MaxCheckIntervalHours     = 168
	maxReleaseManifestBytes   = 2 << 20
	maxDownloadAssetBytes     = 256 << 20
)

type UpdateChannel string

const (
	UpdateChannelStable     UpdateChannel = "stable"
	UpdateChannelPrerelease UpdateChannel = "prerelease"
)

type UpdateState string

const (
	UpdateStateIdle           UpdateState = "idle"
	UpdateStateChecking       UpdateState = "checking"
	UpdateStateUpToDate       UpdateState = "up_to_date"
	UpdateStateAvailable      UpdateState = "available"
	UpdateStateDownloading    UpdateState = "downloading"
	UpdateStateVerifying      UpdateState = "verifying"
	UpdateStateReadyToInstall UpdateState = "ready_to_install"
	UpdateStateFailed         UpdateState = "failed"
	UpdateStateCancelled      UpdateState = "cancelled"
)

type UpdateConfig struct {
	Channel            UpdateChannel `json:"channel"`
	AutoCheckEnabled   bool          `json:"auto_check_enabled"`
	CheckIntervalHours int           `json:"check_interval_hours"`
	ReleasesAPIURL     string        `json:"-"`
}

func DefaultUpdateConfig() UpdateConfig {
	return UpdateConfig{
		Channel:            UpdateChannelStable,
		AutoCheckEnabled:   false,
		CheckIntervalHours: DefaultCheckIntervalHours,
		ReleasesAPIURL:     DefaultReleasesAPIURL,
	}
}

func normalizeUpdateConfig(cfg UpdateConfig) UpdateConfig {
	if cfg.Channel != UpdateChannelPrerelease {
		cfg.Channel = UpdateChannelStable
	}
	if cfg.CheckIntervalHours < MinCheckIntervalHours {
		cfg.CheckIntervalHours = DefaultCheckIntervalHours
	}
	if cfg.CheckIntervalHours > MaxCheckIntervalHours {
		cfg.CheckIntervalHours = MaxCheckIntervalHours
	}
	if strings.TrimSpace(cfg.ReleasesAPIURL) == "" {
		cfg.ReleasesAPIURL = DefaultReleasesAPIURL
	}
	return cfg
}

// UpdateInfo describes a discovered release asset. Note that asset_sha256 from
// the same download origin proves transfer integrity ONLY, never publisher
// identity (which still requires independent trusted CMS/APK signature checks).
type UpdateInfo struct {
	CurrentVersion        string `json:"current_version"`
	LatestVersion         string `json:"latest_version"`
	ReleaseTag            string `json:"release_tag"`
	ReleaseName           string `json:"release_name,omitempty"`
	Prerelease            bool   `json:"prerelease"`
	PublishedAt           string `json:"published_at,omitempty"`
	ReleaseNotes          string `json:"release_notes,omitempty"`
	Platform              string `json:"platform"`
	AssetName             string `json:"asset_name,omitempty"`
	AssetURL              string `json:"asset_url,omitempty"`
	AssetSize             int64  `json:"asset_size,omitempty"`
	AssetSHA256           string `json:"asset_sha256,omitempty"`
	ChecksumsAssetURL     string `json:"checksums_asset_url,omitempty"`
	SignatureAssetURL     string `json:"signature_asset_url,omitempty"`
	UpdateAvailable       bool   `json:"update_available"`
	PublisherAuthRequired bool   `json:"publisher_auth_required"`
}

type UpdateStatusSnapshot struct {
	State                  UpdateState   `json:"state"`
	Channel                UpdateChannel `json:"channel"`
	AutoCheckEnabled       bool          `json:"auto_check_enabled"`
	CheckIntervalHours     int           `json:"check_interval_hours"`
	CurrentVersion         string        `json:"current_version"`
	LastCheckedMs          int64         `json:"last_checked_ms,omitempty"`
	BytesDownloaded        int64         `json:"bytes_downloaded"`
	TotalBytes             int64         `json:"total_bytes"`
	ProgressPercent        int           `json:"progress_percent"`
	DownloadedPath         string        `json:"downloaded_path,omitempty"`
	VerifiedSHA256         string        `json:"verified_sha256,omitempty"`
	BusyGenerationDeferred bool          `json:"busy_generation_deferred"`
	ErrorCode              string        `json:"error_code,omitempty"`
	Error                  string        `json:"error,omitempty"`
	Info                   *UpdateInfo   `json:"info,omitempty"`
}

// SemVer represents a parsed semantic version (major.minor.patch[-prerelease]).
type SemVer struct {
	Major      int
	Minor      int
	Patch      int
	Prerelease string
}

var semVerPattern = regexp.MustCompile(`^[vV]?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)

func ParseSemVer(raw string) (SemVer, error) {
	parts := semVerPattern.FindStringSubmatch(strings.TrimSpace(raw))
	if parts == nil {
		return SemVer{}, fmt.Errorf("invalid version: %q", raw)
	}
	var nums [3]int
	for i := range nums {
		n, err := strconv.Atoi(parts[i+1])
		if err != nil {
			return SemVer{}, fmt.Errorf("invalid version component: %q", raw)
		}
		nums[i] = n
	}
	for _, id := range strings.Split(parts[4], ".") {
		if len(id) > 1 && id[0] == '0' && numericIdentifier(id) {
			return SemVer{}, fmt.Errorf("invalid prerelease identifier: %q", id)
		}
	}
	return SemVer{Major: nums[0], Minor: nums[1], Patch: nums[2], Prerelease: parts[4]}, nil
}

func numericIdentifier(id string) bool {
	return id != "" && strings.Trim(id, "0123456789") == ""
}

// CompareSemVer returns -1 if a < b, 0 if a == b, +1 if a > b.
// Stable versions sort higher than prereleases of the same major.minor.patch.
func CompareSemVer(a, b SemVer) int {
	if a.Major != b.Major {
		if a.Major < b.Major {
			return -1
		}
		return 1
	}
	if a.Minor != b.Minor {
		if a.Minor < b.Minor {
			return -1
		}
		return 1
	}
	if a.Patch != b.Patch {
		if a.Patch < b.Patch {
			return -1
		}
		return 1
	}
	if a.Prerelease == b.Prerelease {
		return 0
	}
	if a.Prerelease == "" {
		return 1
	}
	if b.Prerelease == "" {
		return -1
	}
	aIDs, bIDs := strings.Split(a.Prerelease, "."), strings.Split(b.Prerelease, ".")
	for i := 0; i < min(len(aIDs), len(bIDs)); i++ {
		x, y := aIDs[i], bIDs[i]
		if x == y {
			continue
		}
		xNumeric, yNumeric := numericIdentifier(x), numericIdentifier(y)
		if xNumeric != yNumeric {
			if xNumeric {
				return -1
			}
			return 1
		}
		if xNumeric && len(x) != len(y) {
			if len(x) < len(y) {
				return -1
			}
			return 1
		}
		return strings.Compare(x, y)
	}
	if len(aIDs) < len(bIDs) {
		return -1
	}
	return 1
}

type githubRelease struct {
	TagName     string        `json:"tag_name"`
	Name        string        `json:"name"`
	Draft       bool          `json:"draft"`
	Prerelease  bool          `json:"prerelease"`
	PublishedAt string        `json:"published_at"`
	Body        string        `json:"body"`
	Assets      []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type updateManager struct {
	mu                      sync.Mutex
	service                 *Service
	cfg                     UpdateConfig
	status                  UpdateStatusSnapshot
	checking                bool
	downloadCancel            context.CancelFunc
	downloadDone              chan struct{}
	autoCancel                context.CancelFunc
	autoWG                    sync.WaitGroup
	autoCheckIntervalOverride time.Duration
	httpClientFn            func() (*http.Client, error)
}

func newUpdateManager(s *Service, cfg UpdateConfig) *updateManager {
	norm := normalizeUpdateConfig(cfg)
	um := &updateManager{
		service: s,
		cfg:     norm,
		status: UpdateStatusSnapshot{
			State:              UpdateStateIdle,
			Channel:            norm.Channel,
			AutoCheckEnabled:   norm.AutoCheckEnabled,
			CheckIntervalHours: norm.CheckIntervalHours,
			CurrentVersion:     core.Version,
		},
	}
	um.httpClientFn = um.defaultHTTPClient
	um.mu.Lock()
	um.restartAutoCheckerLocked()
	um.mu.Unlock()
	return um
}

func isAllowedProductionUpdateHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	switch h {
	case "api.github.com", "github.com", "objects.githubusercontent.com",
		"release-assets.githubusercontent.com", "github-releases.githubusercontent.com":
		return true
	default:
		return strings.HasSuffix(h, ".githubusercontent.com")
	}
}

func (u *updateManager) validateUpdateURL(raw string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" || parsed.Hostname() == "" || parsed.User != nil {
		return nil, errors.New("invalid update URL")
	}
	scheme := strings.ToLower(parsed.Scheme)
	u.mu.Lock()
	configuredAPI := u.cfg.ReleasesAPIURL
	u.mu.Unlock()

	// Allow an explicitly injected in-process test origin (ReleasesAPIURL is json:"-"
	// and cannot be changed over RPC), strictly pinned to that exact scheme+host.
	if configuredAPI != "" && configuredAPI != DefaultReleasesAPIURL {
		if testOrigin, perr := url.Parse(configuredAPI); perr == nil && testOrigin.Host != "" {
			if strings.EqualFold(parsed.Scheme, testOrigin.Scheme) && strings.EqualFold(parsed.Host, testOrigin.Host) {
				if scheme == "http" || scheme == "https" {
					return parsed, nil
				}
			}
		}
	}

	if scheme != "https" {
		return nil, errors.New("update URL must use HTTPS")
	}
	host := parsed.Hostname()
	if net.ParseIP(host) != nil {
		return nil, errors.New("update URL must not target raw IP addresses")
	}
	if !isAllowedProductionUpdateHost(host) {
		return nil, errors.New("update URL host is not in trusted GitHub release allowlist")
	}
	return parsed, nil
}

func isSafeAssetFilename(name string) bool {
	if name == "" || name == "." || name == ".." || len(name) > 200 {
		return false
	}
	if strings.ContainsAny(name, `/\:*?"<>|`) {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	if strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return false
	}
	base := name
	if dot := strings.IndexByte(base, '.'); dot >= 0 {
		base = base[:dot]
	}
	switch strings.ToUpper(base) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return false
	}
	return true
}

func isValidSHA256Hex(sum string) bool {
	if len(sum) != 64 {
		return false
	}
	_, err := hex.DecodeString(sum)
	return err == nil
}

func (u *updateManager) restartAutoCheckerLocked() {
	if u.autoCancel != nil {
		u.autoCancel()
		u.autoCancel = nil
	}
	if !u.cfg.AutoCheckEnabled || u.service == nil || u.service.lifetime == nil || u.service.lifetime.Err() != nil {
		return
	}
	interval := time.Duration(u.cfg.CheckIntervalHours) * time.Hour
	if u.autoCheckIntervalOverride > 0 {
		interval = u.autoCheckIntervalOverride
	}
	ctx, cancel := context.WithCancel(u.service.lifetime)
	u.autoCancel = cancel
	u.autoWG.Add(1)
	go func() {
		defer u.autoWG.Done()
		timer := time.NewTimer(interval)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				checkCtx, checkCancel := context.WithTimeout(ctx, 25*time.Second)
				_, _ = u.Check(checkCtx, "", "")
				checkCancel()
				timer.Reset(interval)
			}
		}
	}()
}

func (u *updateManager) defaultHTTPClient() (*http.Client, error) {
	proxyStr, err := core.ResolveRuntimeProxy(u.service.currentRuntimeConfig())
	if err != nil {
		return nil, err
	}
	tr := &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
	}
	if proxyStr != "" {
		parsed, perr := url.Parse(proxyStr)
		if perr != nil {
			return nil, perr
		}
		tr.Proxy = http.ProxyURL(parsed)
	}
	return &http.Client{
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			if len(via) > 0 && strings.EqualFold(via[len(via)-1].URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
				return errors.New("refusing HTTPS to HTTP downgrade redirect")
			}
			if _, verr := u.validateUpdateURL(req.URL.String()); verr != nil {
				return verr
			}
			return nil
		},
	}, nil
}

func (u *updateManager) Snapshot() UpdateStatusSnapshot {
	u.mu.Lock()
	defer u.mu.Unlock()
	snap := u.status
	if u.status.Info != nil {
		infoCopy := *u.status.Info
		snap.Info = &infoCopy
	}
	if u.service.scheduler != nil {
		snap.BusyGenerationDeferred = u.service.scheduler.Snapshot().Running > 0
	}
	return snap
}

func (u *updateManager) UpdateConfig(cfg UpdateConfig) UpdateStatusSnapshot {
	u.mu.Lock()
	if cfg.ReleasesAPIURL == "" {
		cfg.ReleasesAPIURL = u.cfg.ReleasesAPIURL
	}
	u.cfg = normalizeUpdateConfig(cfg)
	u.status.Channel = u.cfg.Channel
	u.status.AutoCheckEnabled = u.cfg.AutoCheckEnabled
	u.status.CheckIntervalHours = u.cfg.CheckIntervalHours
	u.restartAutoCheckerLocked()
	u.mu.Unlock()
	snap := u.Snapshot()
	u.emit(snap)
	return snap
}

func defaultPlatformTag() string {
	if runtime.GOOS == "android" {
		if runtime.GOARCH == "amd64" {
			return "android-x86_64"
		}
		return "android-arm64"
	}
	return "windows-x64"
}

func matchReleaseAssets(platform string, assets []githubAsset) (mainAsset *githubAsset, checksumsURL, sigURL string) {
	for i := range assets {
		name := strings.ToLower(assets[i].Name)
		switch {
		case strings.HasPrefix(name, "sha256sums") && strings.HasSuffix(name, ".p7m"):
			if sigURL == "" || name == "sha256sums.p7m" {
				sigURL = assets[i].BrowserDownloadURL
			}
			continue
		case strings.HasSuffix(name, ".p7m"), strings.HasSuffix(name, ".sig"), strings.HasSuffix(name, ".asc"):
			continue
		case name == "sha256sums" || strings.HasPrefix(name, "sha256sums-") || name == "sha256sums.txt":
			if checksumsURL == "" || name == "sha256sums" {
				checksumsURL = assets[i].BrowserDownloadURL
			}
			continue
		}
		switch platform {
		case "android-arm64", "android-x86_64":
			if strings.HasPrefix(name, "ais-companion-"+platform) && strings.HasSuffix(name, ".apk") {
				if mainAsset == nil || strings.Contains(name, "mag") {
					a := assets[i]
					mainAsset = &a
				}
			}
		case "windows-x64":
			if strings.HasPrefix(name, "ais-companion-windows-x64") && strings.HasSuffix(name, ".zip") {
				a := assets[i]
				mainAsset = &a
			}
		}
	}
	return mainAsset, checksumsURL, sigURL
}

// Check queries the configured Releases API (honoring proxy settings), selects
// the highest matching release for the requested channel, parses SHA256SUMS if
// present, and updates state without ever auto-installing or interrupting active chats.
func (u *updateManager) Check(ctx context.Context, channel UpdateChannel, platform string) (UpdateStatusSnapshot, error) {
	if channel == "" {
		u.mu.Lock()
		channel = u.cfg.Channel
		u.mu.Unlock()
	}
	if channel != UpdateChannelPrerelease {
		channel = UpdateChannelStable
	}
	if strings.TrimSpace(platform) == "" {
		platform = defaultPlatformTag()
	}

	u.mu.Lock()
	if u.checking || u.downloadDone != nil {
		u.mu.Unlock()
		return u.Snapshot(), nil
	}
	u.checking = true
	defer func() {
		u.mu.Lock()
		u.checking = false
		u.mu.Unlock()
	}()
	apiURL := u.cfg.ReleasesAPIURL
	u.status.State = UpdateStateChecking
	u.status.Channel = channel
	u.status.ErrorCode = ""
	u.status.Error = ""
	u.status.BytesDownloaded = 0
	u.status.TotalBytes = 0
	u.status.ProgressPercent = 0
	u.status.DownloadedPath = ""
	u.status.VerifiedSHA256 = ""
	u.mu.Unlock()
	u.emit(u.Snapshot())

	if _, err := u.validateUpdateURL(apiURL); err != nil {
		return u.failCheck("update_check_failed", "更新检查地址不符合安全策略。"), err
	}

	client, err := u.httpClientFn()
	if err != nil {
		return u.failCheck("proxy_config_error", "代理配置无效，无法检查更新。"), err
	}
	if tr, ok := client.Transport.(*http.Transport); ok {
		defer tr.CloseIdleConnections()
	}

	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, apiURL, nil)
	if err != nil {
		return u.failCheck("update_check_failed", "更新检查地址无效。"), err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "AIS-Companion/"+core.Version)

	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return u.cancelCheckState(), ctx.Err()
		}
		return u.failCheck("update_check_failed", "连接更新源失败，请检查网络或代理设置。"), err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return u.failCheck("update_check_failed", fmt.Sprintf("更新源返回异常状态码 HTTP %d。", resp.StatusCode)),
			fmt.Errorf("release api status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxReleaseManifestBytes))
	if err != nil {
		return u.failCheck("update_check_failed", "读取更新清单失败。"), err
	}

	var releases []githubRelease
	if err := json.Unmarshal(raw, &releases); err != nil {
		var single githubRelease
		if err2 := json.Unmarshal(raw, &single); err2 != nil || single.TagName == "" {
			return u.failCheck("update_check_failed", "解析发行清单 JSON 失败。"), err
		}
		releases = []githubRelease{single}
	}

	curVer, err := ParseSemVer(core.Version)
	if err != nil {
		curVer = SemVer{}
	}
	var best *githubRelease
	var bestVer SemVer
	var asset *githubAsset
	var checksumsURL, sigURL string
	for i := range releases {
		rel := &releases[i]
		if rel.Draft {
			continue
		}
		ver, verr := ParseSemVer(rel.TagName)
		if verr != nil || (channel == UpdateChannelStable && (rel.Prerelease || ver.Prerelease != "")) {
			continue
		}
		if best != nil && CompareSemVer(ver, bestVer) <= 0 {
			continue
		}
		candidate, checksums, signature := matchReleaseAssets(platform, rel.Assets)
		if candidate == nil || candidate.BrowserDownloadURL == "" {
			continue
		}
		best, bestVer, asset = rel, ver, candidate
		checksumsURL, sigURL = checksums, signature
	}

	nowMs := time.Now().UnixMilli()
	if best == nil {
		u.mu.Lock()
		u.status.State = UpdateStateUpToDate
		u.status.LastCheckedMs = nowMs
		u.status.ErrorCode = ""
		u.status.Error = ""
		u.status.Info = &UpdateInfo{
			CurrentVersion:        core.Version,
			LatestVersion:         core.Version,
			Platform:              platform,
			UpdateAvailable:       false,
			PublisherAuthRequired: true,
		}
		u.mu.Unlock()
		snap := u.Snapshot()
		u.emit(snap)
		return snap, nil
	}

	info := &UpdateInfo{
		CurrentVersion:        core.Version,
		LatestVersion:         strings.TrimPrefix(strings.TrimPrefix(best.TagName, "v"), "V"),
		ReleaseTag:            best.TagName,
		ReleaseName:           best.Name,
		Prerelease:            best.Prerelease || bestVer.Prerelease != "",
		PublishedAt:           best.PublishedAt,
		ReleaseNotes:          truncateNotes(best.Body, 4096),
		Platform:              platform,
		ChecksumsAssetURL:     checksumsURL,
		SignatureAssetURL:     sigURL,
		UpdateAvailable:       asset != nil && asset.BrowserDownloadURL != "" && CompareSemVer(bestVer, curVer) > 0,
		PublisherAuthRequired: true,
	}
	if asset != nil {
		info.AssetName = asset.Name
		info.AssetURL = asset.BrowserDownloadURL
		info.AssetSize = asset.Size
		if info.UpdateAvailable {
			if _, verr := u.validateUpdateURL(asset.BrowserDownloadURL); verr != nil {
				return u.failCheck("update_check_failed", "更新资产下载链接不符合安全策略。"), verr
			}
			if checksumsURL == "" {
				return u.failCheck("update_check_failed", "发行版缺少 SHA256SUMS 校验和文件，已拒绝提供未校验更新。"), errors.New("missing SHA256SUMS asset")
			}
			if _, verr := u.validateUpdateURL(checksumsURL); verr != nil {
				return u.failCheck("update_check_failed", "校验和文件链接不符合安全策略。"), verr
			}
			sum, err := fetchAssetSHA256(reqCtx, client, checksumsURL, asset.Name)
			if err != nil {
				return u.failCheck("update_check_failed", "无法读取更新资产的 SHA-256 校验和。"), err
			}
			info.AssetSHA256 = sum
		}
	}

	u.mu.Lock()
	u.status.LastCheckedMs = nowMs
	u.status.ErrorCode = ""
	u.status.Error = ""
	u.status.Info = info
	if info.UpdateAvailable {
		u.status.State = UpdateStateAvailable
	} else {
		u.status.State = UpdateStateUpToDate
	}
	u.mu.Unlock()
	snap := u.Snapshot()
	u.emit(snap)
	return snap, nil
}

func fetchAssetSHA256(ctx context.Context, client *http.Client, checksumsURL, assetName string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, checksumsURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "AIS-Companion/"+core.Version)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("checksums status %d", resp.StatusCode)
	}
	scanner := bufio.NewScanner(io.LimitReader(resp.Body, 256<<10))
	firstLine := true
	for scanner.Scan() {
		line := scanner.Text()
		if firstLine {
			line = strings.TrimPrefix(line, "\xef\xbb\xbf")
			firstLine = false
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			sum := strings.TrimSpace(fields[0])
			name := strings.TrimPrefix(strings.TrimSpace(fields[1]), "*")
			if strings.EqualFold(path.Base(strings.ReplaceAll(name, `\`, `/`)), assetName) && isValidSHA256Hex(sum) {
				return strings.ToLower(sum), nil
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	return "", errors.New("asset checksum not found")
}

// StartDownload downloads the discovered (or explicit) asset to destDir with
// progress updates, cancellation support, and mandatory SHA-256 verification.
func (u *updateManager) StartDownload(destDir, overrideURL, overrideName, expectedSHA256 string) (UpdateStatusSnapshot, error) {
	u.mu.Lock()
	if u.service == nil || u.service.lifetime == nil || u.service.lifetime.Err() != nil {
		snap := u.status
		snap.ErrorCode = "service_not_running"
		snap.Error = "服务正在停止，无法开始更新下载。"
		u.mu.Unlock()
		return snap, ErrServiceStopping
	}
	if u.downloadDone != nil || u.checking {
		snap := u.status
		u.mu.Unlock()
		return snap, nil
	}
	dlURL := strings.TrimSpace(overrideURL)
	assetName := strings.TrimSpace(overrideName)
	wantHash := strings.ToLower(strings.TrimSpace(expectedSHA256))
	var totalBytes int64
	if u.status.Info != nil {
		if dlURL == "" {
			dlURL = u.status.Info.AssetURL
		}
		if assetName == "" && dlURL == u.status.Info.AssetURL {
			assetName = u.status.Info.AssetName
		}
		if wantHash == "" && dlURL == u.status.Info.AssetURL {
			wantHash = strings.ToLower(strings.TrimSpace(u.status.Info.AssetSHA256))
		}
		totalBytes = u.status.Info.AssetSize
	}
	reject := func(code, message string) (UpdateStatusSnapshot, error) {
		snap := u.status
		snap.ErrorCode = code
		snap.Error = message
		u.mu.Unlock()
		return snap, errors.New(message)
	}
	if dlURL == "" {
		return reject("update_download_failed", "未找到可下载的更新资产，请先检查更新。")
	}
	if !isValidSHA256Hex(wantHash) {
		return reject("update_verify_failed", "缺少有效的 64 位 SHA-256 预期校验和，拒绝下载未校验更新包。")
	}
	u.mu.Unlock()
	urlInfo, verr := u.validateUpdateURL(dlURL)
	u.mu.Lock()
	if verr != nil {
		return reject("update_download_failed", "更新下载链接不符合安全策略（仅允许受信任的 HTTPS 发行源）。")
	}
	if u.service.lifetime.Err() != nil {
		return reject("service_not_running", "服务正在停止，无法开始更新下载。")
	}
	if u.downloadDone != nil || u.checking {
		snap := u.status
		u.mu.Unlock()
		return snap, nil
	}
	if assetName == "" {
		assetName = path.Base(urlInfo.Path)
	}
	if !isSafeAssetFilename(assetName) {
		return reject("update_download_failed", "更新文件名无效。")
	}
	if strings.TrimSpace(destDir) == "" {
		cacheRoot := strings.TrimSpace(u.service.currentRuntimeConfig().CacheDir)
		if cacheRoot == "" {
			cacheRoot = filepath.Join(os.TempDir(), "ais-companion-updates")
		} else {
			cacheRoot = filepath.Join(cacheRoot, "updates")
		}
		destDir = cacheRoot
	}

	ctx, cancel := context.WithCancel(u.service.lifetime)
	done := make(chan struct{})
	u.downloadCancel = cancel
	u.downloadDone = done
	u.status.State = UpdateStateDownloading
	u.status.BytesDownloaded = 0
	u.status.TotalBytes = totalBytes
	u.status.ProgressPercent = 0
	u.status.DownloadedPath = ""
	u.status.VerifiedSHA256 = ""
	u.status.ErrorCode = ""
	u.status.Error = ""
	u.mu.Unlock()
	u.emit(u.Snapshot())

	go func() {
		defer func() {
			cancel()
			u.mu.Lock()
			u.downloadCancel = nil
			u.downloadDone = nil
			close(done)
			u.mu.Unlock()
		}()
		u.runDownload(ctx, destDir, dlURL, assetName, wantHash)
	}()
	return u.Snapshot(), nil
}

func (u *updateManager) runDownload(ctx context.Context, destDir, dlURL, assetName, expectedSHA256 string) {
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		u.failDownload("update_download_failed", "无法创建更新下载目录。")
		return
	}
	client, err := u.httpClientFn()
	if err != nil {
		u.failDownload("proxy_config_error", "代理配置无效，无法下载更新。")
		return
	}
	if tr, ok := client.Transport.(*http.Transport); ok {
		defer tr.CloseIdleConnections()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		u.failDownload("update_download_failed", "更新下载链接无效。")
		return
	}
	req.Header.Set("User-Agent", "AIS-Companion/"+core.Version)

	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			u.cancelState()
			return
		}
		u.failDownload("update_download_failed", "下载更新失败，请检查网络连接后重试。")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		u.failDownload("update_download_failed", fmt.Sprintf("下载源返回异常状态码 HTTP %d。", resp.StatusCode))
		return
	}
	if resp.ContentLength > maxDownloadAssetBytes {
		u.failDownload("update_download_failed", "更新文件超过允许大小上限。")
		return
	}
	if resp.ContentLength > 0 {
		u.mu.Lock()
		u.status.TotalBytes = resp.ContentLength
		u.mu.Unlock()
	}

	partPath := filepath.Join(destDir, assetName+".part")
	finalPath := filepath.Join(destDir, assetName)
	f, err := os.OpenFile(partPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		u.failDownload("update_download_failed", "无法创建临时下载文件。")
		return
	}
	cleanupPart := func() {
		_ = f.Close()
		_ = os.Remove(partPath)
	}

	hasher := sha256.New()
	buf := make([]byte, 32*1024)
	var written int64
	lastEmit := time.Now()
	limited := io.LimitReader(resp.Body, maxDownloadAssetBytes+1)
	for {
		n, rerr := limited.Read(buf)
		if n > 0 {
			written += int64(n)
			if written > maxDownloadAssetBytes {
				cleanupPart()
				u.failDownload("update_download_failed", "更新文件超过允许大小上限。")
				return
			}
			if _, werr := f.Write(buf[:n]); werr != nil {
				cleanupPart()
				u.failDownload("update_download_failed", "写入更新文件失败（磁盘空间或权限不足）。")
				return
			}
			_, _ = hasher.Write(buf[:n])
			u.mu.Lock()
			u.status.BytesDownloaded = written
			if u.status.TotalBytes > 0 {
				pct := int((written * 100) / u.status.TotalBytes)
				if pct > 100 {
					pct = 100
				}
				u.status.ProgressPercent = pct
			}
			u.mu.Unlock()
			if time.Since(lastEmit) >= 250*time.Millisecond {
				lastEmit = time.Now()
				u.emit(u.Snapshot())
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			cleanupPart()
			if ctx.Err() != nil {
				u.cancelState()
				return
			}
			u.failDownload("update_download_failed", "下载过程中网络连接中断，请重试。")
			return
		}
	}
	if err := f.Sync(); err != nil {
		cleanupPart()
		u.failDownload("update_download_failed", "更新文件落盘校验失败。")
		return
	}
	_ = f.Close()

	if ctx.Err() != nil {
		_ = os.Remove(partPath)
		u.cancelState()
		return
	}

	u.mu.Lock()
	u.status.State = UpdateStateVerifying
	u.status.ProgressPercent = 100
	u.mu.Unlock()
	u.emit(u.Snapshot())

	actualHash := strings.ToLower(hex.EncodeToString(hasher.Sum(nil)))
	if !isValidSHA256Hex(expectedSHA256) || actualHash != expectedSHA256 {
		_ = os.Remove(partPath)
		u.failDownload("update_verify_failed", "下载文件 SHA-256 完整性校验失败，已自动清除损坏文件。")
		return
	}
	if ctx.Err() != nil {
		_ = os.Remove(partPath)
		u.cancelState()
		return
	}
	if err := os.Rename(partPath, finalPath); err != nil {
		_ = os.Remove(partPath)
		u.failDownload("update_download_failed", "无法提交已下载的更新文件。")
		return
	}

	u.mu.Lock()
	u.status.State = UpdateStateReadyToInstall
	u.status.DownloadedPath = finalPath
	u.status.VerifiedSHA256 = actualHash
	u.status.BytesDownloaded = written
	if u.status.TotalBytes == 0 {
		u.status.TotalBytes = written
	}
	u.status.ProgressPercent = 100
	u.status.ErrorCode = ""
	u.status.Error = ""
	u.mu.Unlock()
	u.emit(u.Snapshot())
}

func (u *updateManager) CancelDownload() UpdateStatusSnapshot {
	u.mu.Lock()
	cancel := u.downloadCancel
	done := u.downloadDone
	u.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
	return u.Snapshot()
}

func (u *updateManager) Shutdown() {
	u.mu.Lock()
	autoCancel := u.autoCancel
	u.autoCancel = nil
	u.mu.Unlock()
	if autoCancel != nil {
		autoCancel()
	}
	u.autoWG.Wait()
	u.CancelDownload()
}

func (u *updateManager) failCheck(code, msg string) UpdateStatusSnapshot {
	u.mu.Lock()
	u.status.State = UpdateStateFailed
	u.status.LastCheckedMs = time.Now().UnixMilli()
	u.status.ErrorCode = code
	u.status.Error = msg
	u.mu.Unlock()
	snap := u.Snapshot()
	u.emit(snap)
	return snap
}

func (u *updateManager) failDownload(code, msg string) UpdateStatusSnapshot {
	u.mu.Lock()
	u.status.State = UpdateStateFailed
	u.status.ErrorCode = code
	u.status.Error = msg
	u.mu.Unlock()
	snap := u.Snapshot()
	u.emit(snap)
	return snap
}

func (u *updateManager) cancelCheckState() UpdateStatusSnapshot {
	u.mu.Lock()
	u.status.State = UpdateStateCancelled
	u.status.ErrorCode = "cancelled"
	u.status.Error = "更新检查已取消。"
	u.mu.Unlock()
	snap := u.Snapshot()
	u.emit(snap)
	return snap
}

func (u *updateManager) cancelState() UpdateStatusSnapshot {
	u.mu.Lock()
	u.status.State = UpdateStateCancelled
	u.status.ErrorCode = "cancelled"
	u.status.Error = "更新下载已取消。"
	u.mu.Unlock()
	snap := u.Snapshot()
	u.emit(snap)
	return snap
}

func (u *updateManager) emit(snap UpdateStatusSnapshot) {
	u.service.emitEvent(ControlEvent{
		Type:        EventUpdateStateChanged,
		TimestampMs: time.Now().UnixMilli(),
		Payload:     snap,
	})
}

func truncateNotes(notes string, maxBytes int) string {
	trimmed := strings.TrimSpace(notes)
	if len(trimmed) <= maxBytes {
		return trimmed
	}
	for maxBytes > 0 && !utf8.RuneStart(trimmed[maxBytes]) {
		maxBytes--
	}
	return trimmed[:maxBytes] + "..."
}
