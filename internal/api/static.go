package api

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

type staticContent struct {
	data []byte
	etag string
}

func taggedContent(data []byte) staticContent {
	return staticContent{data: data, etag: fmt.Sprintf(`"%x"`, sha256.Sum256(data))}
}

// The cache is bounded by the embedded files. Concurrent first requests share
// one read and one compression per file, including lazy-loaded page chunks.
func newSPAHandler(distFS fs.FS) http.Handler {
	files := make(map[string]http.HandlerFunc)
	err := fs.WalkDir(distFS, ".", func(name string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			files[name] = embeddedFileHandler(distFS, name)
		}
		return err
	})
	if err != nil {
		return http.NotFoundHandler()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		handler := files[name]
		if handler == nil && name != "assets" && !strings.HasPrefix(name, "assets/") && path.Ext(name) == "" {
			handler = files["index.html"]
		}
		if handler == nil {
			http.NotFound(w, r)
			return
		}
		handler(w, r)
	})
}

func embeddedFileHandler(distFS fs.FS, name string) http.HandlerFunc {
	read := sync.OnceValues(func() (staticContent, error) {
		data, err := fs.ReadFile(distFS, name)
		return taggedContent(data), err
	})
	compress := sync.OnceValue(func() staticContent {
		plain, _ := read()
		var buf bytes.Buffer
		writer := gzip.NewWriter(&buf)
		_, _ = writer.Write(plain.data)
		_ = writer.Close()
		return taggedContent(buf.Bytes())
	})
	ext := path.Ext(name)
	return func(w http.ResponseWriter, r *http.Request) {
		content, err := read()
		if err != nil {
			http.NotFound(w, r)
			return
		}
		switch ext {
		case ".html", ".js", ".mjs", ".css", ".svg", ".json":
			w.Header().Add("Vary", "Accept-Encoding")
			useGzip, identityOK := staticEncoding(r.Header.Values("Accept-Encoding"))
			if useGzip {
				content = compress()
				w.Header().Set("Content-Encoding", "gzip")
				w.Header().Set("Content-Length", strconv.Itoa(len(content.data)))
			} else if !identityOK {
				http.Error(w, "no acceptable encoding", http.StatusNotAcceptable)
				return
			}
		}
		if ext == ".js" || ext == ".mjs" {
			// Some Windows MIME registries identify modules as text/plain.
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		}
		if strings.HasPrefix(name, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		w.Header().Set("ETag", content.etag)
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(content.data))
	}
}

// Explicit weights take precedence over a wildcard. An absent header requests
// identity, and an absent identity entry permits uncompressed fallback.
func staticEncoding(headers []string) (useGzip, identityOK bool) {
	gzipQ, identityQ, wildcard := -1.0, -1.0, -1.0
	for _, header := range headers {
		for item := range strings.SplitSeq(header, ",") {
			coding, params, hasParams := strings.Cut(item, ";")
			q := 1.0
			if hasParams {
				key, value, _ := strings.Cut(params, "=")
				weight, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
				if !strings.EqualFold(strings.TrimSpace(key), "q") || err != nil || !(weight >= 0 && weight <= 1) {
					weight = 0
				}
				q = weight
			}
			switch strings.ToLower(strings.TrimSpace(coding)) {
			case "gzip", "x-gzip":
				gzipQ = q
			case "identity":
				identityQ = q
			case "*":
				wildcard = q
			}
		}
	}
	if gzipQ < 0 {
		gzipQ = wildcard
	}
	return gzipQ > 0 && gzipQ >= identityQ, identityQ > 0 || (identityQ < 0 && wildcard != 0)
}
