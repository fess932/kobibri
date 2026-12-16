package web

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"sync"

	"github.com/fess932/kobibri/internal/player"
)

var assetVersions = sync.OnceValue(func() map[string]string {
	versions := map[string]string{}
	_ = fs.WalkDir(assets, "static", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		body, err := fs.ReadFile(assets, path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(body)
		versions[path[len("static/"):]] = hex.EncodeToString(sum[:6])
		return nil
	})
	for _, name := range []string{"player.js", "player.css"} {
		if body, err := fs.ReadFile(player.Assets, name); err == nil {
			sum := sha256.Sum256(body)
			versions["player/"+name] = hex.EncodeToString(sum[:6])
		}
	}
	return versions
})

func assetPath(name string) string {
	if v, ok := assetVersions()[name]; ok {
		return "/static/" + name + "?v=" + v
	}
	return "/static/" + name
}

func cacheStatic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("v") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=3600")
		}
		next.ServeHTTP(w, r)
	})
}
