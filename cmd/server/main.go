// Command server runs the fnos-docker-launchpad HTTP API and desktop
// pipeline and embedded web page.
//
// The binary degrades gracefully: without an appcenter-cli it still serves
// the web UI and API (build-only mode), and without a reachable Docker
// socket the service catalog simply stays empty.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"docklaunch/internal/discovery"
	"docklaunch/internal/domain"
	"docklaunch/internal/fnos"
	"docklaunch/internal/httpapi"
	"docklaunch/internal/icons"
	"docklaunch/internal/store"
)

// version is reported by /api/health and -version; inject at build
// time with -ldflags "-X main.version=...".
var version = "1.0.0"

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))

	var (
		socketFlag       string
		portFlag         int
		dataFlag         string
		dockerSocket     string
		showVersion      bool
		cleanupDesktop   bool
		resetOnUninstall bool
		waitForUninstall string
	)
	flag.StringVar(&socketFlag, "socket", "", "unix socket path to listen on (empty = disabled)")
	flag.IntVar(&portFlag, "port", 0, "TCP port to listen on (0 = disabled)")
	flag.StringVar(&dataFlag, "data", "", "data directory (env DOCKLAUNCH_DATA_DIR wins, then TRIM_PKGVAR/data, then data)")
	flag.StringVar(&dockerSocket, "docker-socket", "", "Docker daemon socket path (default from stored settings or /var/run/docker.sock)")
	flag.BoolVar(&showVersion, "version", false, "print version and exit")
	flag.BoolVar(&cleanupDesktop, "cleanup-desktop", false, "remove managed desktop shortcuts and their saved records during uninstall")
	flag.BoolVar(&resetOnUninstall, "reset-on-uninstall", false, "remove managed shortcuts and reset the fnOS package data during uninstall")
	flag.StringVar(&waitForUninstall, "wait-for-uninstall", "", "installed executable path to wait for before cleaning up")
	flag.Parse()

	if showVersion {
		fmt.Println("fnos-docker-launchpad", version)
		return
	}

	dataDir := resolveDataDir(dataFlag)
	if cleanupDesktop || resetOnUninstall {
		if err := runUninstallCleanup(dataDir, resetOnUninstall, waitForUninstall); err != nil {
			slog.Error("uninstall cleanup failed", "err", err)
			os.Exit(1)
		}
		return
	}
	st, err := store.Open(dataDir)
	if err != nil {
		slog.Error("open store failed", "dir", dataDir, "err", err)
		os.Exit(1)
	}
	settings := st.Settings()
	if settings.HostIP == "" && settings.DefaultMode != domain.ModeDomain {
		if detected := discovery.DetectLANIPv4(); len(detected) > 0 {
			settings.HostIP = detected[0]
			if err := st.SetSettings(settings); err != nil {
				slog.Warn("autodetect host ip persist failed", "err", err)
			} else {
				slog.Info("autodetected host ip", "ip", settings.HostIP)
			}
		}
	}

	dockerSocketPath := dockerSocket
	if dockerSocketPath == "" {
		dockerSocketPath = settings.DockerSocket
	}
	if dockerSocketPath == "" {
		dockerSocketPath = discovery.DefaultSocketPath
	}

	discover := discovery.New(dockerSocketPath)
	iconPipeline := icons.New(dataDir, icons.Options{
		AllowRemote: settings.AllowRemoteIcon,
		InsecureTLS: settings.IgnoreTLSError,
	})

	fnosService := fnos.NewService(fnos.Options{
		CLI:     fnos.NewExecCLI(),
		DataDir: dataDir,
		Now:     time.Now,
		Logf:    func(format string, args ...any) { slog.Info(fmt.Sprintf(format, args...)) },
	})

	handler := httpapi.New(httpapi.Deps{
		Store:     st,
		Discovery: discover,
		Icons:     iconPipeline,
		Fnos:      &fnosDesktopManager{service: fnosService},
		Version:   version,
		Now:       time.Now,
	})

	mux := http.NewServeMux()
	mux.Handle("/", handler)

	listeners := openListeners(socketFlag, portFlag)
	if len(listeners) == 0 {
		portFlag = 8765
		slog.Info("no listener configured; using default port", "port", portFlag)
		listeners = openListeners("", portFlag)
	}

	srv := &http.Server{Handler: mux}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	isSourceAlive := sourceAliveFunc(discover)
	desiredURL := desiredURLFunc(st, discover)
	go reconcileOnce(st, fnosService, isSourceAlive, desiredURL)

	errCh := make(chan error, len(listeners))
	for _, ln := range listeners {
		go func(ln net.Listener) {
			slog.Info("http server listening", "addr", ln.Addr().String())
			errCh <- srv.Serve(ln)
		}(ln)
	}

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("http server failed", "err", err)
			stop()
			fnosService.Close()
			os.Exit(1)
		}
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Warn("shutdown incomplete", "err", err)
	}
	fnosService.Close()
	slog.Info("fnos-docker-launchpad server stopped")
}

