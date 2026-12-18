package storage

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/deadblue/elevengo"
	eerrors "github.com/deadblue/elevengo/lowlevel/errors"
	lltypes "github.com/deadblue/elevengo/lowlevel/types"
	"github.com/deadblue/elevengo/option"
	"github.com/deadblue/elevengo/plugin"
)

const (
	p115MinInterval  = time.Second
	p115RiskCooldown = 30 * time.Minute
)

// One engine's foreground requests, scheduled jobs and offline watcher use the
// same lane. The slot protects both the SDK (including its cookie jar) and the
// interval between individual HTTP requests made inside a single SDK method.
type p115Gate struct {
	slot            chan struct{}
	interval        time.Duration
	next, nextWrite time.Time
	pauseUntil      time.Time
	cause           error
}

func newP115Gate() *p115Gate {
	return &p115Gate{slot: make(chan struct{}, 1), interval: p115MinInterval}
}

func (g *p115Gate) check() error {
	if time.Now().Before(g.pauseUntil) {
		return &StopRunError{Message: "115 已暂停请求至 " + g.pauseUntil.Format(time.RFC3339), Err: g.cause}
	}
	return nil
}

func (g *p115Gate) pause(until time.Time, cause error) {
	if until.After(g.pauseUntil) {
		g.pauseUntil, g.cause = until, cause
	}
}

// The SDK calls Do with context.Background for most operations and retries
// net.Error timeouts indefinitely. Bind the caller's context under the slot,
// and always wrap failures so a timed-out POST is never submitted again.
type p115HTTP struct {
	base    plugin.HttpClient
	gate    *p115Gate
	ctx     context.Context
	lastErr error
}

func (h *p115HTTP) Jar() http.CookieJar {
	switch client := h.base.(type) {
	case *http.Client:
		return client.Jar
	case plugin.HttpClientWithJar:
		return client.Jar()
	}
	return nil
}

type p115UserAgentCtxKey struct{}

// WithP115UserAgent returns a context carrying a per-request User-Agent override for p115HTTP.
func WithP115UserAgent(ctx context.Context, ua string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, p115UserAgentCtxKey{}, strings.TrimSpace(ua))
}

func p115UserAgentFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	ua, _ := ctx.Value(p115UserAgentCtxKey{}).(string)
	return strings.TrimSpace(ua)
}

func (h *p115HTTP) Do(req *http.Request) (*http.Response, error) {
	g := h.gate
	if err := g.check(); err != nil {
		return nil, err
	}
	write := req.Method != http.MethodGet && req.Method != http.MethodHead
	next := g.next
	if write && g.nextWrite.After(next) {
		next = g.nextWrite
	}
	if wait := time.Until(next); wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-h.ctx.Done():
		case <-timer.C:
		}
	}
	if err := h.ctx.Err(); err != nil {
		return nil, wrapStopRun("115 请求已取消或超时", err)
	}
	outReq := req.WithContext(h.ctx)
	if ua := p115UserAgentFromContext(h.ctx); ua != "" {
		outReq = req.Clone(h.ctx)
		outReq.Header.Set("User-Agent", ua)
	}
	resp, err := h.base.Do(outReq)
	now := time.Now()
	g.next = now.Add(g.interval)
	if write {
		g.nextWrite = now.Add(3 * g.interval)
	}
	if err != nil {
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err // Avoid returning signed URLs in logs.
		}
		h.lastErr = wrapStopRun("115 网络请求失败", err)
		return nil, h.lastErr
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp, nil
	}
	resp.Body.Close()
	code := resp.StatusCode
	h.lastErr = &StopRunError{Message: fmt.Sprintf("115 HTTP %d", code)}
	if code == http.StatusUnauthorized {
		h.lastErr = wrapStopRun("115 HTTP 401", eerrors.ErrNotLogin)
	}
	if retry := resp.Header.Get("Retry-After"); retry != "" || code == 403 || code == 405 || code == 429 || code == 509 {
		until := now.Add(p115RiskCooldown)
		if secs, err := strconv.ParseUint(strings.TrimSpace(retry), 10, 32); err == nil {
			if t := now.Add(time.Duration(secs) * time.Second); t.After(until) {
				until = t
			}
		} else if t, err := http.ParseTime(retry); err == nil && t.After(until) {
			until = t
		}
		g.pause(until, h.lastErr)
	}
	return nil, h.lastErr
}

// OpenDownload gates the proxy request through response headers. The stream
// keeps the browser's context and can outlive the SDK operation timeout.
func (c *P115Client) OpenDownload(client *http.Client, req *http.Request) (*http.Response, error) {
	gate := c.http.gate
	select {
	case <-req.Context().Done():
		return nil, req.Context().Err()
	case gate.slot <- struct{}{}:
	}
	defer func() { <-gate.slot }()
	download := p115HTTP{base: client, gate: gate, ctx: req.Context()}
	resp, err := download.Do(req)
	if paused := gate.check(); paused != nil {
		return nil, paused
	}
	return resp, err
}

func cloudRiskMessage(msg string) bool {
	msg = strings.ToLower(msg)
	for _, hint := range []string{"风控", "频繁", "验证码", "限流", "访问受限", "请求过多", "操作过快", "too many requests", "rate limit", "captcha", "ip abnormal", "http 429"} {
		if strings.Contains(msg, hint) {
			return true
		}
	}
	return false
}

