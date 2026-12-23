package artwork

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	_ "image/png"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/webp"
)

const (
	maxImageSide            = 12000
	maxImagePixels          = 64_000_000
	maxRedirects            = 5
	artworkBrowserUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

var lookupArtworkIP = net.DefaultResolver.LookupIPAddr

// Downloader 带 SSRF 防护的下载器。字段可在 NewDownloader 之后修改（需在并发使用之前）。
type Downloader struct {
	Client          *http.Client
	MaxImageBytes   int64
	MaxTrailerBytes int64
	Timeout         time.Duration // 图片超时，默认 30s
	TrailerTimeout  time.Duration // 预告片超时，默认 120s
	// AllowHosts 中的 host 或 host:port 绕过内网地址拦截。带端口的条目仅匹配该确切 host:port，
	// 不带端口的条目匹配该 host 的任意端口。主要用于测试。
	AllowHosts []string

	hasProxy bool
	proxyURL string
	proxyErr error
}

// ExtraImage 是一张已重新编码为 JPEG 的额外剧照。
type ExtraImage struct {
	Name          string // extrafanart-1.jpg（1 起始）
	Data          []byte
	Width, Height int
	SourceURL     string
}

// NewDownloader 创建默认配置的下载器：Client 使用 SSRF 防护的 Dialer，禁用环境代理。
func NewDownloader() *Downloader {
	d := &Downloader{
		MaxImageBytes:   20 << 20,
		MaxTrailerBytes: 200 << 20,
		Timeout:         30 * time.Second,
		TrailerTimeout:  120 * time.Second,
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	d.Client = &http.Client{Transport: &http.Transport{
		Proxy:                 nil,
		DialContext:           d.safeDial(dialer),
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
	}}
	return d
}

func validateArtworkProxy(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid proxy url: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, fmt.Errorf("unsupported proxy scheme %q", u.Scheme)
	}
	if u.Hostname() == "" {
		return nil, errors.New("proxy url has no host")
	}
	return u, nil
}

func redactArtworkProxyErr(msg, proxyURL string) string {
	if proxyURL == "" {
		return msg
	}
	if pu, err := url.Parse(proxyURL); err == nil && pu.User != nil {
		msg = strings.ReplaceAll(msg, pu.String(), pu.Redacted())
		msg = strings.ReplaceAll(msg, pu.User.String()+"@", "***@")
		if pw, ok := pu.User.Password(); ok && pw != "" {
			msg = strings.ReplaceAll(msg, pw, "***")
			msg = strings.ReplaceAll(msg, url.QueryEscape(pw), "***")
		}
	}
	return msg
}

// NewDownloaderWithProxy 创建支持显式代理的艺术图/预告片下载器。
// proxyURL 为空时退回默认无代理安全下载器；通过代理发送请求时仍在请求和重定向前执行目标主机及 DNS SSRF 校验。
func NewDownloaderWithProxy(proxyURL string) *Downloader {
	trimmed := strings.TrimSpace(proxyURL)
	if trimmed == "" {
		return NewDownloader()
	}
	d := &Downloader{
		MaxImageBytes:   20 << 20,
		MaxTrailerBytes: 200 << 20,
		Timeout:         30 * time.Second,
		TrailerTimeout:  120 * time.Second,
		hasProxy:        true,
		proxyURL:        trimmed,
	}
	pu, err := validateArtworkProxy(trimmed)
	if err != nil {
		d.proxyErr = err
		return d
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	d.Client = &http.Client{Transport: &http.Transport{
		Proxy:                 http.ProxyURL(pu),
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
	}}
	return d
}

var sharedDownloaderCache = struct {
	mu      sync.Mutex
	entries map[string]*Downloader
}{
	entries: make(map[string]*Downloader),
}

// SharedDownloaderForProxy 返回按 proxyURL 缓存复用的只读 Downloader（避免每请求重建连接池）。
func SharedDownloaderForProxy(proxyURL string) *Downloader {
	key := strings.TrimSpace(proxyURL)
	sharedDownloaderCache.mu.Lock()
	defer sharedDownloaderCache.mu.Unlock()
	if d, ok := sharedDownloaderCache.entries[key]; ok {
		return d
	}
	d := NewDownloaderWithProxy(key)
	if d.proxyErr == nil {
		if len(sharedDownloaderCache.entries) >= 16 {
			clear(sharedDownloaderCache.entries)
		}
		sharedDownloaderCache.entries[key] = d
	}
	return d
}

func (d *Downloader) allowed(host, port string) bool {
	host = strings.ToLower(host)
	for _, e := range d.AllowHosts {
		e = strings.ToLower(strings.TrimSpace(e))
		if e == "" {
			continue
		}
		if h, p, err := net.SplitHostPort(e); err == nil {
			if h == host && p == port {
				return true
			}
		} else if strings.Trim(e, "[]") == host {
			return true
		}
	}
	return false
}

var blockedPrefixes = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "240.0.0.0/4"} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

func blockedAddr(a netip.Addr) bool {
	if !a.IsValid() || a.Zone() != "" {
		return true
	}
	a = a.Unmap()
	if a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() ||
		a.IsInterfaceLocalMulticast() || a.IsUnspecified() || a.IsMulticast() {
		return true
	}
	for _, p := range blockedPrefixes {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

func blockedIP(ip net.IP) bool {
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	return blockedAddr(a)
}

func isLocalArtworkHost(lh string) bool {
	lh = strings.ToLower(strings.TrimSuffix(lh, "."))
	if lh == "" || !strings.Contains(lh, ".") {
		return true
	}
	return lh == "localhost" || strings.HasSuffix(lh, ".localhost") ||
		strings.HasSuffix(lh, ".local") || strings.HasSuffix(lh, ".internal") ||
		strings.HasSuffix(lh, ".localdomain") || strings.HasSuffix(lh, ".lan") ||
		strings.HasSuffix(lh, ".home.arpa")
}

// safeDial 先解析 DNS，校验所有结果 IP，再直接拨号到已校验的 IP（防 DNS rebinding）。
func (d *Downloader) safeDial(nd *net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if d.allowed(host, port) {
			return nd.DialContext(ctx, network, addr)
		}
		hostTrim := strings.ToLower(strings.TrimSuffix(host, "."))
		if a, perr := netip.ParseAddr(hostTrim); perr == nil {
			if blockedAddr(a) {
				return nil, fmt.Errorf("ssrf: address %s is blocked", host)
			}
			return nd.DialContext(ctx, network, net.JoinHostPort(a.Unmap().String(), port))
		}
		if isLocalArtworkHost(hostTrim) {
			return nil, fmt.Errorf("ssrf: host %q is not allowed", host)
		}
		ips, err := lookupArtworkIP(ctx, hostTrim)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("no addresses for %s", hostTrim)
		}
		var lastErr error
		for _, ia := range ips {
			if blockedIP(ia.IP) {
				// 任一解析结果为内网即整体拒绝
				return nil, fmt.Errorf("ssrf: %s resolves to blocked address %s", hostTrim, ia.IP)
			}
		}
		for _, ia := range ips {
			c, err := nd.DialContext(ctx, network, net.JoinHostPort(ia.IP.String(), port))
			if err == nil {
				return c, nil
			}
			lastErr = err
		}
		return nil, lastErr
	}
}

// checkURL 校验 URL：仅 http/https，无 userinfo，非本地域名，非内网字面量/带 zone IP；经代理请求时额外执行 fail-closed DNS 解析校验（AllowHosts 例外）。
func (d *Downloader) checkURL(ctx context.Context, u *url.URL) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("unsupported scheme %q", u.Scheme)
	}
	if u.User != nil {
		return errors.New("userinfo in url is not allowed")
	}
	host := u.Hostname()
	if host == "" {
		return errors.New("empty host")
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	if d.allowed(host, port) {
		return nil
	}
	lh := strings.ToLower(strings.TrimSuffix(host, "."))
	if a, perr := netip.ParseAddr(lh); perr == nil {
		if blockedAddr(a) {
			return fmt.Errorf("ssrf: address %s is blocked", host)
		}
		return nil
	}
	if isLocalArtworkHost(lh) {
		return fmt.Errorf("ssrf: host %q is not allowed", host)
	}
	if d.hasProxy {
		ips, err := lookupArtworkIP(ctx, lh)
		if err != nil {
			return fmt.Errorf("ssrf: dns lookup failed for %s: %w", host, err)
		}
		if len(ips) == 0 {
			return fmt.Errorf("ssrf: %s resolved to no address", host)
		}
		for _, ia := range ips {
			if blockedIP(ia.IP) {
				return fmt.Errorf("ssrf: %s resolves to blocked address %s", host, ia.IP)
			}
		}
	}
	return nil
}

func artworkRefererForURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	switch {
	case strings.Contains(host, "javbus"):
		return "https://www.javbus.com/"
	case strings.Contains(host, "jdbstatic"), strings.Contains(host, "javdb"):
		return "https://javdb.com/"
	case strings.Contains(host, "dmm.co.jp"), strings.Contains(host, "dmm.com"):
		return "https://www.dmm.co.jp/"
	case strings.Contains(host, "mgstage"):
		return "https://www.mgstage.com/"
	case strings.Contains(host, "avbase"):
		return "https://www.avbase.net/"
	case strings.Contains(host, "fc2.com"):
		return "https://adult.contents.fc2.com/"
	case u.Scheme != "" && u.Host != "":
		return u.Scheme + "://" + u.Host + "/"
	default:
		return ""
	}
}

func (d *Downloader) get(ctx context.Context, rawURL string, timeout time.Duration) (*http.Response, context.CancelFunc, error) {
	if d.proxyErr != nil {
		return nil, nil, d.proxyErr
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	if err := d.checkURL(ctx, u); err != nil {
		cancel()
		return nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	req.Header.Set("User-Agent", artworkBrowserUserAgent)
	req.Header.Set("Accept", "image/avif,image/webp,image/apng,image/*,*/*;q=0.8")
	if ref := artworkRefererForURL(u); ref != "" {
		req.Header.Set("Referer", ref)
	}
	client := http.Client{}
	if d.Client != nil {
		client = *d.Client
	}
	client.Timeout = 0 // 超时由 ctx 控制
	client.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) > maxRedirects {
			return fmt.Errorf("stopped after %d redirects", maxRedirects)
		}
		return d.checkURL(r.Context(), r.URL)
	}
	resp, err := client.Do(req)
	if err != nil {
		cancel()
		return nil, nil, errors.New(redactArtworkProxyErr(err.Error(), d.proxyURL))
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		cancel()
		return nil, nil, fmt.Errorf("unexpected status %s", resp.Status)
	}
	return resp, cancel, nil
}

