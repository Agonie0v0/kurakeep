package translator

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	googleDefaultURL = "https://translate.googleapis.com/translate_a/single"
	googleUserAgent  = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

var (
	googleDefaultURLs        = []string{googleDefaultURL, "https://translate.google.com/translate_a/single"}
	googleRetryDelays        = []time.Duration{500 * time.Millisecond, 1200 * time.Millisecond}
	googleDefaultMinInterval = 300 * time.Millisecond
)

func (t *Translator) waitGooglePace(ctx context.Context) error {
	interval := t.googleMinInterval
	if interval <= 0 {
		return nil
	}
	for {
		t.googleMu.Lock()
		now := time.Now()
		var wait time.Duration
		if !t.googleLast.IsZero() {
			if elapsed := now.Sub(t.googleLast); elapsed < interval {
				wait = interval - elapsed
			}
		}
		if wait <= 0 {
			t.googleLast = now
			t.googleMu.Unlock()
			return nil
		}
		t.googleMu.Unlock()

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return t.errorf("google", "request failed: %v", ctx.Err())
		case <-timer.C:
		}
	}
}

func isGoogleRetryableErr(err error) bool {
	if err == nil {
		return false
	}
	_, rest, ok := strings.Cut(err.Error(), "translator: google: HTTP ")
	if !ok || len(rest) < 4 || rest[3] != ':' {
		return false
	}
	code, convErr := strconv.Atoi(rest[:3])
	if convErr != nil {
		return false
	}
	return code == http.StatusTooManyRequests || (code >= 500 && code <= 599)
}

func (t *Translator) google(ctx context.Context, text string) (string, error) {
	const name = "google"
	customBase := strings.TrimSpace(t.opts.BaseURL)
	var endpoints []string
	if customBase != "" {
		endpoints = []string{customBase}
	} else if len(googleDefaultURLs) > 0 {
		endpoints = googleDefaultURLs
	} else {
		endpoints = []string{googleDefaultURL}
	}

	var body []byte
	for attempt := 0; ; attempt++ {
		if err := t.waitGooglePace(ctx); err != nil {
			return "", err
		}
		base := endpoints[attempt%len(endpoints)]
		u, err := url.Parse(base)
		if err != nil {
			return "", t.errorf(name, "bad base url: %v", err)
		}
		q := u.Query()
		q.Set("client", "gtx")
		q.Set("sl", t.sourceOrAuto())
		q.Set("tl", t.opts.TargetLang)
		q.Set("dt", "t")
		q.Set("q", text)
		u.RawQuery = q.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return "", t.errorf(name, "bad request: %v", err)
		}
		req.Header.Set("User-Agent", googleUserAgent)
		req.Header.Set("Accept", "application/json, text/plain, */*")
		req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
		body, err = t.do(req, name)
		if err == nil {
			break
		}
		if attempt < len(googleRetryDelays) && isGoogleRetryableErr(err) {
			delay := googleRetryDelays[attempt]
			if delay > 0 {
				timer := time.NewTimer(delay)
				select {
				case <-ctx.Done():
					timer.Stop()
					return "", t.errorf(name, "request failed: %v", ctx.Err())
				case <-timer.C:
				}
			} else if ctxErr := ctx.Err(); ctxErr != nil {
				return "", t.errorf(name, "request failed: %v", ctxErr)
			}
			continue
		}
		if strings.Contains(err.Error(), "HTTP 429:") {
			return "", t.errorf(name, "HTTP 429: Google 限流或触发风控（共享代理节点 IP 常见，请切换代理节点或改用其他翻译服务）")
		}
		return "", err
	}

	var root []any
	if err := json.Unmarshal(body, &root); err != nil || len(root) == 0 {
		return "", t.errorf(name, "decode response: %s", snippet(body))
	}
	segs, _ := root[0].([]any)
	var sb strings.Builder
	for _, s := range segs {
		arr, _ := s.([]any)
		if len(arr) == 0 {
			continue
		}
		if str, ok := arr[0].(string); ok {
			sb.WriteString(str)
		}
	}
	out := strings.TrimSpace(sb.String())
	if out == "" {
		return "", t.errorf(name, "empty response: %s", snippet(body))
	}
	return out, nil
}
