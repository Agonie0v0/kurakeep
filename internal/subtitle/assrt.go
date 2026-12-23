package subtitle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

const defaultAssrtBase = "https://api.assrt.net/v1"

// AssrtProvider 实现伪射手网（assrt.net）字幕 API v1。
type AssrtProvider struct {
	httpConfig
	Token     string
	MaxDetail int // 最多拉取详情数量，默认 5
}

// NewAssrtProvider 创建 AssrtProvider；baseURL 为空时使用官方 API 地址。
func NewAssrtProvider(token, baseURL string) *AssrtProvider {
	p := &AssrtProvider{Token: strings.TrimSpace(token)}
	p.BaseURL = baseURL
	return p
}

func (p *AssrtProvider) Name() string { return "assrt" }

func (p *AssrtProvider) base() string {
	if p.BaseURL == "" {
		return defaultAssrtBase
	}
	return strings.TrimRight(p.BaseURL, "/")
}

type assrtLang struct {
	Desc     string          `json:"desc"`
	LangList map[string]bool `json:"langlist"`
}

type assrtFile struct {
	F   string `json:"f"`
	URL string `json:"url"`
	S   string `json:"s"`
}

type assrtSub struct {
	ID         json.Number `json:"id"`
	NativeName string      `json:"native_name"`
	VideoName  string      `json:"videoname"`
	Filename   string      `json:"filename"`
	Subtype    string      `json:"subtype"`
	URL        string      `json:"url"`
	DownCount  json.Number `json:"down_count"`
	Lang       assrtLang   `json:"lang"`
	FileList   []assrtFile `json:"filelist"`
}

type assrtResp struct {
	Status int    `json:"status"`
	ErrMsg string `json:"errmsg"`
	Sub    struct {
		Subs json.RawMessage `json:"subs"`
	} `json:"sub"`
}

func parseAssrtSubs(raw json.RawMessage) ([]assrtSub, error) {
	trim := bytes.TrimSpace(raw)
	if len(trim) == 0 || bytes.Equal(trim, []byte("null")) || bytes.Equal(trim, []byte("{}")) {
		return nil, nil
	}
	var subs []assrtSub
	dec := json.NewDecoder(bytes.NewReader(trim))
	dec.UseNumber()
	if err := dec.Decode(&subs); err != nil {
		return nil, err
	}
	return subs, nil
}

func assrtInt(n json.Number) int {
	if n == "" {
		return 0
	}
	v, err := strconv.Atoi(strings.TrimSpace(n.String()))
	if err != nil {
		return 0
	}
	return v
}

func assrtResolveLang(l assrtLang, filename, title string) string {
	var codes []string
	add := func(c string) {
		for _, e := range codes {
			if e == c {
				return
			}
		}
		codes = append(codes, c)
	}
	if len(l.LangList) > 0 {
		if l.LangList["langchs"] {
			add("zh-Hans")
		}
		if l.LangList["langcht"] {
			add("zh-Hant")
		}
		if l.LangList["langjp"] {
			add("ja")
		}
		if l.LangList["langeng"] {
			add("en")
		}
		if l.LangList["langkor"] {
			add("ko")
		}
	}
	if len(codes) > 0 {
		return strings.Join(codes, "+")
	}
	if c := detectLangInText(l.Desc); c != "" {
		return c
	}
	if info := ParseSubtitleFile(filename); info.Lang != "" {
		return info.Lang
	}
	return detectLangInText(title)
}

func assrtFormat(filename, subtype string) string {
	if f := formatFromName(filename); f != "" {
		return f
	}
	low := strings.ToLower(subtype)
	switch {
	case strings.Contains(low, "srt"):
		return "srt"
	case strings.Contains(low, "ass"):
		return "ass"
	case strings.Contains(low, "ssa"):
		return "ssa"
	case strings.Contains(low, "vtt"):
		return "vtt"
	case strings.Contains(low, "zip"):
		return "zip"
	}
	return ""
}

