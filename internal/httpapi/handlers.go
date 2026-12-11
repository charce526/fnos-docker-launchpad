package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"docklaunch/internal/discovery"
	"docklaunch/internal/domain"
	"docklaunch/internal/icons"
)

// maxIconUploadBytes caps uploaded icon payloads at 8 MB.
const maxIconUploadBytes = 8 << 20

// parseHTTPURL validates that raw is an http:// or https:// URL with a non-empty host.
func parseHTTPURL(raw string) string {
	clean := domain.SanitizeURL(strings.TrimSpace(raw))
	if clean == "" {
		return ""
	}
	u, err := url.Parse(clean)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return clean
}

// decodeJSON reads a request body into v, returning an error for malformed
// JSON or bodies beyond maxBodyBytes.
func decodeJSON(r *http.Request, v any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, maxIconUploadBytes))
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	return nil
}

// handleHealth answers the liveness probe.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "version": s.deps.Version})
}

// serviceURL resolves the canonical URL for one service from discovery data,
// the stored override, and current settings.
func (s *Server) serviceURL(settings domain.Settings, key domain.ServiceKey, ov domain.ServiceOverride, port int) string {
	return domain.BuildURL(settings, key, ov, port)
}

// discoverServices lists and merges containers into base views; a nil or
// unavailable discoverer yields an empty list.
func (s *Server) discoverServices() ([]domain.ServiceView, error) {
	if s.deps.Discovery == nil || !s.deps.Discovery.Available() {
		return []domain.ServiceView{}, nil
	}
	containers, err := s.deps.Discovery.List()
	if err != nil {
		return nil, err
	}
	return discovery.BuildViews(containers, s.deps.Discovery.Inspect), nil
}

// handleListServices serves the merged service catalog.
func (s *Server) handleListServices(w http.ResponseWriter, r *http.Request) {
	settings := s.deps.Store.Settings()
	overrides := s.deps.Store.Overrides()
	views, err := s.discoverServices()
	if err != nil {
		writeErr(w, http.StatusBadGateway, "docker discovery failed: "+err.Error())
		return
	}
	shortcuts := make(map[domain.ServiceKey]domain.ShortcutRecord)
	for _, rec := range s.deps.Store.Shortcuts() {
		if rec.Key != "" {
			shortcuts[rec.Key] = rec
		}
	}
	for i := range views {
		views[i].Override = overrides[views[i].Key]
		views[i].URL = s.serviceURL(settings, views[i].Key, views[i].Override, views[i].Port)
		views[i].DisplayName = mergeDisplayName(views[i].DisplayName, views[i].Override.DisplayName)
		views[i].Hidden = views[i].Override.Hidden
		views[i].Pinned = views[i].Override.Pinned
		views[i].IconID = serviceIconID(views[i].Key, views[i].Override)
		if rec, ok := shortcuts[views[i].Key]; ok {
			views[i].OnDesktop = true
			views[i].ShortcutSlug = rec.Slug
		}
	}
	// Custom (non-Docker) shortcuts join the catalog as their own synthetic
	// services so the launchpad shows them alongside Docker apps; their URL
	// is authoritative, their icon comes from the stored icon_id.
	for _, rec := range s.deps.Store.Shortcuts() {
		if rec.Key != "" {
			continue
		}
		views = append(views, domain.ServiceView{
			Key:           domain.ServiceKey("custom:" + rec.Slug),
			Service:       "custom",
			ContainerName: rec.Slug,
			State:         "running",
			DisplayName:   rec.DisplayName,
			Port:          0,
			URL:           rec.URL,
			ShortcutSlug:  rec.Slug,
			OnDesktop:     true,
			IconID:        s.customIconID(rec.IconID),
		})
	}
	sort.SliceStable(views, func(i, j int) bool {
		if views[i].Pinned != views[j].Pinned {
			return views[i].Pinned
		}
		ki, pi, si := parseServiceKey(views[i].Key)
		kj, pj, sj := parseServiceKey(views[j].Key)
		if pi != pj {
			return pi < pj
		}
		if si != sj {
			return si < sj
		}
		return ki < kj
	})
	writeJSON(w, http.StatusOK, map[string]any{"services": views})
}

// parseServiceKey splits a key into kind, project and service parts.
func parseServiceKey(key domain.ServiceKey) (kind, project, service string) {
	s := string(key)
	if rest, ok := strings.CutPrefix(s, "compose:"); ok {
		kind = "compose"
		project, service, _ = strings.Cut(rest, ":")
		return kind, project, service
	}
	if rest, ok := strings.CutPrefix(s, "standalone:"); ok {
		return "standalone", "", rest
	}
	if rest, ok := strings.CutPrefix(s, "custom:"); ok {
		return "custom", "", rest
	}
	return "", "", s
}

// mergeDisplayName prefers a non-empty override name.
func mergeDisplayName(base, override string) string {
	if override != "" {
		return override
	}
	return base
}

