package subtitle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

const defaultOpenSubtitlesBase = "https://api.opensubtitles.com/api/v1"

// OpenSubtitlesProvider 实现 OpenSubtitles REST v1。
// 下载需要用户 token：直接提供 Token，或提供 Username/Password 由 /login 换取。
type OpenSubtitlesProvider struct {
	httpConfig
	APIKey   string
	Username string
	Password string
	Token    string
}

// NewOpenSubtitlesProvider 创建 Provider；baseURL 为空时使用官方地址。
func NewOpenSubtitlesProvider(apiKey, baseURL string) *OpenSubtitlesProvider {
	p := &OpenSubtitlesProvider{APIKey: apiKey}
	p.BaseURL = baseURL
	return p
}

func (p *OpenSubtitlesProvider) token() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.Token
}

func (p *OpenSubtitlesProvider) Name() string { return "opensubtitles" }

func (p *OpenSubtitlesProvider) base() string {
	if p.BaseURL == "" {
		return defaultOpenSubtitlesBase
	}
	return strings.TrimRight(p.BaseURL, "/")
}

func (p *OpenSubtitlesProvider) headers(auth bool) map[string]string {
	h := map[string]string{"Api-Key": p.APIKey, "Accept": "application/json", "Content-Type": "application/json"}
	if tok := p.token(); auth && tok != "" {
		h["Authorization"] = "Bearer " + tok
	}
	return h
}

// osLanguages 将 Query.Langs 映射为 OpenSubtitles 的 languages 参数。
func osLanguages(q Query) string {
	w := q.wantedLangs()
	if len(w) == 0 {
		return "zh-cn,zh-tw,ja,en"
	}
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, l := range w {
		switch l {
		case "zh-Hans":
			add("zh-cn")
		case "zh-Hant":
			add("zh-tw")
		case "zh":
			add("zh-cn")
			add("zh-tw")
		default:
			add(l)
		}
	}
	return strings.Join(out, ",")
}

type osSearchResp struct {
	Data []struct {
		ID         string `json:"id"`
		Attributes struct {
			SubtitleID    string `json:"subtitle_id"`
			Language      string `json:"language"`
			DownloadCount int    `json:"download_count"`
			Release       string `json:"release"`
			Files         []struct {
				FileID   json.Number `json:"file_id"`
				FileName string      `json:"file_name"`
			} `json:"files"`
			FeatureDetails struct {
				Title string `json:"title"`
				Year  int    `json:"year"`
			} `json:"feature_details"`
		} `json:"attributes"`
	} `json:"data"`
}

func (p *OpenSubtitlesProvider) Search(ctx context.Context, q Query) ([]Result, error) {
	text := q.text()
	if text == "" {
		return nil, errors.New("opensubtitles: empty query")
	}
	if p.APIKey == "" {
		return nil, errors.New("opensubtitles: API key not configured")
	}
	v := url.Values{}
	v.Set("query", text)
	v.Set("languages", osLanguages(q))
	if q.Year > 0 {
		v.Set("year", strconv.Itoa(q.Year))
	}
	data, _, err := p.do(ctx, "GET", p.base()+"/subtitles?"+v.Encode(), nil, p.headers(false))
	if err != nil {
		return nil, err
	}
	var resp osSearchResp
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&resp); err != nil {
		return nil, fmt.Errorf("opensubtitles: bad JSON: %w", err)
	}
	var out []Result
	for _, d := range resp.Data {
		a := d.Attributes
		if len(a.Files) == 0 || a.Files[0].FileID.String() == "" {
			continue
		}
		f := a.Files[0]
		title := a.Release
		if title == "" {
			title = a.FeatureDetails.Title
		}
		lang, _ := NormalizeLang(a.Language)
		if lang == "" {
			lang = strings.ToLower(a.Language)
		}
		if !q.relevant(f.FileName, title) || !q.langWanted(lang) {
			continue
		}
		out = append(out, Result{
			Provider: p.Name(), ID: f.FileID.String(), Title: title, Lang: lang,
			Filename: f.FileName, Downloads: a.DownloadCount,
			Score: scoreResult(q, title, f.FileName, lang, a.DownloadCount),
		})
	}
	return out, nil
}

func (p *OpenSubtitlesProvider) login(ctx context.Context) error {
	body, _ := json.Marshal(map[string]string{"username": p.Username, "password": p.Password})
	data, _, err := p.do(ctx, "POST", p.base()+"/login", body, p.headers(false))
	if err != nil {
		return err
	}
	var resp struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(data, &resp); err != nil || resp.Token == "" {
		return errors.New("opensubtitles: login failed")
	}
	p.mu.Lock()
	p.Token = resp.Token
	p.mu.Unlock()
	return nil
}

func (p *OpenSubtitlesProvider) Download(ctx context.Context, r Result) ([]byte, string, error) {
	if p.APIKey == "" {
		return nil, "", errors.New("opensubtitles: API key not configured")
	}
	id, err := strconv.ParseInt(r.ID, 10, 64)
	if err != nil {
		return nil, "", fmt.Errorf("opensubtitles: bad file id %q", r.ID)
	}
	if p.token() == "" && p.Username != "" && p.Password != "" {
		if err := p.login(ctx); err != nil {
			return nil, "", err
		}
	}
	body, _ := json.Marshal(map[string]int64{"file_id": id})
	data, _, err := p.do(ctx, "POST", p.base()+"/download", body, p.headers(true))
	if err != nil {
		return nil, "", err
	}
	var resp struct {
		Link     string `json:"link"`
		FileName string `json:"file_name"`
	}
	if err := json.Unmarshal(data, &resp); err != nil || resp.Link == "" {
		return nil, "", errors.New("opensubtitles: download response has no link")
	}
	link, err := p.resolve(p.base()+"/", resp.Link)
	if err != nil {
		return nil, "", err
	}
	content, hdr, err := p.do(ctx, "GET", link, nil, map[string]string{"Accept": "*/*"})
	if err != nil {
		return nil, "", err
	}
	name := resp.FileName
	if name == "" {
		name = r.Filename
	}
	return content, filenameFrom(hdr, name, link), nil
}