func (p *AssrtProvider) searchOnce(ctx context.Context, q Query, searchText string) ([]Result, error) {
	v := url.Values{}
	v.Set("token", strings.TrimSpace(p.Token))
	v.Set("q", searchText)
	v.Set("is_file", "1")
	v.Set("cnt", "15")

	data, _, err := p.do(ctx, "GET", p.base()+"/sub/search?"+v.Encode(), nil, map[string]string{"Accept": "application/json"})
	if err != nil {
		return nil, err
	}
	var resp assrtResp
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("assrt: bad search JSON: %w", err)
	}
	if resp.Status != 0 {
		return nil, fmt.Errorf("assrt: api error %d: %s", resp.Status, resp.ErrMsg)
	}
	subs, err := parseAssrtSubs(resp.Sub.Subs)
	if err != nil {
		return nil, fmt.Errorf("assrt: bad subs list: %w", err)
	}

	type cand struct {
		sub   assrtSub
		score float64
	}
	var cands []cand
	for _, s := range subs {
		id := strings.TrimSpace(s.ID.String())
		if id == "" {
			continue
		}
		if !q.relevant(s.NativeName, s.VideoName, s.Filename) {
			continue
		}
		lang := assrtResolveLang(s.Lang, s.Filename, s.NativeName)
		if !q.langWanted(lang) {
			continue
		}
		title := s.NativeName
		if title == "" {
			title = s.VideoName
		}
		cands = append(cands, cand{
			sub:   s,
			score: scoreResult(q, title, s.Filename, lang, assrtInt(s.DownCount)),
		})
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].score != cands[j].score {
			return cands[i].score > cands[j].score
		}
		return assrtInt(cands[i].sub.DownCount) > assrtInt(cands[j].sub.DownCount)
	})

	max := p.MaxDetail
	if max <= 0 {
		max = 5
	}
	if len(cands) > max {
		cands = cands[:max]
	}

	var (
		out      []Result
		firstErr error
	)
	for _, c := range cands {
		id := strings.TrimSpace(c.sub.ID.String())
		dv := url.Values{}
		dv.Set("token", strings.TrimSpace(p.Token))
		dv.Set("id", id)
		ddata, _, derr := p.do(ctx, "GET", p.base()+"/sub/detail?"+dv.Encode(), nil, map[string]string{"Accept": "application/json"})
		if derr != nil {
			if firstErr == nil {
				firstErr = derr
			}
			continue
		}
		var dresp assrtResp
		if err := json.Unmarshal(ddata, &dresp); err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("bad detail JSON: %w", err)
			}
			continue
		}
		if dresp.Status != 0 {
			if firstErr == nil {
				firstErr = fmt.Errorf("detail api error %d: %s", dresp.Status, dresp.ErrMsg)
			}
			continue
		}
		dsubs, err := parseAssrtSubs(dresp.Sub.Subs)
		if err != nil || len(dsubs) == 0 {
			continue
		}
		d := dsubs[0]
		title := d.NativeName
		if title == "" {
			title = d.VideoName
		}
		if title == "" {
			title = c.sub.NativeName
		}
		downloads := assrtInt(d.DownCount)
		if downloads == 0 {
			downloads = assrtInt(c.sub.DownCount)
		}
		packLang := assrtResolveLang(d.Lang, d.Filename, title)
		if packLang == "" {
			packLang = assrtResolveLang(c.sub.Lang, d.Filename, title)
		}

		addedFromFiles := 0
		for idx, f := range d.FileList {
			if f.URL == "" || !archiveSubExts[extOf(baseName(f.F))] {
				continue
			}
			dl, rerr := p.resolve(p.base()+"/", f.URL)
			if rerr != nil {
				continue
			}
			fn := baseName(f.F)
			fLang := ParseSubtitleFile(fn).Lang
			if fLang == "" {
				fLang = detectLangInText(fn)
			}
			if fLang == "" {
				fLang = packLang
			}
			if !q.relevant(fn, title) || !q.langWanted(fLang) {
				continue
			}
			out = append(out, Result{
				Provider:    p.Name(),
				ID:          fmt.Sprintf("%s#%d", id, idx),
				Title:       title,
				Lang:        fLang,
				Filename:    fn,
				DownloadURL: dl,
				Downloads:   downloads,
				Score:       scoreResult(q, title, fn, fLang, downloads),
				Format:      assrtFormat(fn, d.Subtype),
			})
			addedFromFiles++
		}

		if addedFromFiles == 0 && d.URL != "" {
			dl, rerr := p.resolve(p.base()+"/", d.URL)
			if rerr != nil {
				continue
			}
			fn := d.Filename
			if fn == "" {
				fn = filenameFrom(nil, title+".srt", dl)
			}
			if !q.relevant(fn, title) || !q.langWanted(packLang) {
				continue
			}
			out = append(out, Result{
				Provider:    p.Name(),
				ID:          id,
				Title:       title,
				Lang:        packLang,
				Filename:    fn,
				DownloadURL: dl,
				Downloads:   downloads,
				Score:       scoreResult(q, title, fn, packLang, downloads),
				Format:      assrtFormat(fn, d.Subtype),
			})
		}
	}
	if len(out) == 0 && firstErr != nil {
		return nil, fmt.Errorf("assrt: %w", firstErr)
	}
	return out, nil
}

func (p *AssrtProvider) Search(ctx context.Context, q Query) ([]Result, error) {
	text := q.text()
	if text == "" {
		return nil, errors.New("assrt: empty query")
	}
	if strings.TrimSpace(p.Token) == "" {
		return nil, errors.New("assrt: token not configured")
	}
	out, err := p.searchOnce(ctx, q, text)
	if err != nil || len(out) > 0 {
		return out, err
	}
	if alt := q.fallbackVariant(text); alt != "" {
		return p.searchOnce(ctx, q, alt)
	}
	return out, nil
}

func (p *AssrtProvider) Download(ctx context.Context, r Result) ([]byte, string, error) {
	if strings.TrimSpace(r.DownloadURL) == "" {
		return nil, "", errors.New("assrt: result has no download URL")
	}
	link, err := p.resolve(p.base()+"/", r.DownloadURL)
	if err != nil {
		return nil, "", err
	}
	data, hdr, err := p.do(ctx, "GET", link, nil, map[string]string{"Accept": "*/*"})
	if err != nil {
		return nil, "", err
	}
	return data, filenameFrom(hdr, r.Filename, link), nil
}