func (d *Downloader) imageTimeout() time.Duration {
	if d.Timeout > 0 {
		return d.Timeout
	}
	return 30 * time.Second
}

// DownloadImage 下载并解码图片，返回解码后的图像与原始字节。
func (d *Downloader) DownloadImage(ctx context.Context, rawURL string) (image.Image, []byte, error) {
	limit := d.MaxImageBytes
	if limit <= 0 {
		limit = 20 << 20
	}
	resp, cancel, err := d.get(ctx, rawURL, d.imageTimeout())
	if err != nil {
		return nil, nil, err
	}
	defer cancel()
	defer resp.Body.Close()
	if resp.ContentLength > limit {
		return nil, nil, fmt.Errorf("image too large: %d > %d bytes", resp.ContentLength, limit)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(data)) > limit {
		return nil, nil, fmt.Errorf("image too large: exceeds %d bytes", limit)
	}
	img, err := DecodeImage(data)
	if err != nil {
		return nil, nil, err
	}
	return img, data, nil
}

// DecodeImage validates the content type and pixel budget before decoding image data.
func DecodeImage(data []byte) (image.Image, error) {
	head := data
	if len(head) > 512 {
		head = head[:512]
	}
	switch ct := http.DetectContentType(head); ct {
	case "image/jpeg", "image/png", "image/webp", "image/bmp":
	default:
		return nil, fmt.Errorf("unsupported content type %q", ct)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decode image config: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxImageSide || cfg.Height > maxImageSide ||
		int64(cfg.Width)*int64(cfg.Height) > maxImagePixels {
		return nil, fmt.Errorf("image dimensions %dx%d out of range", cfg.Width, cfg.Height)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decode image: %w", err)
	}
	return img, nil
}

// DownloadExtraFanart 按顺序下载额外剧照（去重、并发 ≤3、最多 max 张），重新编码为 JPEG，
// 命名为 extrafanart-1.jpg 起。失败项记入 errs。
func (d *Downloader) DownloadExtraFanart(ctx context.Context, urls []string, max int, minW, minH int) ([]ExtraImage, []error) {
	if max <= 0 {
		return nil, nil
	}
	seen := map[string]bool{}
	var uniq []string
	for _, u := range urls {
		u = strings.TrimSpace(u)
		if u == "" || seen[u] {
			continue
		}
		seen[u] = true
		uniq = append(uniq, u)
	}
	type result struct {
		img ExtraImage
		err error
	}
	var out []ExtraImage
	var errs []error
	const conc = 3
	for i := 0; i < len(uniq) && len(out) < max; i += conc {
		batch := uniq[i:minInt(i+conc, len(uniq))]
		res := make([]result, len(batch))
		var wg sync.WaitGroup
		for j, u := range batch {
			wg.Add(1)
			go func() {
				defer wg.Done()
				img, err := d.fetchExtra(ctx, u, minW, minH)
				res[j] = result{img, err}
			}()
		}
		wg.Wait()
		for _, r := range res {
			if r.err != nil {
				errs = append(errs, r.err)
				continue
			}
			if len(out) >= max {
				break
			}
			r.img.Name = fmt.Sprintf("extrafanart-%d.jpg", len(out)+1)
			out = append(out, r.img)
		}
	}
	return out, errs
}

func (d *Downloader) fetchExtra(ctx context.Context, u string, minW, minH int) (ExtraImage, error) {
	img, _, err := d.DownloadImage(ctx, u)
	if err != nil {
		return ExtraImage{}, fmt.Errorf("%s: %w", u, err)
	}
	b := img.Bounds()
	if b.Dx() < minW || b.Dy() < minH {
		return ExtraImage{}, fmt.Errorf("%s: image too small %dx%d < %dx%d", u, b.Dx(), b.Dy(), minW, minH)
	}
	flat := scaleCrop(img, b, b.Dx(), b.Dy()) // 去除 alpha，铺白底
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, flat, &jpeg.Options{Quality: defaultQuality}); err != nil {
		return ExtraImage{}, fmt.Errorf("%s: %w", u, err)
	}
	return ExtraImage{Data: buf.Bytes(), Width: b.Dx(), Height: b.Dy(), SourceURL: u}, nil
}

