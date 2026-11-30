// Package webui is the JSON API (and the embedded frontend) of `hivemill ui`: a read-only view of a runner home.
// It reads the tables a runner-only home has (projects, goals, tasks, events, verdicts, hm_runs, hm_sessions, hm_asks,
// hm_config) and nothing that only the legacy pipeline creates. Nothing here writes, creates or migrates the
// database. See docs/web-ui-ts.md.
package webui

import (
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"path"
	"strings"
	"time"

	"factory/go/internal/kit"
	"factory/go/internal/web/data"
)

//go:embed dist
var distFS embed.FS

// Config is what a Server needs. Now is the clock of every query (tests inject one); nil means time.Now.
type Config struct {
	Home      string        // the factory home (FACTORY_HOME)
	DBPath    string        // the factory database; opened read-only per request
	DBPathFn  func() string // when set, resolves the database path on every request (the file may appear after start)
	Harnesses []string      // the harnesses the UI offers (ParseHarnesses)
	Now       func() time.Time
	Version   string // "" = the build version
}

// Server serves /api/v1/* and the static frontend.
type Server struct {
	cfg    Config
	static fs.FS
}

// New builds a Server over the embedded dist/ files.
func New(cfg Config) *Server {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Version == "" {
		cfg.Version = kit.Version
	}
	if len(cfg.Harnesses) == 0 {
		cfg.Harnesses = DefaultHarnesses()
	}
	sub, err := fs.Sub(distFS, "dist")
	if err != nil { // dist is embedded at build time; cannot happen
		panic(err)
	}
	return &Server{cfg: cfg, static: sub}
}

// Handler routes: /api/* is the JSON API (GET only), everything else is a static file with an index.html fallback.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(s.serve)
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
		s.api(w, r)
		return
	}
	s.serveStatic(w, r)
}

type apiFunc func(s *Server, c *data.Conn, r *http.Request) (any, error)

// routes: every endpoint of /api/v1. meta needs no database; the others read it.
var routes = map[string]apiFunc{
	"/api/v1/overview": (*Server).overview,
}

func (s *Server) api(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimSuffix(r.URL.Path, "/")
	if p == "/api/v1/meta" {
		if r.Method != http.MethodGet {
			methodNotAllowed(w)
			return
		}
		s.writeJSON(w, http.StatusOK, s.meta())
		return
	}
	fn, ok := routes[p]
	if !ok {
		writeError(w, http.StatusNotFound, "no such API path: "+p)
		return
	}
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	c, err := data.Connect(s.dbPath())
	if err != nil {
		if errors.Is(err, data.ErrNoDB) {
			writeError(w, http.StatusServiceUnavailable, "the factory database is not there yet (run `hivemill init`)")
			return
		}
		writeError(w, http.StatusServiceUnavailable, "the factory database cannot be opened read-only")
		return
	}
	defer c.Close()
	out, err := fn(s, c, r)
	if err != nil {
		log.Printf("webui: %s: %v", p, err)
		writeError(w, http.StatusInternalServerError, "reading the database failed")
		return
	}
	s.writeJSON(w, http.StatusOK, out)
}

// dbPath is the database for this request: DBPathFn when set, else DBPath.
func (s *Server) dbPath() string {
	if s.cfg.DBPathFn != nil {
		return s.cfg.DBPathFn()
	}
	return s.cfg.DBPath
}

func methodNotAllowed(w http.ResponseWriter) {
	w.Header().Set("Allow", http.MethodGet)
	writeError(w, http.StatusMethodNotAllowed, "the API is read-only: GET only")
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeBody(w, code, map[string]string{"error": msg})
}

func (s *Server) writeJSON(w http.ResponseWriter, code int, v any) { writeBody(w, code, v) }

func writeBody(w http.ResponseWriter, code int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		code, b = http.StatusInternalServerError, []byte(`{"error":"encoding the answer failed"}`)
	}
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(code)
	_, _ = w.Write(append(b, '\n'))
}

// serveStatic serves dist/: the file when there is one, else dist/index.html so the frontend can route (/goals).
func (s *Server) serveStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "read-only", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name == "" {
		name = "index.html"
	}
	if st, err := fs.Stat(s.static, name); err != nil || st.IsDir() {
		name = "index.html"
	}
	b, err := fs.ReadFile(s.static, name)
	if err != nil {
		http.Error(w, "frontend missing", http.StatusInternalServerError)
		return
	}
	ct := contentType(name)
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(b)
	}
}

func contentType(name string) string {
	switch path.Ext(name) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".ico":
		return "image/x-icon"
	case ".woff2":
		return "font/woff2"
	}
	return "application/octet-stream"
}