func runUninstallCleanup(dataDir string, reset bool, installedBinary string) error {
	cli := fnos.NewExecCLI()
	if installedBinary != "" {
		waitCtx, cancelWait := context.WithTimeout(context.Background(), 2*time.Minute)
		err := waitForAppUninstall(waitCtx, cli.WithContext(waitCtx), installedBinary, time.Second)
		cancelWait()
		if err != nil {
			return err
		}
	}
	cleanupCtx, cancelCleanup := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancelCleanup()
	service := fnos.NewService(fnos.Options{DataDir: dataDir, CLI: cli.WithContext(cleanupCtx)})
	defer service.Close()
	if reset {
		return resetPackageData(os.Getenv("TRIM_PKGVAR"), dataDir, service)
	}
	st, err := store.Open(dataDir)
	if err != nil {
		return err
	}
	return clearDesktopShortcuts(st, service)
}

// Wait for fnOS to remove the main app before the cleanup issues package commands.
func waitForAppUninstall(ctx context.Context, cli fnos.CLI, installedBinary string, interval time.Duration) error {
	const appName = "fnos-docker-launchpad"
	if !filepath.IsAbs(installedBinary) || filepath.Base(installedBinary) != appName {
		return errors.New("invalid installed executable path for uninstall cleanup")
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var listErr error
	for ctx.Err() == nil {
		_, err := os.Lstat(installedBinary)
		if errors.Is(err, os.ErrNotExist) {
			var names []string
			names, listErr = cli.List()
			if listErr == nil && !slices.Contains(names, appName) && ctx.Err() == nil {
				return nil
			}
		} else if err != nil {
			return fmt.Errorf("check installed executable: %w", err)
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	return fmt.Errorf("wait for the main app to uninstall: %w", errors.Join(ctx.Err(), listErr))
}

func resetPackageData(pkgVar, dataDir string, service *fnos.Service) error {
	if !filepath.IsAbs(pkgVar) || filepath.Clean(dataDir) != filepath.Join(pkgVar, "data") {
		return errors.New("reset requires the fnOS package data directory")
	}
	root, err := os.OpenRoot(pkgVar)
	if err != nil {
		return fmt.Errorf("open package data directory: %w", err)
	}
	defer root.Close()
	if _, err := service.CleanupAll(); err != nil {
		return err
	}
	if err := root.RemoveAll("data"); err != nil {
		return fmt.Errorf("remove Docker Launchpad data: %w", err)
	}
	return nil
}

func clearDesktopShortcuts(st *store.Store, service *fnos.Service) error {
	if _, err := service.CleanupAll(); err != nil {
		return err
	}
	if err := st.RefreshTargets(nil); err != nil {
		return err
	}
	return st.ClearShortcuts()
}

// resolveDataDir resolves the data directory: flag > env
// DOCKLAUNCH_DATA_DIR > env TRIM_PKGVAR/data > "data".
func resolveDataDir(flagValue string) string {
	if v := strings.TrimSpace(flagValue); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("DOCKLAUNCH_DATA_DIR")); v != "" {
		return v
	}
	if pkgVar := strings.TrimSpace(os.Getenv("TRIM_PKGVAR")); pkgVar != "" {
		return filepath.Join(pkgVar, "data")
	}
	return "data"
}

// openListeners builds the configured listeners: -socket (unix, chmod 0666)
// and/or -port (tcp on 127.0.0.1 unless HOST overrides the host).
func openListeners(socketPath string, port int) []net.Listener {
	var out []net.Listener
	if socketPath != "" {
		// A previous crash leaves a dead socket file behind; bind would
		// fail with "address already in use" until it is removed.
		if fi, statErr := os.Stat(socketPath); statErr == nil && !fi.IsDir() {
			_ = os.Remove(socketPath)
		}
		ln, err := net.Listen("unix", socketPath)
		if err != nil {
			slog.Error("listen unix socket failed", "path", socketPath, "err", err)
			os.Exit(1)
		}
		if err := os.Chmod(socketPath, 0o666); err != nil {
			slog.Warn("chmod socket failed", "path", socketPath, "err", err)
		}
		out = append(out, ln)
	}
	if port > 0 {
		host := strings.TrimSpace(os.Getenv("HOST"))
		if host == "" {
			host = "127.0.0.1"
		}
		addr := net.JoinHostPort(host, strconv.Itoa(port))
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			slog.Error("listen tcp failed", "addr", addr, "err", err)
			os.Exit(1)
		}
		out = append(out, ln)
	}
	return out
}

// sourceAliveFunc reports whether the Docker side of a shortcut still runs.
// A missing or unreachable daemon counts as alive so reconciliation never
// deletes shortcuts just because discovery is down.
func sourceAliveFunc(discover *discovery.Client) func(domain.ServiceKey) bool {
	return func(key domain.ServiceKey) bool {
		if key == "" || !discover.Available() {
			return true
		}
		containers, err := discover.List()
		if err != nil {
			return true
		}
		kind, project, service := splitServiceKey(key)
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
}

// desiredURLFunc recomputes the canonical URL for a shortcut from stored
// settings, the override and live discovery state.
func desiredURLFunc(st *store.Store, discover *discovery.Client) func(domain.ServiceKey) string {
	return func(key domain.ServiceKey) string {
		if key == "" {
			return ""
		}
		settings := st.Settings()
		ov, _ := st.Override(key)
		port := 0
		if discover.Available() {
			if containers, err := discover.List(); err == nil {
				for _, view := range discovery.BuildViews(containers, nil) {
					if view.Key == key {
						port = view.Port
						break
					}
				}
			}
		}
		return domain.BuildURL(settings, key, ov, port)
	}
}

// reconcileOnce runs one desktop reconciliation pass and logs the summary.
func reconcileOnce(st *store.Store, fnosService *fnos.Service, isSourceAlive func(domain.ServiceKey) bool, desiredURL func(domain.ServiceKey) string) {
	records := st.Shortcuts()
	if len(records) == 0 {
		slog.Info("desktop reconcile skipped: no shortcuts stored")
		return
	}
	reports := fnosService.Reconcile(records, isSourceAlive, desiredURL)
	counts := map[domain.DesktopStatus]int{}
	for _, rep := range reports {
		counts[rep.Status]++
	}
	slog.Info("desktop reconcile done", "total", len(reports),
		"ok", counts[domain.DesktopOK],
		"out_of_sync", counts[domain.DesktopOutOfSync],
		"source_missing", counts[domain.DesktopSourceMissing],
		"desktop_missing", counts[domain.DesktopDesktopMissing])
}

// fnosDesktopManager adapts fnos.Service to httpapi.DesktopManager.
type fnosDesktopManager struct {
	service *fnos.Service
}

func (a *fnosDesktopManager) Deploy(req httpapi.FnosDeployRequest) (domain.ShortcutRecord, error) {
	return a.service.Deploy(toFnosDeployRequest(req))
}

func (a *fnosDesktopManager) Update(record domain.ShortcutRecord, req httpapi.FnosDeployRequest) (domain.ShortcutRecord, error) {
	return a.service.Update(record, toFnosDeployRequest(req))
}

func (a *fnosDesktopManager) Remove(slug string) error {
	return a.service.Remove(slug)
}

func (a *fnosDesktopManager) Reconcile(records []domain.ShortcutRecord, isSourceAlive func(domain.ServiceKey) bool, desiredURL func(domain.ServiceKey) string) []httpapi.FnosStatusReport {
	reports := a.service.Reconcile(records, isSourceAlive, desiredURL)
	out := make([]httpapi.FnosStatusReport, len(reports))
	for i, rep := range reports {
		out[i] = httpapi.FnosStatusReport{
			Record:     rep.Record,
			Status:     rep.Status,
			DesiredURL: rep.DesiredURL,
			Detail:     rep.Detail,
		}
	}
	return out
}

// toFnosDeployRequest converts the API request into the fnos request.
func toFnosDeployRequest(req httpapi.FnosDeployRequest) fnos.DeployRequest {
	return fnos.DeployRequest{
		Key:         req.Key,
		Slug:        req.Slug,
		DisplayName: req.DisplayName,
		URL:         req.URL,
		OpenType:    req.OpenType,
		AllUsers:    req.AllUsers,
		IconID:      req.IconID,
		Icons:       req.Icons,
	}
}

// splitServiceKey splits a ServiceKey into kind, project and service.
func splitServiceKey(key domain.ServiceKey) (kind, project, service string) {
	s := string(key)
	if rest, ok := strings.CutPrefix(s, "compose:"); ok {
		kind = "compose"
		project, service, _ = strings.Cut(rest, ":")
		return kind, project, service
	}
	if rest, ok := strings.CutPrefix(s, "standalone:"); ok {
		return "standalone", "", rest
	}
	return "", "", s
}
