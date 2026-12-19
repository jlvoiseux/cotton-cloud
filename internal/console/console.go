// Package console is Cotton Cloud's web console: one page per service, in
// the AWS console's spirit, served on its own localhost port.
//
// It reads the store and acts through the AWS API, with the same SDK calls
// Tofu's provider makes: an action in the console is a change of desired
// state like any other, which the reconcilers then converge. Nothing here
// touches Docker or the clusters directly, except to read usage and to
// download a kubeconfig.
//
// Pages are Go templates with htmx; a server-sent event tells open pages to
// refresh their live region whenever the store changes.
package console

import (
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/runtime"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
	"github.com/jlvoiseux/cotton_cloud/internal/usage"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

// Deps is what the console needs from the running instance.
type Deps struct {
	Instance string
	Region   string
	Store    *store.Store
	Docker   runtime.Docker
	Clusters runtime.Clusters
	// APIURL and S3URL are the AWS API and S3 endpoints on the Mac, known
	// once the servers listen.
	APIURL func() string
	S3URL  func() string
	// Observability is true when the CloudWatch stack runs.
	Observability bool
	// Usage measures the budget lines; Orphans finds orphaned storage.
	// Either may be nil.
	Usage   *usage.Sampler
	Orphans *usage.Orphans
}

// Console serves the web console.
type Console struct {
	Deps
	pages map[string]*template.Template
	mux   *http.ServeMux
}

func New(d Deps) (*Console, error) {
	c := &Console{Deps: d, pages: map[string]*template.Template{}, mux: http.NewServeMux()}
	entries, err := fs.ReadDir(templateFS, "templates")
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		name := strings.TrimSuffix(e.Name(), ".html")
		if name == "layout" || strings.HasPrefix(name, "_") {
			continue
		}
		t, err := template.New("layout.html").Funcs(funcs).ParseFS(templateFS, "templates/layout.html", "templates/_*.html", "templates/"+e.Name())
		if err != nil {
			return nil, fmt.Errorf("template %s: %w", name, err)
		}
		c.pages[name] = t
	}
	c.routes()
	return c, nil
}

func (c *Console) ServeHTTP(w http.ResponseWriter, r *http.Request) { c.mux.ServeHTTP(w, r) }

func (c *Console) routes() {
	static, _ := fs.Sub(staticFS, "static")
	c.mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))
	c.mux.HandleFunc("GET /live", c.live)
	c.mux.HandleFunc("GET /{$}", c.handle(c.overview))
	c.mux.HandleFunc("GET /events", c.handle(c.events))
	c.mux.HandleFunc("POST /environments/{env}/{action}", c.handle(c.setEnvironment))
	c.eksRoutes()
	c.vpcRoutes()
	c.s3Routes()
	c.ecrRoutes()
	c.databaseRoutes()
	c.cloudwatchRoutes()
	c.usageRoutes()
}

// page is what a handler returns: a template and its data, or a redirect.
type page struct {
	Name  string // template, without .html
	Title string
	Nav   string // the highlighted service
	Data  any

	redirect string
}

// handle renders what fn returns, and its error as an error page.
func (c *Console) handle(fn func(*http.Request) (*page, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, err := fn(r)
		if err != nil {
			c.error(w, r, err)
			return
		}
		if p.redirect != "" {
			// htmx follows HX-Redirect; a plain form post follows 303.
			if r.Header.Get("HX-Request") != "" {
				w.Header().Set("HX-Redirect", p.redirect)
				return
			}
			http.Redirect(w, r, p.redirect, http.StatusSeeOther)
			return
		}
		c.render(w, r, http.StatusOK, p)
	}
}

func (c *Console) render(w http.ResponseWriter, r *http.Request, code int, p *page) {
	t, ok := c.pages[p.Name]
	if !ok {
		http.Error(w, "no template "+p.Name, http.StatusInternalServerError)
		return
	}
	var b strings.Builder
	err := t.ExecuteTemplate(&b, "layout.html", map[string]any{
		"Page":     p,
		"Path":     r.URL.RequestURI(),
		"Instance": c.Instance,
		"Region":   c.Region,
		"Obs":      c.Observability,
	})
	if err != nil {
		slog.Error("render console page", "page", p.Name, "error", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	fmt.Fprint(w, b.String())
}

func (c *Console) error(w http.ResponseWriter, r *http.Request, err error) {
	code := http.StatusInternalServerError
	if e, ok := err.(*httpError); ok {
		code = e.code
	}
	// htmx swaps only 2xx responses by default; errors of an action go to
	// the toast area instead.
	if r.Header.Get("HX-Request") != "" && r.Method != http.MethodGet {
		w.Header().Set("HX-Retarget", "#toast")
		w.Header().Set("HX-Reswap", "innerHTML")
		w.WriteHeader(http.StatusOK)
		fmt.Fprintf(w, `<div class="toast error">%s</div>`, template.HTMLEscapeString(err.Error()))
		return
	}
	c.render(w, r, code, &page{Name: "error", Title: "Error", Data: err.Error()})
}

type httpError struct {
	code int
	msg  string
}

func (e *httpError) Error() string { return e.msg }

func notFound(format string, args ...any) error {
	return &httpError{http.StatusNotFound, fmt.Sprintf(format, args...)}
}

func badRequest(format string, args ...any) error {
	return &httpError{http.StatusBadRequest, fmt.Sprintf(format, args...)}
}

func redirect(to string) *page { return &page{redirect: to} }

// live streams a "change" event whenever the store changes, at most once a
// second. Pages refresh their live region on it.
func (c *Console) live(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()
	keepalive := time.NewTicker(25 * time.Second)
	defer keepalive.Stop()
	changed := c.Store.Changed()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepalive.C:
			fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
			continue
		case <-changed:
		}
		// Watch for the next change before sending: one that lands while
		// the page re-fetches, or during the pause, is not lost.
		changed = c.Store.Changed()
		fmt.Fprint(w, "event: change\ndata: store\n\n")
		flusher.Flush()
		select {
		case <-r.Context().Done():
			return
		case <-time.After(time.Second):
		}
	}
}

// joinPath joins URL path elements, keeping slashes in each (S3 keys, ECR
// repository names).
func joinPath(elem ...string) string { return path.Join(elem...) }
