// Package translator 提供可插拔的机器翻译能力（openai / deepl / deeplx / google / custom）。
package translator

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	kindTitle   = "title"
	kindSummary = "summary"
	kindRaw     = "raw"

	maxBodyBytes = 4 << 20
	maxSnippet   = 300
)

// Options 翻译器配置。
type Options struct {
	Enabled          bool
	Provider         string // openai|deepl|deeplx|google|custom
	BaseURL          string
	APIKey           string
	Model            string
	SourceLang       string
	TargetLang       string // 默认 zh-CN
	TranslateTitle   bool
	TranslateSummary bool
	TimeoutSec       int // 默认 15
	ProxyURL         string
	PreserveActors   bool
	Glossary         map[string]string
	CacheTTL         time.Duration // 默认 24h

	CustomMethod       string
	CustomBodyTemplate string
	CustomHeaders      map[string]string
	CustomResponsePath string // 点路径，如 data.translated_text

	HTTPClient *http.Client // 测试可注入
}

// Translator 翻译器，并发安全。
type Translator struct {
	opts              Options
	client            *http.Client
	initErr           error
	cache             *cache
	googleMu          sync.Mutex
	googleLast        time.Time
	googleMinInterval time.Duration
}

// New 创建翻译器并填充默认值。
func New(opts Options) *Translator {
	opts.Provider = strings.ToLower(strings.TrimSpace(opts.Provider))
	if opts.Provider == "" {
		opts.Provider = "openai"
	}
	if strings.TrimSpace(opts.TargetLang) == "" {
		opts.TargetLang = "zh-CN"
	}
	if opts.TimeoutSec <= 0 {
		opts.TimeoutSec = 15
	}
	if opts.CacheTTL <= 0 {
		opts.CacheTTL = 24 * time.Hour
	}
	t := &Translator{opts: opts, cache: newCache(opts.CacheTTL, 2048)}
	t.client = opts.HTTPClient
	if t.client == nil {
		t.googleMinInterval = googleDefaultMinInterval
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.Proxy = nil
		if p := strings.TrimSpace(opts.ProxyURL); p != "" {
			u, err := url.Parse(p)
			if err != nil || u.Host == "" {
				t.initErr = fmt.Errorf("translator: invalid proxy url")
			} else {
				tr.Proxy = http.ProxyURL(u)
			}
		}
		t.client = &http.Client{Transport: tr, Timeout: time.Duration(opts.TimeoutSec) * time.Second}
	}
	return t
}

// Enabled 是否启用翻译。
func (t *Translator) Enabled() bool { return t != nil && t.opts.Enabled }

// TranslateTitle 翻译标题；未启用/开关关闭/空文本/已是中文时原样返回。
func (t *Translator) TranslateTitle(ctx context.Context, text string, actors []string) (string, error) {
	if !t.Enabled() || !t.opts.TranslateTitle {
		return text, nil
	}
	return t.run(ctx, kindTitle, text, actors, true)
}

// TranslateSummary 翻译简介；规则同 TranslateTitle。
func (t *Translator) TranslateSummary(ctx context.Context, text string, actors []string) (string, error) {
	if !t.Enabled() || !t.opts.TranslateSummary {
		return text, nil
	}
	return t.run(ctx, kindSummary, text, actors, true)
}

// Translate 原始翻译（不检查标题/简介开关，不做中文跳过，不保护演员名，仅应用术语表）。
func (t *Translator) Translate(ctx context.Context, text string) (string, error) {
	if !t.Enabled() || strings.TrimSpace(text) == "" {
		return text, nil
	}
	return t.run(ctx, kindRaw, text, nil, false)
}

func (t *Translator) run(ctx context.Context, kind, text string, actors []string, skipCJK bool) (string, error) {
	if strings.TrimSpace(text) == "" {
		return text, nil
	}
	if skipCJK && t.targetIsChinese() && alreadyChinese(text) {
		return text, nil
	}
	if t.initErr != nil {
		return "", t.initErr
	}
	key := t.cache.key(t.opts.Provider, t.opts.TargetLang, kind, text)
	if v, ok := t.cache.get(key); ok {
		return v, nil
	}
	out, err := t.translateProtected(ctx, kind, text, actors)
	if err != nil {
		return "", err
	}
	t.cache.set(key, out)
	return out, nil
}

func (t *Translator) targetIsChinese() bool {
	return strings.HasPrefix(strings.ToLower(t.opts.TargetLang), "zh")
}

