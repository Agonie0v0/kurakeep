package providers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Agonie0v0/kurakeep/internal/metadata"
)

func TestLooksLikeErrorPage(t *testing.T) {
	err503Cases := []struct {
		title string
		body  string
	}{
		{"Service unavailable", "Service unavailable"},
		{"", "<h1>503 Service Unavailable</h1>"},
		{"Maintenance", "System is under maintenance"},
		{"DMM", "ただいまメンテナンス中です。しばらくたってからアクセスしてください。"},
		{"Error", "Something went wrong"},
		{"申し訳ございません", "ただいま混み合っております"},
	}
	for _, tc := range err503Cases {
		err := LooksLikeErrorPage(tc.title, tc.body)
		var he *HTTPError
		if !errors.As(err, &he) || he.Status != http.StatusServiceUnavailable {
			t.Errorf("LooksLikeErrorPage(%q, %q) = %v, want 503 HTTPError", tc.title, tc.body, err)
		}
	}

	err403Cases := []struct {
		title string
		body  string
	}{
		{"Access Denied", "You don't have permission"},
		{"403 Forbidden", ""},
		{"DMM", "このサービスはお住まいの地域からはご利用いただけません"},
		{"年齢確認", "あなたは18歳以上ですか？"},
		{"申し訳ございません", "この地域からは利用いただけません"},
	}
	for _, tc := range err403Cases {
		err := LooksLikeErrorPage(tc.title, tc.body)
		var he *HTTPError
		if !errors.As(err, &he) || he.Status != http.StatusForbidden {
			t.Errorf("LooksLikeErrorPage(%q, %q) = %v, want 403 HTTPError", tc.title, tc.body, err)
		}
	}

	notFoundCases := []struct {
		title string
		body  string
	}{
		{"404 Not Found", ""},
		{"Not Found", "The requested URL was not found"},
		{"指定されたページが見つかりません", ""},
		{"DMM", "申し訳ございません。お探しのページは見つかりませんでした。"},
		{"", "お探しの商品は見つかりませんでした"},
	}
	for _, tc := range notFoundCases {
		err := LooksLikeErrorPage(tc.title, tc.body)
		if !errors.Is(err, metadata.ErrNotFound) {
			t.Errorf("LooksLikeErrorPage(%q, %q) = %v, want ErrNotFound", tc.title, tc.body, err)
		}
	}

	legitCases := []struct {
		title string
		body  string
	}{
		{"404号室の秘密", "出演：女優A 収録時間：120分"},
		{"Human Error", "2024-01-01 Studio X 100min"},
		{"SSIS-001 新人NO.1STYLE", "デビュー作品"},
	}
	for _, tc := range legitCases {
		if err := LooksLikeErrorPage(tc.title, tc.body); err != nil {
			t.Errorf("LooksLikeErrorPage(%q, %q) false positive: %v", tc.title, tc.body, err)
		}
	}
}

func TestFanzaRejectsHTTP200ErrorPageAndRequiresProductEvidence(t *testing.T) {
	srv := fanzaNewServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/digital/videoa/-/detail/=/cid=ssis00001/":
			_, _ = w.Write([]byte(`<html><body><h1>Service unavailable</h1></body></html>`))
		case r.URL.Path == "/digital/videoa/-/detail/=/cid=ssis00002/":
			_, _ = w.Write([]byte(`<html><body><h1>Welcome to Storefront</h1><p>Just a landing banner</p></body></html>`))
		case r.URL.Path == "/digital/videoa/-/detail/=/cid=ssis00004/":
			_, _ = w.Write([]byte(`<html><body><h1>Welcome to Storefront</h1><table><tr><td>Language</td><td>Japanese</td></tr></table></body></html>`))
		case r.URL.Path == "/digital/videoa/-/detail/=/cid=ssis00003/":
			// Valid product with 2 real fields (date + actors) even without rawNo row.
			_, _ = w.Write([]byte(`<html><body><h1>SSIS-003 Genuine Movie</h1><table><tr><td>配信開始日：</td><td>2024/01/02</td></tr><tr><td>出演者：</td><td><a>女優A</a></td></tr></table></body></html>`))
		default:
			_, _ = w.Write([]byte(`<html><body><h1>指定されたページが見つかりません</h1></body></html>`))
		}
	})

	p := NewFanza(Options{BaseURL: srv.URL})
	if _, err := p.GetMovie(context.Background(), "ssis00001"); !IsBlocked(err) {
		t.Fatalf("HTTP 200 Service unavailable must be rejected as blocked/503, got %v", err)
	}
	if _, err := p.Search(context.Background(), Query{Number: "SSIS-001"}); !IsBlocked(err) {
		t.Fatalf("FANZA search hitting HTTP 200 Service unavailable must fail as blocked, got %v", err)
	}
	if _, err := p.GetMovie(context.Background(), "ssis00002"); !errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("HTTP 200 non-product page without evidence must return ErrNotFound, got %v", err)
	}
	if _, err := p.GetMovie(context.Background(), "ssis00004"); !errors.Is(err, metadata.ErrNotFound) {
		t.Fatalf("unrelated storefront table treated as product: %v", err)
	}
	m, err := p.GetMovie(context.Background(), "ssis00003")
	if err != nil || m.ReleaseDate != "2024-01-02" || len(m.Actors) != 1 {
		t.Fatalf("genuine product with 2 fields must succeed: %+v %v", m, err)
	}
}

func TestAllHTMLProvidersRejectHTTP200ErrorPages(t *testing.T) {
	srv503 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html><head><title>503 Service Unavailable</title></head><body><h1>Service unavailable</h1><h3>Service unavailable</h3></body></html>`))
	}))
	defer srv503.Close()

	srv404 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html><head><title>404 Not Found</title></head><body><h1>指定されたページが見つかりません</h1></body></html>`))
	}))
	defer srv404.Close()

	ctx := context.Background()
	for _, name := range []string{"FANZA", "JAVDB", "JAVBUS", "AVBASE", "MGS", "FC2", "CARIBBEANCOM", "HEYZO", "1PONDO"} {
		p503, ok := New(name, Options{BaseURL: srv503.URL})
		if !ok {
			t.Fatalf("unknown provider %s", name)
		}
		id := "ssis00001"
		switch name {
		case "FC2":
			id = "1234567"
		case "MGS":
			id = "200GANA-2845"
		case "CARIBBEANCOM":
			id = "caribbeancom:010120-001"
		case "HEYZO":
			id = "heyzo:0123"
		case "1PONDO":
			id = "1pondo:010120_001"
		}
		if _, err := p503.GetMovie(ctx, id); !IsBlocked(err) {
			t.Errorf("%s GetMovie(200 Service unavailable) = %v, want blocked/503", name, err)
		}

		p404, _ := New(name, Options{BaseURL: srv404.URL})
		if _, err := p404.GetMovie(ctx, id); !errors.Is(err, metadata.ErrNotFound) {
			t.Errorf("%s GetMovie(200 404 page) = %v, want ErrNotFound", name, err)
		}
	}
}
