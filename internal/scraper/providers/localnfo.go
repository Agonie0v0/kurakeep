package providers

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"golang.org/x/net/html/charset"
)

const (
	nfoProviderName    = "LOCAL_NFO"
	nfoMaxFileBytes    = 2 << 20
	nfoMaxCandidates   = 20
	nfoMaxSearchDirCap = 2048
)

var nfoTokenSplitRe = regexp.MustCompile(`[\s\[\]()【】（）{}「」『』,，]+`)

func init() {
	Register(nfoProviderName, func(opts Options) Provider { return NewLocalNFO(opts) })
}

// LocalNFO reads Kodi/Emby style .nfo files from disk. It performs no network access.
type LocalNFO struct {
	opts      Options
	roots     []string
	mu        sync.RWMutex
	searchDir map[string]bool // verified NFO file paths discovered via Search(q.Dir)
}

// NewLocalNFO builds the offline provider. Options.Extra["roots"] is an
// os.PathListSeparator separated list of library roots whose sub directories are scanned.
func NewLocalNFO(opts Options) *LocalNFO {
	p := &LocalNFO{opts: opts, searchDir: map[string]bool{}}
	for _, r := range filepath.SplitList(strings.TrimSpace(opts.Extra["roots"])) {
		if r = strings.TrimSpace(r); r != "" {
			p.roots = append(p.roots, r)
		}
	}
	return p
}

// Name implements Provider.
func (p *LocalNFO) Name() string { return nfoProviderName }

// ---- XML model ----------------------------------------------------------------

type nfoXML struct {
	XMLName       xml.Name `xml:"movie"`
	Title         string   `xml:"title"`
	OriginalTitle string   `xml:"originaltitle"`
	SortTitle     string   `xml:"sorttitle"`
	Plot          string   `xml:"plot"`
	Outline       string   `xml:"outline"`
	Year          string   `xml:"year"`
	Premiered     string   `xml:"premiered"`
	ReleaseDate   string   `xml:"releasedate"`
	Release       string   `xml:"release"`
	Runtime       string   `xml:"runtime"`
	Rating        string   `xml:"rating"`
	Num           string   `xml:"num"`
	ID            string   `xml:"id"`
	UniqueIDs     []struct {
		Value string `xml:",chardata"`
	} `xml:"uniqueid"`
	Studios []string `xml:"studio"`
	Maker   string   `xml:"maker"`
	Label   string   `xml:"label"`
	Series  string   `xml:"series"`
	Set     struct {
		Name string `xml:"name"`
		Text string `xml:",chardata"`
	} `xml:"set"`
	Directors []string `xml:"director"`
	Actors    []struct {
		Name string `xml:"name"`
		Role string `xml:"role"`
	} `xml:"actor"`
	Genres []string `xml:"genre"`
	Tags   []string `xml:"tag"`
	Thumbs []struct {
		Aspect string `xml:"aspect,attr"`
		Value  string `xml:",chardata"`
	} `xml:"thumb"`
	Poster string `xml:"poster"`
	Fanart struct {
		Thumbs []string `xml:"thumb"`
	} `xml:"fanart"`
	Trailer string `xml:"trailer"`
}

func (n *nfoXML) numbers() []string {
	out := []string{n.Num, n.ID}
	for _, u := range n.UniqueIDs {
		out = append(out, u.Value)
	}
	return metadata.UniqueStrings(out)
}

func nfoParse(data []byte) (*nfoXML, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false
	dec.Entity = xml.HTMLEntity
	dec.CharsetReader = func(label string, in io.Reader) (io.Reader, error) {
		return charset.NewReaderLabel(label, in)
	}
	var n nfoXML
	if err := dec.Decode(&n); err != nil {
		return nil, err
	}
	return &n, nil
}