// alreadyChinese 文本以汉字为主且不含假名时视为中文。
func alreadyChinese(s string) bool {
	han, letters := 0, 0
	for _, r := range s {
		switch {
		case unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r):
			return false
		case unicode.Is(unicode.Han, r):
			han++
			letters++
		case unicode.IsLetter(r):
			letters++
		}
	}
	return han > 0 && han*2 >= letters
}

func hasExcessiveJapaneseKana(s string) bool {
	cleaned := restoreRe.ReplaceAllString(s, "")
	hiragana, katakana, han, letters := 0, 0, 0, 0
	for _, r := range cleaned {
		switch {
		case unicode.Is(unicode.Hiragana, r):
			hiragana++
			letters++
		case unicode.Is(unicode.Katakana, r):
			katakana++
			letters++
		case unicode.Is(unicode.Han, r):
			han++
			letters++
		case unicode.IsLetter(r):
			letters++
		}
	}
	// Hiragana >= 3 is a strong indicator of untranslated Japanese sentences or LLM replies.
	if hiragana >= 3 {
		return true
	}
	if hiragana+katakana < 3 {
		return false
	}
	// Allow katakana proper nouns (e.g. マリア / アリス / エスワン) inside Chinese translations
	// when Chinese Han characters are present, katakana count < 8, and kana ratio <= 25%.
	if han == 0 || katakana >= 8 || letters == 0 {
		return true
	}
	return (hiragana+katakana)*4 > letters
}

// ValidateOutput checks translated text for residual Japanese kana (when translating into Chinese)
// and abnormally verbose responses (e.g. LLM conversational replies or refusals).
func ValidateOutput(targetLang, original, translated string) error {
	return validateOutputParts(targetLang, original, translated, original, translated)
}

func validateOutputParts(targetLang, origSrc, preRestoreOut, fullSrc, finalOut string) error {
	src := strings.TrimSpace(origSrc)
	out := strings.TrimSpace(preRestoreOut)
	fullOut := strings.TrimSpace(finalOut)
	if src == "" || out == "" || fullOut == "" {
		return nil
	}
	targetZh := strings.HasPrefix(strings.ToLower(strings.TrimSpace(targetLang)), "zh")
	if targetZh && !alreadyChinese(src) {
		if hasExcessiveJapaneseKana(out) {
			return errors.New("译文仍包含大量日文假名，接口可能忽略了翻译指令或返回了对话回复")
		}
	}
	srcRunes := utf8.RuneCountInString(strings.TrimSpace(fullSrc))
	outRunes := utf8.RuneCountInString(fullOut)
	if (srcRunes <= 30 && outRunes >= 80 && outRunes > srcRunes*4) ||
		(srcRunes > 30 && srcRunes <= 100 && outRunes >= 250 && outRunes > srcRunes*4) {
		return errors.New("返回内容异常冗长，模型可能将原文当成了对话提问或触发了拒答")
	}
	return nil
}

// ---------- 占位符保护（演员名 / 术语表） ----------

type protEntry struct {
	token   string
	find    string
	replace string
	fold    bool // 大小写不敏感（术语表）
}

var restoreRe = regexp.MustCompile(`(?i)(?:⟦|【|\[|《|「)\s*([AGＡＧ])\s*([0-9０-９]+)\s*(?:⟧|】|\]|》|」)`)

func normalizePlaceholderToken(kind, num string) string {
	var k byte
	switch strings.ToUpper(kind) {
	case "A", "Ａ":
		k = 'A'
	case "G", "Ｇ":
		k = 'G'
	default:
		return ""
	}
	var sb strings.Builder
	sb.Grow(len(num) + 8)
	sb.WriteString("⟦")
	sb.WriteByte(k)
	for _, r := range num {
		if r >= '０' && r <= '９' {
			r = '0' + (r - '０')
		}
		sb.WriteRune(r)
	}
	sb.WriteString("⟧")
	return sb.String()
}

func isActorSep(r rune) bool {
	if unicode.IsSpace(r) {
		return true
	}
	switch r {
	case '/', '／', '・', '·', '|', '｜', '-', '－', '—', '–', ',', '、', '，':
		return true
	}
	return false
}

func matchOpenBracket(r rune) (rune, bool) {
	switch r {
	case '[':
		return ']', true
	case '【':
		return '】', true
	case '(':
		return ')', true
	case '（':
		return '）', true
	case '「':
		return '」', true
	case '『':
		return '』', true
	}
	return 0, false
}