// handlePutService persists a partial override and refreshes the .url
// target of every shortcut bound to this key.
func (s *Server) handlePutService(w http.ResponseWriter, r *http.Request) {
	key := domain.ServiceKey(r.PathValue("key"))
	if key == "" {
		writeErr(w, http.StatusBadRequest, "missing service key")
		return
	}
	var body domain.ServiceOverride
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Mode.Normalize() == domain.ModeCustom && parseHTTPURL(body.CustomURL) == "" {
		writeErr(w, http.StatusBadRequest, "自定义访问方式需要填写有效的 http:// 或 https:// 完整地址")
		return
	}
	if err := s.deps.Store.SetOverride(key, body); err != nil {
		writeErr(w, statusForError(err), err.Error())
		return
	}
	ov, _ := s.deps.Store.Override(key)
	s.syncShortcut(key)
	writeJSON(w, http.StatusOK, map[string]any{"key": key, "override": ov})
}

// syncShortcut recomputes the URL for every shortcut bound to key and
// rewrites its .url target plus the stored record. Used after an override
// change.
func (s *Server) syncShortcut(key domain.ServiceKey) {
	settings := s.deps.Store.Settings()
	ov, _ := s.deps.Store.Override(key)
	port := s.syncPort(settings, ov, key)
	newURL := domain.BuildURL(settings, key, ov, port)
	if newURL == "" {
		return
	}
	if rec, ok := s.deps.Store.ShortcutByKey(key); ok {
		if rec.URL != newURL {
			rec.URL = newURL
			if _, err := s.deps.Store.UpsertShortcut(rec); err != nil {
				return
			}
		}
		_ = s.deps.Store.WriteTarget(rec.Slug, newURL)
	}
}

// syncAllShortcuts recomputes and rewrites every keyed shortcut. Used
// after a settings change: switching host IP / domain must reach already
// deployed shortcuts without reinstalling.
func (s *Server) syncAllShortcuts() {
	settings := s.deps.Store.Settings()
	for _, rec := range s.deps.Store.Shortcuts() {
		if rec.Key == "" {
			continue
		}
		ov, _ := s.deps.Store.Override(rec.Key)
		port := s.syncPort(settings, ov, rec.Key)
		newURL := domain.BuildURL(settings, rec.Key, ov, port)
		if newURL == "" {
			continue
		}
		if rec.URL != newURL {
			rec.URL = newURL
			if _, err := s.deps.Store.UpsertShortcut(rec); err != nil {
				continue
			}
		}
		_ = s.deps.Store.WriteTarget(rec.Slug, newURL)
	}
}

// syncPort decides which port flows into the URL for one shortcut: the
// user-pinned override port always wins; otherwise the auto-discovered
// port is used only when auto-follow is on, and a pinned shortcut keeps
// its recorded port when following is off.
func (s *Server) syncPort(settings domain.Settings, ov domain.ServiceOverride, key domain.ServiceKey) int {
	if ov.Port > 0 {
		return ov.Port
	}
	if settings.AutoFollowPort {
		if port := s.discoveredPort(key); port > 0 {
			return port
		}
	}
	// Retain the installed port when following is off or discovery has no port.
	if rec, ok := s.deps.Store.ShortcutByKey(key); ok {
		if u, err := url.Parse(rec.URL); err == nil {
			port, _ := strconv.Atoi(u.Port())
			return port
		}
	}
	return 0
}

// discoveredPort returns the live auto-discovered port for a key.
func (s *Server) discoveredPort(key domain.ServiceKey) int {
	if s.deps.Discovery == nil || !s.deps.Discovery.Available() {
		return 0
	}
	containers, err := s.deps.Discovery.List()
	if err != nil {
		return 0
	}
	views := discovery.BuildViews(containers, s.deps.Discovery.Inspect)
	for _, v := range views {
		if v.Key == key {
			return v.Port
		}
	}
	return 0
}

// handleGetSettings returns the current settings.
func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"settings": s.deps.Store.Settings()})
}

// handlePutSettings stores settings and rewrites every shortcut .url target
// so existing desktop shortcuts follow the new host without reinstalling.
func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxIconUploadBytes))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "read body: "+err.Error())
		return
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	settings := s.deps.Store.Settings()
	if err := applySettingsFields(&settings, fields); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.deps.Store.SetSettings(settings); err != nil {
		writeErr(w, statusForError(err), err.Error())
		return
	}
	if s.deps.Icons != nil {
		// Icon options follow the settings live: toggling the community
		// mirror or self-signed tolerance takes effect on the next fetch.
		s.deps.Icons.SetOptions(icons.Options{
			AllowRemote: settings.AllowRemoteIcon,
			InsecureTLS: settings.IgnoreTLSError,
			Now:         s.deps.Now,
		})
	}
	s.syncAllShortcuts()
	writeJSON(w, http.StatusOK, map[string]any{"settings": s.deps.Store.Settings()})
}