func (c *P115Client) handleError(err error) error {
	if err == nil {
		return nil
	}
	var apiErr *eerrors.ApiError
	now := time.Now()
	switch {
	case errors.Is(err, eerrors.ErrNotLogin), errors.Is(err, eerrors.ErrCredentialInvalid), errors.Is(err, eerrors.ErrSessionExited), errors.Is(err, eerrors.ErrLoginTwoStepVerify):
		c.agent = nil
		c.verifiedAt = time.Time{}
		c.authRetry = now.Add(5 * time.Minute)
		c.authErr = err
		return wrapStopRun("115 凭据失效，请检查 Cookie", err)
	case errors.Is(err, eerrors.ErrCaptchaRequired), errors.Is(err, eerrors.ErrIPAbnormal),
		errors.As(err, &apiErr) && (apiErr.Code == 429 || cloudRiskMessage(apiErr.Message)):
		c.http.gate.pause(now.Add(p115RiskCooldown), err)
	case c.http.lastErr != nil && !errors.Is(c.http.ctx.Err(), context.Canceled):
		c.http.gate.pause(now.Add(30*time.Second), c.http.lastErr)
	}
	if paused := c.http.gate.check(); paused != nil {
		return paused
	}
	return err
}

// The SDK constructor looks up an app version and CredentialImport calls
// UploadInfo. Both must run lazily with the same protection as ordinary work.
func (c *P115Client) ensureSession() error {
	if c.agent != nil {
		return nil
	}
	agent := elevengo.New(&c.opts)
	// New suppresses version lookup errors. Do not follow a failed request
	// with a credential import.
	if c.http.lastErr != nil {
		return c.http.lastErr
	}
	if err := c.http.ctx.Err(); err != nil {
		return wrapStopRun("115 请求已取消或超时", err)
	}
	if agent.LowlevelParams().AppVer == "" {
		err := errors.New("115 版本查询失败，请稍后重试")
		c.http.gate.pause(time.Now().Add(p115RiskCooldown), err)
		return err
	}
	if err := agent.CredentialImport(c.cred); err != nil {
		return wrapStopRun("115 凭证导入失败", err)
	}
	c.agent = agent
	c.verifiedAt = time.Now() // CredentialImport already performed an authenticated request.
	return nil
}

func runP115WithContext[T any](ctx context.Context, c *P115Client, fn func() (T, error)) (T, error) {
	var zero T
	callCtx, cancel := withTimeoutCap(ctx, p115DefaultOpTimeout)
	defer cancel()
	select {
	case <-callCtx.Done():
		return zero, wrapStopRun("115 请求已取消或超时", callCtx.Err())
	case c.http.gate.slot <- struct{}{}:
	}
	if err := c.http.gate.check(); err != nil {
		<-c.http.gate.slot
		return zero, err
	}
	if time.Now().Before(c.authRetry) {
		<-c.http.gate.slot
		return zero, &StopRunError{Message: "115 凭据不可用，请检查 Cookie", Err: c.authErr}
	}

	type opResult struct {
		val T
		err error
	}
	done := make(chan opResult, 1)
	go func() {
		defer func() {
			// elevengo v0.7.8 Get shadows the send error, so a failed GET
			// can panic on a nil body. Preserve the actual failure and timeout.
			if recover() != nil {
				var err error
				switch {
				case callCtx.Err() != nil:
					err = wrapStopRun("115 请求已取消或超时", callCtx.Err())
				case c.http.lastErr != nil:
					err = c.handleError(c.http.lastErr)
				default:
					err = &StopRunError{Message: "115 返回数据异常，已暂停请求"}
					c.http.gate.pause(time.Now().Add(p115RiskCooldown), err)
				}
				done <- opResult{err: err}
			}
			c.http.ctx = nil
			<-c.http.gate.slot
		}()
		sessionCtx := callCtx
		if p115UserAgentFromContext(callCtx) != "" {
			sessionCtx = WithP115UserAgent(callCtx, "")
		}
		c.http.ctx, c.http.lastErr = sessionCtx, nil
		var v T
		err := c.ensureSession()
		if err == nil {
			c.http.ctx = callCtx
			v, err = fn()
		}
		done <- opResult{val: v, err: c.handleError(err)}
	}()

	select {
	case <-callCtx.Done():
		return zero, wrapStopRun("115 请求已取消或超时", callCtx.Err())
	case r := <-done:
		return r.val, r.err
	}
}

func (c *P115Client) exec(ctx context.Context, fn func() error) error {
	_, err := runP115WithContext(ctx, c, func() (struct{}, error) {
		return struct{}{}, fn()
	})
	return err
}

// P115Client holds one credential's SDK session, isolated from other engines.
type P115Client struct {
	uploadSlot chan struct{}
	cred       *elevengo.Credential
	opts       option.AgentOptions
	http       p115HTTP
	agent      *elevengo.Agent
	authRetry  time.Time
	authErr    error
	verifiedAt time.Time

	directURLCache *DirectURLCache
	pickCodeMu     sync.RWMutex
	pickCodeCache  map[string]string
	pickCodeOrder  []string

	fileGetFn      func(ctx context.Context, fileID string) (elevengo.File, error)
	downloadSpecFn func(ctx context.Context, pickCode string) (lltypes.DownloadResult, error)
}