func matchCloseBracket(r rune) (rune, bool) {
	switch r {
	case ']':
		return '[', true
	case '】':
		return '【', true
	case ')':
		return '(', true
	case '）':
		return '（', true
	case '」':
		return '「', true
	case '』':
		return '『', true
	}
	return 0, false
}

func hasMeaningfulCore(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return true
		}
	}
	return false
}

func skipSpacesLeft(s string, i int) int {
	for i < len(s) {
		r, sz := utf8.DecodeRuneInString(s[i:])
		if !unicode.IsSpace(r) {
			break
		}
		i += sz
	}
	return i
}

func skipActorSepsLeft(s string, i int) int {
	for i < len(s) {
		r, sz := utf8.DecodeRuneInString(s[i:])
		if !isActorSep(r) {
			break
		}
		i += sz
	}
	return i
}

func skipSpacesRight(s string, j int) int {
	for j > 0 {
		r, sz := utf8.DecodeLastRuneInString(s[:j])
		if !unicode.IsSpace(r) {
			break
		}
		j -= sz
	}
	return j
}

func skipActorSepsRight(s string, j int) int {
	for j > 0 {
		r, sz := utf8.DecodeLastRuneInString(s[:j])
		if !isActorSep(r) {
			break
		}
		j -= sz
	}
	return j
}

func stripLeadingActor(s, actor string) (int, bool) {
	i := skipSpacesLeft(s, 0)
	if i >= len(s) {
		return 0, false
	}
	if r, sz := utf8.DecodeRuneInString(s[i:]); r != utf8.RuneError {
		if closeB, ok := matchOpenBracket(r); ok {
			pos := skipSpacesLeft(s, i+sz)
			if strings.HasPrefix(s[pos:], actor) {
				pos = skipSpacesLeft(s, pos+len(actor))
				if cr, csz := utf8.DecodeRuneInString(s[pos:]); cr == closeB {
					return skipActorSepsLeft(s, pos+csz), true
				}
			}
		}
	}
	if !strings.HasPrefix(s[i:], actor) {
		return 0, false
	}
	pos := i + len(actor)
	if pos == len(s) {
		return pos, true
	}
	nr, _ := utf8.DecodeRuneInString(s[pos:])
	if isActorSep(nr) {
		return skipActorSepsLeft(s, pos), true
	}
	if _, isOpen := matchOpenBracket(nr); isOpen {
		return pos, true
	}
	return 0, false
}

func stripTrailingActor(s, actor string) (int, bool) {
	j := skipSpacesRight(s, len(s))
	if j <= 0 {
		return len(s), false
	}
	if r, sz := utf8.DecodeLastRuneInString(s[:j]); r != utf8.RuneError {
		if openB, ok := matchCloseBracket(r); ok {
			pos := skipSpacesRight(s, j-sz)
			if strings.HasSuffix(s[:pos], actor) {
				pos = skipSpacesRight(s, pos-len(actor))
				if or, osz := utf8.DecodeLastRuneInString(s[:pos]); or == openB {
					return skipActorSepsRight(s, pos-osz), true
				}
			}
		}
	}
	if !strings.HasSuffix(s[:j], actor) {
		return len(s), false
	}
	pos := j - len(actor)
	if pos == 0 {
		return 0, true
	}
	pr, _ := utf8.DecodeLastRuneInString(s[:pos])
	if isActorSep(pr) {
		return skipActorSepsRight(s, pos), true
	}
	if _, isClose := matchCloseBracket(pr); isClose {
		return pos, true
	}
	return len(s), false
}

// stripEdgeActors 剥离文本首尾独立出现的演员名（按长度降序，支持常见分隔符与成对括号）。
// 若剥离后剩余核心文本为空或仅剩标点/空白，则放弃剥离返回原文。
func stripEdgeActors(text string, actors []string) (prefix, core, suffix string) {
	seen := make(map[string]bool, len(actors))
	cleaned := make([]string, 0, len(actors))
	for _, a := range actors {
		a = strings.TrimSpace(a)
		if a == "" || seen[a] {
			continue
		}
		seen[a] = true
		cleaned = append(cleaned, a)
	}
	if len(cleaned) == 0 {
		return "", text, ""
	}
	sort.SliceStable(cleaned, func(i, j int) bool { return len(cleaned[i]) > len(cleaned[j]) })

	start, end := 0, len(text)
	for start < end {
		changed := false
		for _, a := range cleaned {
			if adv, ok := stripLeadingActor(text[start:end], a); ok && adv > 0 {
				start += adv
				changed = true
				break
			}
		}
		if changed {
			continue
		}
		for _, a := range cleaned {
			if newLen, ok := stripTrailingActor(text[start:end], a); ok && newLen < end-start {
				end = start + newLen
				changed = true
				break
			}
		}
		if !changed {
			break
		}
	}
	if start == 0 && end == len(text) {
		return "", text, ""
	}
	core = text[start:end]
	if !hasMeaningfulCore(core) {
		return "", text, ""
	}
	return text[:start], core, text[end:]
}

