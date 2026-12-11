// Package webui serves the embedded web UI of fnos-docker-launchpad.
//
// The UI is a small native ES-module application: index.html plus the
// assets directory, all embedded at build time. Every asset path is
// relative, so the same tree works at the server root and under a
// reverse-proxy subpath such as /app/fnos-docker-launchpad/.
package webui

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"net/http"
	"strings"
)

// assets holds every static file under assets/ (style.css and the ES
// modules); index.html is embedded separately as the entry document.
//
//go:embed index.html
var indexHTML embed.FS

//go:embed assets
var assetsFS embed.FS

// assetsSub is the directory prefix stripped before serving embedded files.
const assetsSub = "assets"

// Handler returns a handler serving index.html at "/" and "/index.html" and
// the embedded assets under assets/...; every other path is a 404 so
// stale links fail loudly.
func Handler() http.Handler {
	sub, err := fs.Sub(assetsFS, assetsSub)
	if err != nil {
		// The embed directive above guarantees this directory exists.
		panic("webui: embedded assets missing: " + err.Error())
	}
	hash := sha256.New()
	if err := fs.WalkDir(sub, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := fs.ReadFile(sub, path)
		if err != nil {
			return err
		}
		_, _ = hash.Write([]byte(path + "\x00"))
		digest := sha256.Sum256(data)
		_, _ = hash.Write(digest[:])
		return nil
	}); err != nil {
		panic(err)
	}
	revision := hex.EncodeToString(hash.Sum(nil)[:12])
	data, err := fs.ReadFile(indexHTML, "index.html")
	if err != nil {
		panic(err)
	}
	page := bytes.ReplaceAll(data, []byte("__ASSET_REV__"), []byte(revision))
	versionedPrefix := "/" + assetsSub + "/" + revision + "/"
	versionedAssets := http.StripPrefix(versionedPrefix, http.FileServer(http.FS(sub)))
	assets := http.StripPrefix("/"+assetsSub+"/", http.FileServer(http.FS(sub)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/" || r.URL.Path == "/index.html":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(page)
		case strings.HasPrefix(r.URL.Path, versionedPrefix):
			w.Header().Set("Cache-Control", "no-store")
			if strings.HasSuffix(r.URL.Path, ".js") {
				w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			}
			versionedAssets.ServeHTTP(w, r)
		case strings.HasPrefix(r.URL.Path, "/"+assetsSub+"/"):
			w.Header().Set("Cache-Control", "no-store")
			assets.ServeHTTP(w, r)
		default:
			http.NotFound(w, r)
		}
	})
}