func nfoReadFile(path string) (*nfoXML, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if st.IsDir() || st.Size() > nfoMaxFileBytes {
		return nil, fmt.Errorf("LOCAL_NFO: %s is not a readable nfo file", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	n, err := nfoParse(data)
	if err != nil {
		return nil, fmt.Errorf("LOCAL_NFO: parse %s: %w", path, err)
	}
	return n, nil
}

// ---- identity verification ----------------------------------------------------

func nfoTokens(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	out := []string{s}
	for _, t := range nfoTokenSplitRe.Split(s, -1) {
		if t != "" && t != s {
			out = append(out, t)
		}
	}
	return out
}

// nfoIdentityMatches reports whether the nfo (or its location) is the work named by terms.
func nfoIdentityMatches(n *nfoXML, path string, terms []string) bool {
	var cands []string
	cands = append(cands, n.numbers()...)
	for _, v := range []string{n.Title, n.OriginalTitle, filepath.Base(filepath.Dir(path)), strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))} {
		cands = append(cands, nfoTokens(v)...)
	}
	for _, c := range cands {
		for _, t := range terms {
			if metadata.NumberMatchTier(c, t) >= 2 {
				return true
			}
		}
	}
	return false
}

// nfoFilesIn lists nfo files in dir: movie.nfo first, then <dirname>.nfo, <term>.nfo, then every *.nfo.
func nfoFilesIn(dir string, terms []string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(name string) {
		full := filepath.Join(dir, name)
		key := strings.ToLower(full)
		if seen[key] {
			return
		}
		if st, err := os.Stat(full); err == nil && !st.IsDir() {
			seen[key] = true
			out = append(out, full)
		}
	}
	add("movie.nfo")
	add(filepath.Base(dir) + ".nfo")
	for _, t := range terms {
		add(t + ".nfo")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	var rest []string
	for _, e := range entries {
		if !e.IsDir() && strings.EqualFold(filepath.Ext(e.Name()), ".nfo") {
			rest = append(rest, e.Name())
		}
	}
	sort.Strings(rest)
	for _, r := range rest {
		add(r)
	}
	return out
}

// Search finds nfo files next to the media file (q.Dir) and in the configured roots.
func (p *LocalNFO) Search(ctx context.Context, q Query) ([]metadata.SearchCandidate, error) {
	if strings.TrimSpace(q.Dir) == "" && len(p.roots) == 0 {
		return nil, ErrProviderSkipped
	}
	terms := q.Terms()
	var out []metadata.SearchCandidate
	seen := map[string]bool{}
	consider := func(baseDir, path string, trustDir bool) {
		abs, err := filepath.Abs(path)
		if err != nil || !isWithinResolvedDir(baseDir, abs) {
			return
		}
		key := strings.ToLower(abs)
		if seen[key] || len(out) >= nfoMaxCandidates {
			return
		}
		n, err := nfoReadFile(abs)
		if err != nil {
			return
		}
		if len(terms) > 0 || !trustDir {
			if !nfoIdentityMatches(n, abs, terms) {
				return
			}
		}
		seen[key] = true
		if trustDir {
			if evalPath, err := evalAbsPath(abs); err == nil {
				p.mu.Lock()
				if len(p.searchDir) >= nfoMaxSearchDirCap {
					clear(p.searchDir)
				}
				p.searchDir[strings.ToLower(evalPath)] = true
				p.mu.Unlock()
			}
		}
		m := nfoMovie(n, abs)
		out = append(out, m.ToCandidate())
	}

	if dir := strings.TrimSpace(q.Dir); dir != "" {
		for _, f := range nfoFilesIn(dir, terms) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			consider(dir, f, true)
		}
	}
	if len(terms) > 0 {
		for _, root := range p.roots {
			entries, err := os.ReadDir(root)
			if err != nil {
				continue
			}
			for _, e := range entries {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				if !e.IsDir() {
					continue
				}
				for _, f := range nfoFilesIn(filepath.Join(root, e.Name()), terms) {
					consider(root, f, false)
				}
			}
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func evalAbsPath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	eval, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	return filepath.Abs(eval)
}

func isWithinCleanBase(absBase, absTarget string) bool {
	rel, err := filepath.Rel(absBase, absTarget)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func isWithinResolvedDir(baseDir, targetPath string) bool {
	evalBase, err := evalAbsPath(baseDir)
	if err != nil {
		return false
	}
	evalTarget, err := evalAbsPath(targetPath)
	if err != nil {
		return false
	}
	return isWithinCleanBase(evalBase, evalTarget)
}

// GetMovie reads the nfo at path id.
func (p *LocalNFO) GetMovie(ctx context.Context, id string) (*metadata.Movie, error) {
	id = strings.TrimSpace(id)
	if id == "" || !strings.EqualFold(filepath.Ext(id), ".nfo") {
		return nil, fmt.Errorf("LOCAL_NFO: invalid nfo path %q: %w", id, metadata.ErrNotFound)
	}
	p.mu.RLock()
	hasSearch := len(p.searchDir) > 0
	p.mu.RUnlock()
	if len(p.roots) == 0 && !hasSearch {
		return nil, fmt.Errorf("LOCAL_NFO: roots not configured for path %q: %w", id, metadata.ErrNotFound)
	}
	abs, err := filepath.Abs(id)
	if err != nil {
		return nil, err
	}
	evalTarget, err := evalAbsPath(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("LOCAL_NFO %s: %w", abs, metadata.ErrNotFound)
		}
		return nil, err
	}

	allowed := false
	for _, root := range p.roots {
		if isWithinResolvedDir(root, evalTarget) {
			allowed = true
			break
		}
	}
	if !allowed {
		p.mu.RLock()
		allowed = p.searchDir[strings.ToLower(evalTarget)]
		p.mu.RUnlock()
	}
	if !allowed {
		if len(p.roots) == 0 {
			return nil, fmt.Errorf("LOCAL_NFO: roots not configured for path %q: %w", id, metadata.ErrNotFound)
		}
		return nil, fmt.Errorf("LOCAL_NFO: path %q is outside configured roots: %w", id, metadata.ErrNotFound)
	}

	n, err := nfoReadFile(evalTarget)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("LOCAL_NFO %s: %w", evalTarget, metadata.ErrNotFound)
		}
		return nil, err
	}
	m := nfoMovie(n, abs)
	return &m, nil
}