func (t *Translator) buildEntries(actors []string) []protEntry {
	var es []protEntry
	if t.opts.PreserveActors {
		seen := map[string]bool{}
		n := 0
		for _, a := range actors {
			a = strings.TrimSpace(a)
			if a == "" || seen[a] {
				continue
			}
			seen[a] = true
			n++
			es = append(es, protEntry{token: "⟦A" + strconv.Itoa(n) + "⟧", find: a, replace: a})
		}
	}
	n := 0
	for src, dst := range t.opts.Glossary {
		src = strings.TrimSpace(src)
		if src == "" {
			continue
		}
		n++
		es = append(es, protEntry{token: "⟦G" + strconv.Itoa(n) + "⟧", find: src, replace: dst, fold: true})
	}
	// 长词优先，避免短词截断长词
	sort.SliceStable(es, func(i, j int) bool { return len(es[i].find) > len(es[j].find) })
	return es
}

func isWordByte(b byte) bool {
	return b == '_' || (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func (e protEntry) regex() *regexp.Regexp {
	p := regexp.QuoteMeta(e.find)
	if isWordByte(e.find[0]) {
		p = `\b` + p
	}
	if isWordByte(e.find[len(e.find)-1]) {
		p += `\b`
	}
	if e.fold {
		p = "(?i)" + p
	}
	return regexp.MustCompile(p)
}

// protect 将命中的词替换为占位符，返回处理后文本及实际使用的条目。
func protect(text string, es []protEntry) (string, []protEntry) {
	var used []protEntry
	for _, e := range es {
		re := e.regex()
		if !re.MatchString(text) {
			continue
		}
		text = re.ReplaceAllLiteralString(text, e.token)
		used = append(used, e)
	}
	return text, used
}

// restore 还原占位符；若有占位符丢失返回 ok=false。
func restore(text string, used []protEntry) (string, bool) {
	byToken := make(map[string]string, len(used))
	for _, e := range used {
		byToken[e.token] = e.replace
	}
	found := map[string]bool{}
	out := restoreRe.ReplaceAllStringFunc(text, func(m string) string {
		sub := restoreRe.FindStringSubmatch(m)
		if len(sub) < 3 {
			return m
		}
		tok := normalizePlaceholderToken(sub[1], sub[2])
		if rep, ok := byToken[tok]; ok {
			found[tok] = true
			return rep
		}
		return m
	})
	for _, e := range used {
		if !found[e.token] {
			return out, false
		}
	}
	return out, true
}

func (t *Translator) translateProtected(ctx context.Context, kind, text string, actors []string) (string, error) {
	validate := kind == kindTitle || kind == kindSummary
	prefix, core, suffix := "", text, ""
	if t.opts.Provider != "openai" && t.opts.PreserveActors && len(actors) > 0 {
		prefix, core, suffix = stripEdgeActors(text, actors)
	}
	es := t.buildEntries(actors)
	if len(es) == 0 {
		out, err := t.callProvider(ctx, kind, core, false)
		if err != nil {
			return "", err
		}
		if validate {
			if vErr := ValidateOutput(t.opts.TargetLang, core, out); vErr != nil {
				return "", t.errorf(t.opts.Provider, "%v", vErr)
			}
		}
		return prefix + out + suffix, nil
	}
	masked, used := protect(core, es)
	if len(used) == 0 {
		out, err := t.callProvider(ctx, kind, core, false)
		if err != nil {
			return "", err
		}
		if validate {
			if vErr := ValidateOutput(t.opts.TargetLang, core, out); vErr != nil {
				return "", t.errorf(t.opts.Provider, "%v", vErr)
			}
		}
		return prefix + out + suffix, nil
	}
	out, err := t.callProvider(ctx, kind, masked, true)
	if err != nil {
		return "", err
	}
	if res, ok := restore(out, used); ok {
		if validate {
			if vErr := validateOutputParts(t.opts.TargetLang, core, out, core, res); vErr != nil {
				return "", t.errorf(t.opts.Provider, "%v", vErr)
			}
		}
		return prefix + res + suffix, nil
	}
	// 占位符丢失：放弃保护，直接翻译原文
	fallback, err := t.callProvider(ctx, kind, core, false)
	if err != nil {
		return "", err
	}
	if validate {
		if vErr := ValidateOutput(t.opts.TargetLang, core, fallback); vErr != nil {
			return "", t.errorf(t.opts.Provider, "%v", vErr)
		}
	}
	return prefix + fallback + suffix, nil
}

// ---------- 提供方分发与 HTTP ----------

func (t *Translator) callProvider(ctx context.Context, kind, text string, hasTokens bool) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(t.opts.TimeoutSec)*time.Second)
	defer cancel()
	switch t.opts.Provider {
	case "openai":
		return t.openai(ctx, kind, text, hasTokens)
	case "deepl":
		return t.deepl(ctx, text)
	case "deeplx":
		return t.deeplx(ctx, text)
	case "google":
		return t.google(ctx, text)
	case "custom":
		return t.custom(ctx, text)
	}
	return "", fmt.Errorf("translator: unknown provider %q", t.opts.Provider)
}

