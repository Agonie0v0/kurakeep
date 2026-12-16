package providers

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
	"github.com/Agonie0v0/kurakeep/internal/tpdb"
)

// tpdbName is the registry name of the ThePornDB provider.
const tpdbName = tpdb.ProviderName

// tpdbErrNoKey is returned by Search/GetMovie when no API key is configured.
var tpdbErrNoKey = errors.New("TPDB API Key 未配置")

func init() {
	Register(tpdbName, func(opts Options) Provider { return NewTPDB(opts) })
}

// TPDB is a thin adapter over internal/tpdb.Client.
type TPDB struct {
	opts   Options
	client *tpdb.Client
}

// NewTPDB builds the TPDB provider. Options.Extra["timeout_sec"] sets the HTTP timeout (default 30s).
func NewTPDB(opts Options) *TPDB {
	timeout := tpdb.DefaultTimeout
	if s := strings.TrimSpace(opts.Extra["timeout_sec"]); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			timeout = time.Duration(n) * time.Second
		}
	}
	var doer tpdb.Doer
	if opts.HTTP != nil {
		doer = opts.HTTP
	}
	return &TPDB{opts: opts, client: tpdb.NewClientWithDoer(opts.BaseURL, opts.APIKey, timeout, doer)}
}

// Name implements Provider.
func (p *TPDB) Name() string { return tpdbName }

func (p *TPDB) hasKey() bool { return strings.TrimSpace(p.opts.APIKey) != "" }

// Search queries TPDB with q.Text (else q.Number) using the ?parse= endpoint first.
func (p *TPDB) Search(ctx context.Context, q Query) ([]metadata.SearchCandidate, error) {
	if !p.hasKey() {
		return nil, tpdbErrNoKey
	}
	text := strings.TrimSpace(q.Text)
	if text == "" {
		text = strings.TrimSpace(q.Number)
	}
	if text == "" {
		return nil, nil
	}
	cands, err := p.client.SearchScenes(ctx, text, true)
	if err != nil {
		return nil, err
	}
	for i := range cands {
		cands[i].Provider = tpdbName
	}
	if len(cands) == 0 {
		return nil, nil
	}
	return cands, nil
}

// GetMovie fetches a scene by TPDB id.
func (p *TPDB) GetMovie(ctx context.Context, id string) (*metadata.Movie, error) {
	if !p.hasKey() {
		return nil, tpdbErrNoKey
	}
	m, err := p.client.GetScene(ctx, id)
	if err != nil {
		return nil, err
	}
	m.Provider = tpdbName
	if m.SourceIDs == nil {
		m.SourceIDs = map[string]string{}
	}
	if _, ok := m.SourceIDs[tpdbName]; !ok {
		m.SourceIDs[tpdbName] = m.ID
	}
	return m, nil
}

// FetchImage downloads an allowed TPDB image through the client's SSRF-guarded transport.
func (p *TPDB) FetchImage(ctx context.Context, url string) ([]byte, string, error) {
	return p.client.FetchImage(ctx, url)
}