// applySettingsFields overlays the JSON fields present in the request onto
// the current settings, so partial updates keep unrelated values.
func applySettingsFields(settings *domain.Settings, fields map[string]json.RawMessage) error {
	for name, raw := range fields {
		switch name {
		case "host_ip":
			if err := json.Unmarshal(raw, &settings.HostIP); err != nil {
				return fmt.Errorf("host_ip: %w", err)
			}
		case "host_domain":
			if err := json.Unmarshal(raw, &settings.HostDomain); err != nil {
				return fmt.Errorf("host_domain: %w", err)
			}
		case "default_mode":
			if err := json.Unmarshal(raw, &settings.DefaultMode); err != nil {
				return fmt.Errorf("default_mode: %w", err)
			}
		case "default_scheme":
			if err := json.Unmarshal(raw, &settings.DefaultScheme); err != nil {
				return fmt.Errorf("default_scheme: %w", err)
			}
		case "default_open_type":
			if err := json.Unmarshal(raw, &settings.DefaultOpenType); err != nil {
				return fmt.Errorf("default_open_type: %w", err)
			}
		case "default_all_users":
			if err := json.Unmarshal(raw, &settings.DefaultAllUsers); err != nil {
				return fmt.Errorf("default_all_users: %w", err)
			}
		case "auto_follow_port":
			if err := json.Unmarshal(raw, &settings.AutoFollowPort); err != nil {
				return fmt.Errorf("auto_follow_port: %w", err)
			}
		case "ignore_tls_error":
			if err := json.Unmarshal(raw, &settings.IgnoreTLSError); err != nil {
				return fmt.Errorf("ignore_tls_error: %w", err)
			}
		case "docker_socket":
			if err := json.Unmarshal(raw, &settings.DockerSocket); err != nil {
				return fmt.Errorf("docker_socket: %w", err)
			}
		case "allow_remote_icon":
			if err := json.Unmarshal(raw, &settings.AllowRemoteIcon); err != nil {
				return fmt.Errorf("allow_remote_icon: %w", err)
			}
		default:
			return fmt.Errorf("unknown settings field %q", name)
		}
	}
	return nil
}