// ---- mapping --------------------------------------------------------------------

func nfoResolve(dir, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	l := strings.ToLower(ref)
	if strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "https://") {
		return ref
	}
	if strings.Contains(ref, "://") || strings.HasPrefix(l, "file:") || strings.HasPrefix(l, "javascript:") || strings.HasPrefix(l, "data:") {
		return ""
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	nativeRef := filepath.FromSlash(ref)
	var joined string
	switch {
	case filepath.IsAbs(nativeRef):
		joined = filepath.Clean(nativeRef)
	case strings.HasPrefix(ref, "/") || strings.HasPrefix(ref, "\\"):
		if absRef, err := filepath.Abs(nativeRef); err == nil {
			joined = filepath.Clean(absRef)
		} else {
			return ""
		}
	default:
		joined = filepath.Clean(filepath.Join(absDir, nativeRef))
	}
	rel, err := filepath.Rel(absDir, joined)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return ""
	}
	if evalDir, err := evalAbsPath(absDir); err == nil {
		if evalTarget, err := evalAbsPath(joined); err == nil {
			if !isWithinCleanBase(evalDir, evalTarget) {
				return ""
			}
		}
	}
	return joined
}

func nfoLocalImage(dir string, names ...string) string {
	for _, n := range names {
		for _, ext := range []string{".jpg", ".jpeg", ".png", ".webp"} {
			f := filepath.Join(dir, n+ext)
			if st, err := os.Stat(f); err == nil && !st.IsDir() {
				return f
			}
		}
	}
	return ""
}

