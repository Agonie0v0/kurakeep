package api

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

func TestStaticVariantsAndSPA(t *testing.T) {
	js := strings.Repeat("const item = 'sample';\n", 200)
	handler := newSPAHandler(fstest.MapFS{
		"index.html":        {Data: []byte("<html>home</html>")},
		"assets/part.js":    {Data: []byte(js)},
		"assets/styles.css": {Data: []byte(".page{display:block}")},
	})
	request := func(method, path, encoding, match string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set("Accept-Encoding", encoding)
		r.Header.Set("If-None-Match", match)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	plain := request(http.MethodGet, "/assets/part.js", "br, gzip;q=0, *;q=1", "")
	if plain.Code != 200 || plain.Body.String() != js || plain.Header().Get("Vary") != "Accept-Encoding" || plain.Header().Get("Content-Encoding") != "" {
		t.Fatalf("unexpected plain response %d %v", plain.Code, plain.Header())
	}
	gz := request(http.MethodGet, "/assets/part.js", "br, GZIP; q=0.8", plain.Header().Get("ETag"))
	if gz.Code != 200 || gz.Header().Get("Content-Encoding") != "gzip" || gz.Header().Get("Vary") != "Accept-Encoding" ||
		!strings.Contains(gz.Header().Get("Cache-Control"), "immutable") || gz.Header().Get("ETag") == "" ||
		!strings.Contains(gz.Header().Get("Content-Type"), "javascript") || gz.Body.Len() >= len(js) {
		t.Fatalf("unexpected gzip response %d %v", gz.Code, gz.Header())
	}
	head := request(http.MethodHead, "/assets/part.js", "gzip", "")
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") != strconv.Itoa(gz.Body.Len()) || head.Header().Get("ETag") != gz.Header().Get("ETag") {
		t.Fatalf("unexpected HEAD %d %v", head.Code, head.Header())
	}
	reader, err := gzip.NewReader(gz.Body)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if data, err := io.ReadAll(reader); err != nil || string(data) != js {
		t.Fatalf("gzip response failed to round-trip, err=%v", err)
	}
	css := request(http.MethodGet, "/assets/styles.css", "*", "")
	if css.Header().Get("Content-Encoding") != "gzip" || !strings.Contains(css.Header().Get("Content-Type"), "text/css") {
		t.Fatalf("unexpected CSS response %d %v", css.Code, css.Header())
	}
	index := request(http.MethodGet, "/", "", "")
	if index.Code != 200 || !strings.Contains(index.Body.String(), "<html>") || index.Header().Get("ETag") == "" || index.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("unexpected index %d %v", index.Code, index.Header())
	}
	for _, path := range []string{"/index.html", "/workbench", "/library/123"} {
		hit := request(http.MethodGet, path, "", index.Header().Get("ETag"))
		if hit.Code != http.StatusNotModified || hit.Body.Len() != 0 || hit.Header().Get("Vary") != "Accept-Encoding" {
			t.Fatalf("index revalidation at %s: %d %v", path, hit.Code, hit.Header())
		}
	}
	for _, path := range []string{"/assets/missing.js", "/assets/missing", "/favicon.svg"} {
		if miss := request(http.MethodGet, path, "gzip", ""); miss.Code != http.StatusNotFound {
			t.Fatalf("expected 404 at %s, got %d", path, miss.Code)
		}
	}
}
