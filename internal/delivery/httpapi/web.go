package httpapi

import (
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"

	"github.com/gin-gonic/gin"
)

// webApp serves the built web interface from fsys (ADR-014): files as they
// are, and index.html for any other path so that client-side routes load.
// Hashed assets are cached for a year; index.html is revalidated on every
// load so that an update is picked up immediately. It returns false when the
// request is not for the web interface.
func webApp(fsys fs.FS) func(c *gin.Context) bool {
	return func(c *gin.Context) bool {
		r := c.Request
		if (r.Method != http.MethodGet && r.Method != http.MethodHead) || isAPIPath(r.URL.Path) {
			return false
		}
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name == "" || name == "index.html" {
			name = "index.html"
		} else if st, err := fs.Stat(fsys, name); err != nil || !st.Mode().IsRegular() {
			// Unknown file under /assets: a stale link, not a route.
			if strings.HasPrefix(name, "assets/") {
				return false
			}
			name = "index.html"
		}
		f, err := fsys.Open(name)
		if err != nil {
			return false
		}
		defer f.Close()
		st, err := f.Stat()
		rs, ok := f.(io.ReadSeeker)
		if err != nil || !ok {
			return false
		}
		if strings.HasPrefix(name, "assets/") {
			c.Header("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			c.Header("Cache-Control", "no-cache")
		}
		c.Status(http.StatusOK)
		http.ServeContent(c.Writer, r, path.Base(name), st.ModTime(), rs)
		c.Abort()
		return true
	}
}