func nfoMovie(n *nfoXML, path string) metadata.Movie {
	dir := filepath.Dir(path)
	nums := n.numbers()
	number := ""
	if len(nums) > 0 {
		number = nums[0]
	}
	title := CleanText(n.Title)
	if title == "" {
		title = CleanText(n.OriginalTitle)
	}
	plot := strings.TrimSpace(n.Plot)
	if plot == "" {
		plot = strings.TrimSpace(n.Outline)
	}
	m := metadata.Movie{
		ID:              path,
		Number:          number,
		OriginalNumber:  number,
		Title:           title,
		OriginalTitle:   CleanText(n.OriginalTitle),
		Summary:         plot,
		OriginalSummary: plot,
		Provider:        nfoProviderName,
		Director:        strings.Join(metadata.UniqueStrings(n.Directors), ", "),
		Actors:          []string{},
		Genres:          []string{},
		SourceIDs:       map[string]string{nfoProviderName: path},
		ReleaseDate:     NormDate(FirstNonEmpty(n.Premiered, n.ReleaseDate, n.Release)),
	}
	if m.OriginalTitle == m.Title {
		m.OriginalTitle = ""
	}
	m.Maker = FirstNonEmpty(n.Maker, firstString(n.Studios))
	m.Label = FirstNonEmpty(n.Label, m.Maker)
	m.Series = FirstNonEmpty(n.Series, n.Set.Name, n.Set.Text)
	if v := strings.TrimSpace(n.Runtime); v != "" {
		m.Runtime = nfoRuntime(v)
	}
	if v := strings.TrimSpace(n.Rating); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			m.Score = f
		}
	}
	for _, a := range n.Actors {
		if nm := CleanText(a.Name); nm != "" {
			m.Actors = append(m.Actors, nm)
		}
	}
	m.Actors = metadata.UniqueStrings(m.Actors)
	m.Genres = metadata.UniqueStrings(n.Genres)
	m.Tags = metadata.UniqueStrings(append(append([]string(nil), n.Genres...), n.Tags...))
	if len(m.Tags) == 0 {
		m.Tags = nil
	}
	m.TrailerURL = nfoResolve(dir, n.Trailer)

	// images
	var cover, poster string
	for _, t := range n.Thumbs {
		v := nfoResolve(dir, t.Value)
		if v == "" {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(t.Aspect), "poster") {
			if poster == "" {
				poster = v
			}
		} else if cover == "" {
			cover = v
		}
	}
	if p := nfoResolve(dir, n.Poster); p != "" {
		poster = p
	}
	for _, f := range n.Fanart.Thumbs {
		if v := nfoResolve(dir, f); v != "" {
			m.ExtraFanart = append(m.ExtraFanart, v)
		}
	}
	if poster == "" {
		poster = nfoLocalImage(dir, "poster", "folder")
	}
	if cover == "" {
		if len(m.ExtraFanart) > 0 {
			cover = m.ExtraFanart[0]
		} else {
			cover = nfoLocalImage(dir, "fanart", "thumb", "landscape")
		}
	}
	m.PosterURL = poster
	m.CoverURL, m.ThumbURL = cover, cover
	m.BigCoverURL, m.BigThumbURL = cover, cover
	if len(m.ExtraFanart) > 0 {
		m.BigCoverURL, m.BigThumbURL = m.ExtraFanart[0], m.ExtraFanart[0]
	}
	return m
}

func firstString(v []string) string {
	for _, s := range v {
		if s = strings.TrimSpace(s); s != "" {
			return s
		}
	}
	return ""
}

// nfoRuntime parses "120", "120 min" or "01:30:00" into minutes.
func nfoRuntime(v string) int {
	if m := regexp.MustCompile(`^(\d+):(\d{2}):(\d{2})$`).FindStringSubmatch(v); m != nil {
		h, _ := strconv.Atoi(m[1])
		mi, _ := strconv.Atoi(m[2])
		return h*60 + mi
	}
	return ParseMinutes(v)
}