// DownloadTrailer 下载预告片并校验 MP4 ftyp / WebM(EBML) 魔数，返回数据与扩展名
// (.mp4/.webm/.mkv)。maxBytes<=0 时使用 MaxTrailerBytes。
func (d *Downloader) DownloadTrailer(ctx context.Context, rawURL string, maxBytes int64) ([]byte, string, error) {
	if maxBytes <= 0 {
		maxBytes = d.MaxTrailerBytes
	}
	if maxBytes <= 0 {
		maxBytes = 200 << 20
	}
	timeout := d.TrailerTimeout
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	urlExt := ""
	if u, err := url.Parse(strings.TrimSpace(rawURL)); err == nil {
		urlExt = strings.ToLower(path.Ext(u.Path))
	}
	if urlExt == ".m3u8" {
		return nil, "", errors.New("m3u8 playlists are not supported")
	}
	resp, cancel, err := d.get(ctx, rawURL, timeout)
	if err != nil {
		return nil, "", err
	}
	defer cancel()
	defer resp.Body.Close()
	if resp.ContentLength > maxBytes {
		return nil, "", fmt.Errorf("trailer too large: %d > %d bytes", resp.ContentLength, maxBytes)
	}
	ct := strings.ToLower(strings.TrimSpace(strings.SplitN(resp.Header.Get("Content-Type"), ";", 2)[0]))
	switch ct {
	case "video/mp4", "video/webm", "video/x-matroska":
	case "application/octet-stream":
		if urlExt != ".mp4" && urlExt != ".webm" && urlExt != ".mkv" {
			return nil, "", fmt.Errorf("octet-stream trailer needs .mp4/.webm/.mkv extension, got %q", urlExt)
		}
	default:
		return nil, "", fmt.Errorf("unsupported trailer content type %q", ct)
	}
	br := bufio.NewReaderSize(resp.Body, 4096)
	head, _ := br.Peek(64)
	ext, err := sniffVideo(head)
	if err != nil {
		return nil, "", err
	}
	data, err := io.ReadAll(io.LimitReader(br, maxBytes+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(data)) > maxBytes {
		return nil, "", fmt.Errorf("trailer too large: exceeds %d bytes", maxBytes)
	}
	return data, ext, nil
}

func sniffVideo(head []byte) (string, error) {
	if len(head) >= 12 && string(head[4:8]) == "ftyp" {
		return ".mp4", nil
	}
	if len(head) >= 4 && head[0] == 0x1A && head[1] == 0x45 && head[2] == 0xDF && head[3] == 0xA3 {
		if bytes.Contains(head, []byte("webm")) {
			return ".webm", nil
		}
		return ".mkv", nil
	}
	return "", errors.New("trailer is not a valid MP4/WebM/MKV file")
}