// scrub 去除错误信息中的 API Key、代理密码及敏感自定义请求头。
func (t *Translator) scrub(s string) string {
	if k := t.opts.APIKey; k != "" {
		s = strings.ReplaceAll(s, k, "***")
		s = strings.ReplaceAll(s, url.QueryEscape(k), "***")
	}
	if p := strings.TrimSpace(t.opts.ProxyURL); p != "" {
		if pu, err := url.Parse(p); err == nil && pu.User != nil {
			s = strings.ReplaceAll(s, pu.String(), pu.Redacted())
			s = strings.ReplaceAll(s, pu.User.String()+"@", "***@")
			if pw, ok := pu.User.Password(); ok && pw != "" {
				s = strings.ReplaceAll(s, pw, "***")
				s = strings.ReplaceAll(s, url.QueryEscape(pw), "***")
			}
		}
	}
	for k, v := range t.opts.CustomHeaders {
		if v == "" {
			continue
		}
		lk := strings.ToLower(strings.TrimSpace(k))
		if strings.Contains(lk, "authorization") || strings.Contains(lk, "api-key") ||
			strings.Contains(lk, "apikey") || strings.Contains(lk, "token") ||
			strings.Contains(lk, "cookie") || strings.Contains(lk, "secret") {
			s = strings.ReplaceAll(s, v, "***")
		}
	}
	return s
}

func (t *Translator) errorf(provider, format string, args ...any) error {
	return errors.New("translator: " + provider + ": " + t.scrub(fmt.Sprintf(format, args...)))
}

// do 发送请求并返回 2xx 响应体；非 2xx 返回带状态码和片段的错误。
func (t *Translator) do(req *http.Request, provider string) ([]byte, error) {
	resp, err := t.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // 不带 URL，避免泄露
		}
		return nil, t.errorf(provider, "request failed: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return nil, t.errorf(provider, "read body: %v", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, t.errorf(provider, "HTTP %d: %s", resp.StatusCode, snippet(body))
	}
	return body, nil
}

func (t *Translator) postJSON(ctx context.Context, provider, endpoint string, payload []byte, headers map[string]string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, t.errorf(provider, "bad request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return t.do(req, provider)
}

func snippet(b []byte) string {
	s := strings.Join(strings.Fields(string(b)), " ")
	if r := []rune(s); len(r) > maxSnippet {
		s = string(r[:maxSnippet]) + "..."
	}
	return s
}

func (t *Translator) sourceOrAuto() string {
	if s := strings.TrimSpace(t.opts.SourceLang); s != "" {
		return s
	}
	return "auto"
}

func langName(code string) string {
	switch strings.ToLower(code) {
	case "zh-cn", "zh", "zh-hans":
		return "Simplified Chinese"
	case "zh-tw", "zh-hk", "zh-hant":
		return "Traditional Chinese"
	case "en", "en-us", "en-gb":
		return "English"
	case "ja":
		return "Japanese"
	case "ko":
		return "Korean"
	}
	return code
}
