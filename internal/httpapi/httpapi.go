// Package httpapi exposes the fnos-docker-launchpad HTTP API and its
// embedded web UI.
//
// The desktop deployment backend is injected as the DesktopManager interface
// so this package does not import internal/fnos; the server wires a small
// adapter around the real implementation.
package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"docklaunch/internal/discovery"
	"docklaunch/internal/domain"
	"docklaunch/internal/icons"
	"docklaunch/internal/store"
	"docklaunch/internal/webui"
)

// ServiceDiscoverer is the subset of the discovery client the API needs.
// *discovery.Client satisfies it; tests may pass a stub.
type ServiceDiscoverer interface {
	List() ([]discovery.Container, error)
	Inspect(id string) (*discovery.InspectInfo, error)
	Available() bool
}

// FnosDeployRequest describes one desktop deployment request.
type FnosDeployRequest struct {
	Key         domain.ServiceKey `json:"key"`
	Slug        string            `json:"slug"`
	DisplayName string            `json:"display_name"`
	URL         string            `json:"url"`
	OpenType    string            `json:"open_type"`
	AllUsers    bool              `json:"all_users"`
	IconID      string            `json:"icon_id"`
	Icons       icons.IconSet     `json:"-"`
}

// FnosStatusReport is one reconciliation result for a desktop shortcut.
type FnosStatusReport struct {
	Record     domain.ShortcutRecord `json:"record"`
	Status     domain.DesktopStatus  `json:"status"`
	DesiredURL string                `json:"desired_url,omitempty"`
	Detail     string                `json:"detail,omitempty"`
}

// DesktopManager deploys and reconciles desktop shortcuts. The fnos
// integration satisfies it through an adapter owned by the server wiring.
type DesktopManager interface {
	Deploy(req FnosDeployRequest) (domain.ShortcutRecord, error)
	Update(record domain.ShortcutRecord, req FnosDeployRequest) (domain.ShortcutRecord, error)
	Remove(slug string) error
	Reconcile(records []domain.ShortcutRecord, isSourceAlive func(domain.ServiceKey) bool, desiredURL func(domain.ServiceKey) string) []FnosStatusReport
}

// Deps wires the API to its backends. Discovery, Icons and Fnos are optional;
// the /api/desktop routes answer 503 when Fnos is missing.
type Deps struct {
	Store     *store.Store
	Discovery ServiceDiscoverer
	Icons     *icons.Pipeline
	Fnos      DesktopManager
	Version   string
	Now       func() time.Time
}

// Server implements the API routes over the injected dependencies.
type Server struct {
	deps       Deps
	settingsMu sync.Mutex
}

func (s *Server) now() time.Time {
	if s.deps.Now != nil {
		return s.deps.Now()
	}
	return time.Now()
}

// New builds the HTTP handler, including the /app/fnos-docker-launchpad compatibility
// prefix and the embedded index page.
func New(d Deps) http.Handler {
	s := &Server{deps: d}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/services", s.handleListServices)
	mux.HandleFunc("PUT /api/services/{key}", s.handlePutService)
	mux.HandleFunc("POST /api/services/{key}/icon", s.handleServiceIcon)
	mux.HandleFunc("POST /api/services/{key}/icon/refresh", s.handleServiceIconRefresh)
	mux.HandleFunc("GET /api/services/{key}/icon", s.handleServiceIconGet)
	mux.HandleFunc("GET /api/icons/preview", s.handleIconPreview)
	mux.HandleFunc("GET /api/icons/{id}", s.handleGetIcon)
	mux.HandleFunc("GET /api/settings", s.handleGetSettings)
	mux.HandleFunc("PUT /api/settings", s.handlePutSettings)
	mux.HandleFunc("GET /api/network/detect-ip", s.handleDetectIP)
	mux.HandleFunc("GET /api/desktop", s.handleListDesktop)
	mux.HandleFunc("POST /api/desktop", s.handleCreateShortcut)
	mux.HandleFunc("PUT /api/desktop/{slug}", s.handleUpdateShortcut)
	mux.HandleFunc("DELETE /api/desktop/{slug}", s.handleDeleteShortcut)
	mux.HandleFunc("POST /api/desktop/reconcile", s.handleReconcile)
	mux.HandleFunc("GET /go/{slug}", s.handleGoRedirect)
	mux.HandleFunc("POST /api/icons/clear-auto", s.handleIconsClearAuto)
	mux.HandleFunc("POST /api/icons/upload", s.handleCustomIconUpload)
	mux.HandleFunc("POST /api/icons/fetch", s.handleCustomIconFetch)
	mux.HandleFunc("POST /api/icons/default", s.handleCustomIconDefault)
	mux.HandleFunc("POST /api/services/{key}/icon/default", s.handleServiceIconDefault)
	mux.Handle("GET /", webui.Handler())
	return withCompatPrefix(mux)
}

// IconIDForService derives the stable cache ID for a service key.
func IconIDForService(key domain.ServiceKey) string {
	kind, project, service := parseServiceKey(key)
	return "svc-" + domain.ShortHash(kind, project, service, string(key))
}

// withCompatPrefix strips the /app/fnos-docker-launchpad prefix used when the app is
// reverse-proxied under a subpath.
func withCompatPrefix(next http.Handler) http.Handler {
	const prefix = "/app/fnos-docker-launchpad"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == prefix || strings.HasPrefix(r.URL.Path, prefix+"/") {
			r.URL.Path = strings.TrimPrefix(r.URL.Path, prefix)
			if r.URL.Path == "" {
				r.URL.Path = "/"
			}
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

// statusForError maps domain sentinel errors onto HTTP status codes.
func statusForError(err error) int {
	switch {
	case errors.Is(err, domain.ErrValidation):
		return http.StatusBadRequest
	case errors.Is(err, domain.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, domain.ErrConflict), errors.Is(err, domain.ErrRefused):
		return http.StatusConflict
	default:
		return http.StatusInternalServerError
	}
}