// handleDetectIP lists LAN IPv4 addresses seen on the host.
func (s *Server) handleDetectIP(w http.ResponseWriter, r *http.Request) {
	ips := []string{}
	if s.deps.Discovery != nil {
		if detected := discovery.DetectLANIPv4(); len(detected) > 0 {
			ips = detected
		}
	}
	interfaces := []discovery.LANInterface{}
	if s.deps.Discovery != nil {
		if detected := discovery.DetectLANInterfaces(); len(detected) > 0 {
			interfaces = detected
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ips": ips, "interfaces": interfaces})
}

// handleServiceIcon accepts an uploaded image (multipart field "icon" or
// JSON {"data": "<base64>"}), stores both sizes under an id derived from
// the service key, and returns the id.
func (s *Server) handleServiceIcon(w http.ResponseWriter, r *http.Request) {
	if s.deps.Icons == nil {
		writeErr(w, http.StatusServiceUnavailable, "icon pipeline not configured")
		return
	}
	key := domain.ServiceKey(r.PathValue("key"))
	if key == "" {
		writeErr(w, http.StatusBadRequest, "missing service key")
		return
	}
	var data []byte
	contentType := r.Header.Get("Content-Type")
	if strings.HasPrefix(contentType, "multipart/form-data") {
		if err := r.ParseMultipartForm(maxIconUploadBytes); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid multipart body: "+err.Error())
			return
		}
		file, _, err := r.FormFile("icon")
		if err != nil {
			writeErr(w, http.StatusBadRequest, "missing multipart file field \"icon\"")
			return
		}
		defer file.Close()
		data, err = io.ReadAll(io.LimitReader(file, maxIconUploadBytes))
		if err != nil {
			writeErr(w, http.StatusBadRequest, "read upload: "+err.Error())
			return
		}
	} else {
		var body struct {
			Data string `json:"data"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		decoded, err := base64.StdEncoding.DecodeString(body.Data)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "icon data is not valid base64: "+err.Error())
			return
		}
		data = decoded
	}
	set, err := icons.FromUpload(data)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "unsupported image: "+err.Error())
		return
	}
	iconID := IconIDForService(key)
	// Source "upload" pins the icon like a user upload everywhere else:
	// without a meta marker the stale check in handleServiceIconGet would
	// treat it as stale and overwrite it on the very next icon GET.
	if err := s.deps.Icons.SaveWithSource(iconID, set, "upload"); err != nil {
		writeErr(w, statusForError(err), "save icon: "+err.Error())
		return
	}
	ov, _ := s.deps.Store.Override(key)
	ov.IconID = iconID
	if err := s.deps.Store.SetOverride(key, ov); err == nil {
		ov, _ = s.deps.Store.Override(key)
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": ov.IconID})
}

// handleGetIcon serves one cached PNG size (64 or 256, default 256).
func (s *Server) handleGetIcon(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	size := icons.SizeLarge
	switch r.URL.Query().Get("size") {
	case "64":
		size = icons.SizeSmall
	case "256", "":
	default:
		writeErr(w, http.StatusBadRequest, "size must be 64 or 256")
		return
	}
	if s.deps.Icons == nil {
		writeErr(w, http.StatusNotFound, "icon not found")
		return
	}
	data, ok := s.deps.Icons.Get(id, size)
	if !ok {
		set, recovered := s.deps.Icons.GetSet(id)
		if !recovered {
			writeErr(w, http.StatusNotFound, "icon not found")
			return
		}
		data = set.Small
		if size == icons.SizeLarge {
			data = set.Large
		}
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// handleIconPreview serves the deterministic gradient letter tile for a
// display name without touching the icon cache. It renders the exact bytes
// a deploy without an explicit icon_id bakes into the desktop package, so
// modal previews, the launchpad and the desktop management list all show
// the same fallback icon.
func (s *Server) handleIconPreview(w http.ResponseWriter, r *http.Request) {
	if s.deps.Icons == nil {
		writeErr(w, http.StatusServiceUnavailable, "icon pipeline not configured")
		return
	}
	size := icons.SizeLarge
	switch r.URL.Query().Get("size") {
	case "64":
		size = icons.SizeSmall
	case "256", "":
	default:
		writeErr(w, http.StatusBadRequest, "size must be 64 or 256")
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		name = "D"
	}
	data, err := icons.RenderTextPNG(name, size)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "render icon: "+err.Error())
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// handleListDesktop serves all shortcut records together with their live
// four-state reconciliation. Without a desktop manager every record falls
// back to a plain "ok" row so the UI still renders.
func (s *Server) handleListDesktop(w http.ResponseWriter, r *http.Request) {
	records := s.deps.Store.Shortcuts()
	items := make([]desktopEntry, 0, len(records))
	if s.deps.Fnos != nil {
		for _, rep := range s.deps.Fnos.Reconcile(records, s.isSourceAlive, s.desiredURL) {
			items = append(items, desktopEntry{ShortcutRecord: s.presentShortcut(rep.Record), Status: rep.Status, DesiredURL: rep.DesiredURL, Detail: rep.Detail})
		}
	} else {
		for _, rec := range records {
			items = append(items, desktopEntry{ShortcutRecord: s.presentShortcut(rec), Status: domain.DesktopOK, Detail: "desktop manager unavailable"})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"shortcuts": items})
}

// Old custom shortcuts stored default tiles as cached PNGs. Present those
// as name-based icons so they use the current renderer on every surface.
func (s *Server) customIconID(id string) string {
	if id != "" && s.deps.Icons != nil {
		if source, _ := s.deps.Icons.Source(id); source == "default" {
			return ""
		}
	}
	return id
}

func (s *Server) presentShortcut(record domain.ShortcutRecord) domain.ShortcutRecord {
	if record.Key == "" {
		record.IconID = s.customIconID(record.IconID)
	}
	return record
}

// desktopEntry is one record plus its deployment status.
type desktopEntry struct {
	domain.ShortcutRecord
	Status     domain.DesktopStatus `json:"status"`
	DesiredURL string               `json:"desired_url,omitempty"`
	Detail     string               `json:"detail,omitempty"`
}

// resolveServiceURL recomputes the current URL for a service key using
// discovery state, stored overrides and settings.
func (s *Server) resolveServiceURL(key domain.ServiceKey) string {
	settings := s.deps.Store.Settings()
	ov, _ := s.deps.Store.Override(key)
	return domain.BuildURL(settings, key, ov, s.discoveredPort(key))
}

// handleCreateShortcut deploys a new desktop shortcut for a Docker service
// (key != "") or a standalone custom external URL (key == "" && url != "").
func (s *Server) handleCreateShortcut(w http.ResponseWriter, r *http.Request) {
	if s.deps.Fnos == nil {
		writeErr(w, http.StatusServiceUnavailable, "desktop manager not configured")
		return
	}
	var body struct {
		Key         domain.ServiceKey `json:"key"`
		Slug        string            `json:"slug"`
		DisplayName string            `json:"display_name"`
		URL         string            `json:"url"`
		OpenType    string            `json:"open_type"`
		AllUsers    *bool             `json:"all_users"`
		IconID      string            `json:"icon_id"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	isCustom := body.Key == ""
	settings := s.deps.Store.Settings()
	var (
		displayName string
		slug        string
		targetURL   string
		iconID      string
		ov          domain.ServiceOverride
	)
	if isCustom {
		displayName = strings.TrimSpace(body.DisplayName)
		if displayName == "" {
			writeErr(w, http.StatusBadRequest, "请填写显示名称")
			return
		}
		targetURL = parseHTTPURL(body.URL)
		if targetURL == "" {
			writeErr(w, http.StatusBadRequest, "请填写有效的 http:// 或 https:// 地址")
			return
		}
		slug = strings.TrimSpace(body.Slug)
		if slug == "" {
			slug = domain.DeriveSlug(displayName, domain.ShortHash("custom", displayName, targetURL))
			if _, exists := s.deps.Store.Shortcut(slug); exists {
				slug = domain.DeriveSlug(displayName, domain.ShortHash("custom", displayName, targetURL, fmt.Sprint(s.now().UnixNano())))
			}
		}
		iconID = strings.TrimSpace(body.IconID)
	} else {
		displayName = body.DisplayName
		if displayName == "" {
			displayName = s.serviceDisplayName(body.Key)
		}
		slug = body.Slug
		if slug == "" {
			slug = domain.DeriveSlug(displayName, domain.ShortHash(string(body.Key), body.DisplayName))
		}
		ov, _ = s.deps.Store.Override(body.Key)
		targetURL = s.resolveServiceURL(body.Key)
		iconID = serviceIconID(body.Key, ov)
	}
	// Defaults cascade: explicit request -> per-service override -> global
	// setting -> builtin. A missing all_users must NOT be read as false.
	openType := body.OpenType
	if openType == "" {
		openType = settings.DefaultOpenType
	}
	if openType == "" {
		openType = "url"
	}
	allUsers := settings.DefaultAllUsers
	if !isCustom && ov.AllUsers != nil {
		allUsers = *ov.AllUsers
	}
	if body.AllUsers != nil {
		allUsers = *body.AllUsers
	}
	req := FnosDeployRequest{
		Key:         body.Key,
		Slug:        slug,
		DisplayName: displayName,
		URL:         targetURL,
		OpenType:    openType,
		AllUsers:    allUsers,
		IconID:      iconID,
	}
	if err := s.prepareShortcutIcon(&req); err != nil {
		writeErr(w, http.StatusInternalServerError, "prepare desktop icon: "+err.Error())
		return
	}
	record, err := s.deps.Fnos.Deploy(req)
	if err != nil {
		writeErr(w, statusForError(err), "deploy failed: "+err.Error())
		return
	}
	record, err = s.deps.Store.UpsertShortcut(record)
	if err != nil {
		writeErr(w, statusForError(err), "save shortcut: "+err.Error())
		return
	}
	if err := s.deps.Store.WriteTarget(record.Slug, record.URL); err != nil {
		writeErr(w, statusForError(err), "write target: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"shortcut": record})
}

// serviceDisplayName resolves a readable name for a key from overrides or
// discovery.
func (s *Server) serviceDisplayName(key domain.ServiceKey) string {
	if ov, ok := s.deps.Store.Override(key); ok && ov.DisplayName != "" {
		return ov.DisplayName
	}
	if s.deps.Discovery != nil && s.deps.Discovery.Available() {
		if containers, err := s.deps.Discovery.List(); err == nil {
			for _, v := range discovery.BuildViews(containers, nil) {
				if v.Key == key {
					return v.DisplayName
				}
			}
		}
	}
	_, _, service := parseServiceKey(key)
	if service != "" {
		return service
	}
	return string(key)
}

// handleUpdateShortcut applies body overrides on top of the stored record
// and redeploys it.
func (s *Server) handleUpdateShortcut(w http.ResponseWriter, r *http.Request) {
	if s.deps.Fnos == nil {
		writeErr(w, http.StatusServiceUnavailable, "desktop manager not configured")
		return
	}
	slug := r.PathValue("slug")
	record, ok := s.deps.Store.Shortcut(slug)
	if !ok {
		writeErr(w, http.StatusNotFound, "shortcut not found")
		return
	}
	var body struct {
		Slug        string  `json:"slug"`
		DisplayName string  `json:"display_name"`
		URL         string  `json:"url"`
		OpenType    string  `json:"open_type"`
		AllUsers    *bool   `json:"all_users"`
		IconID      *string `json:"icon_id"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	req := FnosDeployRequest{
		Key:         record.Key,
		Slug:        record.Slug,
		DisplayName: record.DisplayName,
		URL:         record.URL,
		OpenType:    record.OpenType,
		AllUsers:    record.AllUsers,
		IconID:      record.IconID,
	}
	if body.DisplayName != "" {
		req.DisplayName = body.DisplayName
	}
	if body.URL != "" {
		cleanURL := parseHTTPURL(body.URL)
		if cleanURL == "" {
			writeErr(w, http.StatusBadRequest, "请填写有效的 http:// 或 https:// 地址")
			return
		}
		req.URL = cleanURL
	}
	if body.OpenType != "" {
		req.OpenType = body.OpenType
	}
	if body.AllUsers != nil {
		req.AllUsers = *body.AllUsers
	}
	if body.IconID != nil {
		req.IconID = strings.TrimSpace(*body.IconID)
	}
	if err := s.prepareShortcutIcon(&req); err != nil {
		writeErr(w, http.StatusInternalServerError, "prepare desktop icon: "+err.Error())
		return
	}
	updated, err := s.deps.Fnos.Update(record, req)
	if err != nil {
		writeErr(w, statusForError(err), "update failed: "+err.Error())
		return
	}
	updated, err = s.deps.Store.UpsertShortcut(updated)
	if err != nil {
		writeErr(w, statusForError(err), "save shortcut: "+err.Error())
		return
	}
	if err := s.deps.Store.WriteTarget(updated.Slug, updated.URL); err != nil {
		writeErr(w, statusForError(err), "write target: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"shortcut": updated})
}

// handleDeleteShortcut removes a shortcut from desktop and store.
func (s *Server) handleDeleteShortcut(w http.ResponseWriter, r *http.Request) {
	if s.deps.Fnos == nil {
		writeErr(w, http.StatusServiceUnavailable, "desktop manager not configured")
		return
	}
	slug := r.PathValue("slug")
	if _, ok := s.deps.Store.Shortcut(slug); !ok {
		writeErr(w, http.StatusNotFound, "shortcut not found")
		return
	}
	if err := s.deps.Fnos.Remove(slug); err != nil {
		writeErr(w, statusForError(err), "desktop removal failed: "+err.Error())
		return
	}
	if _, err := s.deps.Store.DeleteShortcut(slug); err != nil && !errors.Is(err, domain.ErrNotFound) {
		writeErr(w, statusForError(err), "delete record: "+err.Error())
		return
	}
	if err := s.deps.Store.RemoveTarget(slug); err != nil {
		writeErr(w, statusForError(err), "remove target: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleReconcile runs the desktop manager reconciliation over all records.
func (s *Server) handleReconcile(w http.ResponseWriter, r *http.Request) {
	if s.deps.Fnos == nil {
		writeErr(w, http.StatusServiceUnavailable, "desktop manager not configured")
		return
	}
	records := s.deps.Store.Shortcuts()
	reports := s.deps.Fnos.Reconcile(records, s.isSourceAlive, s.desiredURL)
	if reports == nil {
		reports = []FnosStatusReport{}
	}
	for i := range reports {
		reports[i].Record = s.presentShortcut(reports[i].Record)
	}
	writeJSON(w, http.StatusOK, map[string]any{"reports": reports})
}

// isSourceAlive reports whether the Docker side of a record still exists.
// Standalone custom shortcuts (key == "") have no Docker source and are always alive.
func (s *Server) isSourceAlive(key domain.ServiceKey) bool {
	if key == "" {
		return true
	}
	if s.deps.Discovery == nil || !s.deps.Discovery.Available() {
		return true
	}
	containers, err := s.deps.Discovery.List()
	if err != nil {
		return true
	}
	kind, project, service := parseServiceKey(key)
	for _, c := range containers {
		name := ""
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		switch kind {
		case "compose":
			if c.Labels["com.docker.compose.project"] == project && c.Labels["com.docker.compose.service"] == service {
				return true
			}
		case "standalone":
			if name == service {
				return true
			}
		}
	}
	return false
}

// desiredURL computes the URL a shortcut should point to now.
func (s *Server) desiredURL(key domain.ServiceKey) string {
	if key == "" {
		return ""
	}
	settings := s.deps.Store.Settings()
	ov, _ := s.deps.Store.Override(key)
	return domain.BuildURL(settings, key, ov, s.syncPort(settings, ov, key))
}

// handleGoRedirect serves /go/<slug>: redirect to the freshest stored
// target, which makes host changes take effect without reinstalling.
func (s *Server) handleGoRedirect(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if domain.ValidateSlug(slug) != nil {
		writeErr(w, http.StatusNotFound, "unknown shortcut")
		return
	}
	url := s.targetURL(slug)
	if url == "" {
		writeErr(w, http.StatusNotFound, "unknown shortcut")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, url, http.StatusFound)
}

// targetURL prefers the .url target file and falls back to the record.
func (s *Server) targetURL(slug string) string {
	if s.deps.Store != nil {
		if data, err := os.ReadFile(filepath.Join(s.deps.Store.Dir(), "targets", slug+".url")); err == nil {
			if v := strings.TrimSpace(string(data)); v != "" {
				return domain.SanitizeURL(v)
			}
		}
		if rec, ok := s.deps.Store.Shortcut(slug); ok {
			return domain.SanitizeURL(rec.URL)
		}
	}
	return ""
}

// handleServiceIconGet serves the icon for a service key: the stored
// override id wins, then the key-derived id. Cached results are served
// directly unless they are stale: a cache without a .meta marker predates
// and text tiles older than 60s are re-resolved, so a container that
// just came up (or an upgrade) does not keep a dead letter tile forever.
// upload / favicon / mirror results are long-lived.
func (s *Server) handleServiceIconGet(w http.ResponseWriter, r *http.Request) {
	key := domain.ServiceKey(r.PathValue("key"))
	if key == "" || s.deps.Icons == nil {
		writeErr(w, http.StatusNotFound, "icon not found")
		return
	}
	size := icons.SizeSmall
	switch r.URL.Query().Get("size") {
	case "256":
		size = icons.SizeLarge
	case "64", "":
	default:
		writeErr(w, http.StatusBadRequest, "size must be 64 or 256")
		return
	}
	ov, _ := s.deps.Store.Override(key)
	set, cached, err := s.serviceIconSet(key, serviceIconID(key, ov))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "save icon: "+err.Error())
		return
	}
	data := set.Small
	if size == icons.SizeLarge {
		data = set.Large
	}
	w.Header().Set("Content-Type", "image/png")
	if cached {
		w.Header().Set("Cache-Control", "public, max-age=3600")
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func serviceIconID(key domain.ServiceKey, ov domain.ServiceOverride) string {
	if ov.IconID != "" {
		return ov.IconID
	}
	return IconIDForService(key)
}

func (s *Server) serviceIconSet(key domain.ServiceKey, id string) (icons.IconSet, bool, error) {
	source, hasMeta := s.deps.Icons.Source(id)
	if source == "default" {
		return icons.FromText(s.serviceDisplayName(key), string(key)), true, nil
	}
	if hasMeta && (source != "text" || !s.textTileStale(id)) {
		if set, ok := s.deps.Icons.GetSet(id); ok {
			return set, true, nil
		}
	}
	in := s.serviceIconInputs(key)
	set, source, err := s.deps.Icons.Resolve(in)
	if err != nil {
		set = icons.FromText(in.DisplayName, in.Image)
		source = "text"
	}
	err = s.deps.Icons.SaveWithSource(id, set, source)
	return set, false, err
}

// Use the same rendered artwork that the launchpad serves, even when the
// browser has cached its image and the deployment happens on a cold cache.
func (s *Server) prepareShortcutIcon(req *FnosDeployRequest) error {
	if s.deps.Icons == nil {
		return nil
	}
	if req.Key == "" {
		req.IconID = s.customIconID(req.IconID)
		req.Icons, _ = s.deps.Icons.GetSet(req.IconID)
		return nil
	}
	ov, _ := s.deps.Store.Override(req.Key)
	req.IconID = serviceIconID(req.Key, ov)
	set, _, err := s.serviceIconSet(req.Key, req.IconID)
	req.Icons = set
	return err
}

// textTileStale reports whether the cached text tile for id is older
// than the 60s refresh window. A missing stamp counts as stale.
func (s *Server) textTileStale(id string) bool {
	if s.deps.Now == nil {
		return false
	}
	stamp := s.deps.Icons.MetaStamp(id)
	if stamp == 0 {
		return true
	}
	return s.deps.Now().Unix()-stamp > 60
}

// handleServiceIconRefresh forces a fresh icon resolution for a service
// (site favicon, mirror, text tile) and pins the result on the override.
func (s *Server) handleServiceIconRefresh(w http.ResponseWriter, r *http.Request) {
	key := domain.ServiceKey(r.PathValue("key"))
	if key == "" || s.deps.Icons == nil {
		writeErr(w, http.StatusServiceUnavailable, "icon pipeline not configured")
		return
	}
	in := s.serviceIconInputs(key)
	set, source, err := s.deps.Icons.Resolve(in)
	if err != nil {
		set = icons.FromText(in.DisplayName, in.Image)
		source = "text"
	}
	id := IconIDForService(key)
	if err := s.deps.Icons.SaveWithSource(id, set, source); err != nil {
		writeErr(w, statusForError(err), "save icon: "+err.Error())
		return
	}
	ov, _ := s.deps.Store.Override(key)
	ov.IconID = id
	if err := s.deps.Store.SetOverride(key, ov); err != nil {
		writeErr(w, statusForError(err), "pin icon: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": id, "source": source})
}

// handleIconsClearAuto drops every non-upload cached icon (text tiles,
// favicons, mirror fetches) so the next render re-resolves them with the
// current pipeline settings. User uploads are never touched.
func (s *Server) handleIconsClearAuto(w http.ResponseWriter, r *http.Request) {
	if s.deps.Icons == nil {
		writeErr(w, http.StatusServiceUnavailable, "icon pipeline not configured")
		return
	}
	removed, err := s.deps.Icons.ClearAuto()
	if err != nil {
		writeErr(w, statusForError(err), "clear icons: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"removed": removed})
}

// handleCustomIconUpload accepts an uploaded image for a standalone custom
// desktop shortcut and stores it under a unique custom-<hash> icon id.
func (s *Server) handleCustomIconUpload(w http.ResponseWriter, r *http.Request) {
	if s.deps.Icons == nil {
		writeErr(w, http.StatusServiceUnavailable, "icon pipeline not configured")
		return
	}
	var data []byte
	contentType := r.Header.Get("Content-Type")
	if strings.HasPrefix(contentType, "multipart/form-data") {
		if err := r.ParseMultipartForm(maxIconUploadBytes); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid multipart body: "+err.Error())
			return
		}
		file, _, err := r.FormFile("icon")
		if err != nil {
			writeErr(w, http.StatusBadRequest, "missing multipart file field \"icon\"")
			return
		}
		defer file.Close()
		data, err = io.ReadAll(io.LimitReader(file, maxIconUploadBytes))
		if err != nil {
			writeErr(w, http.StatusBadRequest, "read upload: "+err.Error())
			return
		}
	} else {
		var body struct {
			Data string `json:"data"`
		}
		if err := decodeJSON(r, &body); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		decoded, err := base64.StdEncoding.DecodeString(body.Data)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "icon data is not valid base64: "+err.Error())
			return
		}
		data = decoded
	}
	set, err := icons.FromUpload(data)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "unsupported image: "+err.Error())
		return
	}
	id := "custom-" + domain.ShortHash("upload", fmt.Sprint(s.now().UnixNano()), fmt.Sprint(len(data)))
	if err := s.deps.Icons.SaveWithSource(id, set, "upload"); err != nil {
		writeErr(w, statusForError(err), "save icon: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": id, "source": "upload"})
}

// handleCustomIconFetch fetches a favicon / mirror icon for an external URL
// and stores it as a long-lived custom icon id.
func (s *Server) handleCustomIconFetch(w http.ResponseWriter, r *http.Request) {
	if s.deps.Icons == nil {
		writeErr(w, http.StatusServiceUnavailable, "icon pipeline not configured")
		return
	}
	var body struct {
		URL  string `json:"url"`
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	cleanURL := parseHTTPURL(body.URL)
	if cleanURL == "" {
		writeErr(w, http.StatusBadRequest, "请先填写有效的 http:// 或 https:// 地址")
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = cleanURL
	}
	set, source, err := s.deps.Icons.Resolve(icons.ResolveInput{
		DisplayName: name,
		TargetURL:   cleanURL,
		Running:     true,
	})
	if err != nil {
		set = icons.FromText(name, "")
		source = "text"
	}
	id := "custom-" + domain.ShortHash("fetch", cleanURL, name, fmt.Sprint(s.now().UnixNano()))
	if err := s.deps.Icons.SaveWithSource(id, set, "upload"); err != nil {
		writeErr(w, statusForError(err), "save icon: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": id, "source": source})
}

// handleCustomIconDefault generates a letter-tile icon for a custom shortcut.
func (s *Server) handleCustomIconDefault(w http.ResponseWriter, r *http.Request) {
	if s.deps.Icons == nil {
		writeErr(w, http.StatusServiceUnavailable, "icon pipeline not configured")
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = "?"
	}
	set := icons.FromText(name, "")
	id := "custom-" + domain.ShortHash("default", name, fmt.Sprint(s.now().UnixNano()))
	if err := s.deps.Icons.SaveWithSource(id, set, "default"); err != nil {
		writeErr(w, statusForError(err), "save icon: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": id, "source": "default"})
}

// handleServiceIconDefault resets a service icon to the generated letter
// tile (source "default"). This is a user-explicit choice: the result is
// long-lived like an upload - not touched by the 60s text-tile refresh or
// by ClearAuto.
func (s *Server) handleServiceIconDefault(w http.ResponseWriter, r *http.Request) {
	key := domain.ServiceKey(r.PathValue("key"))
	if key == "" || s.deps.Icons == nil {
		writeErr(w, http.StatusServiceUnavailable, "icon pipeline not configured")
		return
	}
	in := s.serviceIconInputs(key)
	set := icons.FromText(in.DisplayName, in.Image)
	id := IconIDForService(key)
	if err := s.deps.Icons.SaveWithSource(id, set, "default"); err != nil {
		writeErr(w, statusForError(err), "save icon: "+err.Error())
		return
	}
	ov, _ := s.deps.Store.Override(key)
	ov.IconID = id
	if err := s.deps.Store.SetOverride(key, ov); err != nil {
		writeErr(w, statusForError(err), "pin icon: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": id, "source": "default"})
}

// serviceIconInputs collects everything the icon pipeline needs for one
// service: image name, display name, the direct local probe URL and the
// user-visible target URL. The local URL hits the container port on
// loopback - milliseconds, unaffected by NAT hairpin or DNS. BuildViews
// does not fill v.URL, so the target URL is joined here from settings +
// override + discovered port.
func (s *Server) serviceIconInputs(key domain.ServiceKey) icons.ResolveInput {
	in := icons.ResolveInput{DisplayName: s.serviceDisplayName(key)}
	if s.deps.Discovery == nil || !s.deps.Discovery.Available() {
		return in
	}
	containers, err := s.deps.Discovery.List()
	if err != nil {
		return in
	}
	var port int
	for _, v := range discovery.BuildViews(containers, s.deps.Discovery.Inspect) {
		if v.Key != key {
			continue
		}
		in.Image = v.Image
		in.Running = v.State == "running"
		port = v.Port
		break
	}
	settings := s.deps.Store.Settings()
	ov, _ := s.deps.Store.Override(key)
	if ov.Port > 0 {
		port = ov.Port
	}
	in.TargetURL = domain.BuildURL(settings, key, ov, port)
	if in.Running && port > 0 {
		scheme := settings.DefaultScheme.Normalize()
		if ov.Scheme != "" {
			scheme = ov.Scheme.Normalize()
		}
		path := ov.Path
		if path == "" {
			path = "/"
		}
		in.LocalURL = domain.SanitizeURL(string(scheme) + "://127.0.0.1:" + fmt.Sprint(port) + path)
	}
	return in
}
