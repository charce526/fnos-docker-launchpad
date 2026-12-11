// Package discovery talks to the Docker daemon socket and turns containers
// into merged, scored service views.
package discovery

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"

	"docklaunch/internal/domain"
)

// DefaultSocketPath is the standard Docker daemon unix socket.
const DefaultSocketPath = "/var/run/docker.sock"

// PortMapping is one published port entry from the container list API.
type PortMapping struct {
	IP          string `json:"IP,omitempty"`
	PrivatePort int    `json:"PrivatePort"`
	PublicPort  int    `json:"PublicPort"`
	Type        string `json:"Type"`
}

// Container is one entry of the Docker container list API.
type Container struct {
	ID     string            `json:"Id"`
	Names  []string          `json:"Names"`
	Image  string            `json:"Image"`
	State  string            `json:"State"`
	Status string            `json:"Status"`
	Labels map[string]string `json:"Labels"`
	Ports  []PortMapping     `json:"Ports"`
}

// InspectInfo carries the inspect fields needed for host-network containers.
type InspectInfo struct {
	NetworkMode  string              `json:"NetworkMode"`
	ExposedPorts map[string]struct{} `json:"ExposedPorts"`
}

// inspectRaw mirrors the Docker inspect response with two small shadow
// structs so HostConfig.NetworkMode and Config.ExposedPorts flatten into
// InspectInfo during unmarshal.
type inspectRaw struct {
	HostConfig struct {
		NetworkMode string `json:"NetworkMode"`
	} `json:"HostConfig"`
	Config struct {
		ExposedPorts map[string]struct{} `json:"ExposedPorts"`
	} `json:"Config"`
}

// maxBodyBytes caps how much of a Docker API response is read.
const maxBodyBytes = 16 << 20

// Client reads the Docker daemon API over its unix socket.
type Client struct {
	socketPath string
	client     *http.Client
	get        func(path string) ([]byte, error)
}

// New creates a client for the daemon socket; empty path uses DefaultSocketPath.
func New(socketPath string) *Client {
	if socketPath == "" {
		socketPath = DefaultSocketPath
	}
	c := &Client{socketPath: socketPath}
	c.client = &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var dialer net.Dialer
				return dialer.DialContext(ctx, "unix", socketPath)
			},
		},
	}
	c.get = func(path string) ([]byte, error) {
		resp, err := c.client.Get("http://docker" + path)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("docker API %s returned status %d", path, resp.StatusCode)
		}
		return io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	}
	return c
}

// NewMock creates a client backed by a canned get function.
func NewMock(get func(path string) ([]byte, error)) *Client {
	return &Client{socketPath: "mock", get: get}
}

// Available reports whether the daemon socket is reachable.
func (c *Client) Available() bool {
	if c.client == nil {
		return true
	}
	conn, err := net.DialTimeout("unix", c.socketPath, 500*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// SocketPath returns the socket path in use.
func (c *Client) SocketPath() string { return c.socketPath }

// List returns all containers, running or stopped.
func (c *Client) List() ([]Container, error) {
	body, err := c.get("/containers/json?all=1")
	if err != nil {
		return nil, err
	}
	var containers []Container
	if err := json.Unmarshal(body, &containers); err != nil {
		return nil, err
	}
	return containers, nil
}

// Inspect returns flattened network mode and exposed ports for one container.
func (c *Client) Inspect(id string) (*InspectInfo, error) {
	body, err := c.get("/containers/" + id + "/json")
	if err != nil {
		return nil, err
	}
	var raw inspectRaw
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	return &InspectInfo{
		NetworkMode:  raw.HostConfig.NetworkMode,
		ExposedPorts: raw.Config.ExposedPorts,
	}, nil
}

// webPortScores ranks ports known to serve web UIs.
var webPortScores = map[int]int{
	80: 100, 443: 95, 8080: 90, 81: 85, 8096: 85, 3000: 80, 5244: 85,
	9000: 75, 8123: 80, 32400: 70, 8000: 70, 8008: 70, 8443: 70, 8888: 60,
	9090: 60, 5000: 65, 5001: 60, 8081: 70, 9001: 55, 5666: 55,
}

// infraPorts are known infrastructure ports that rarely serve a web UI.
var infraPorts = map[int]bool{
	22: true, 53: true, 3306: true, 5432: true, 6379: true, 6881: true,
	11211: true, 27017: true, 5984: true, 9092: true, 2181: true,
	25565: true, 1935: true, 873: true, 111: true,
}

// ScorePort ranks how likely a port serves a web UI.
func ScorePort(port int) int {
	if score, ok := webPortScores[port]; ok {
		return score
	}
	if infraPorts[port] {
		return 5
	}
	if port < 1024 {
		return 40
	}
	return 30
}

// infraImages are known infrastructure image base names.
var infraImages = map[string]bool{
	"postgres": true, "mysql": true, "mariadb": true, "redis": true,
	"memcached": true, "mongo": true, "mongodb": true, "rabbitmq": true,
	"etcd": true, "influxdb": true, "clickhouse": true, "nats": true,
	"zookeeper": true,
}

// IsInfraImage reports whether the image is a known non-web infrastructure
// service. Registry host, tag, and digest are stripped before matching.
func IsInfraImage(image string) bool {
	name := image
	if i := strings.Index(name, "@"); i >= 0 {
		name = name[:i]
	}
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		name = name[:i]
	}
	parts := strings.Split(name, "/")
	if len(parts) > 1 && (strings.ContainsAny(parts[0], ".:") || parts[0] == "localhost") {
		parts = parts[1:]
	}
	return infraImages[strings.ToLower(parts[len(parts)-1])]
}

// mergeAcc accumulates merged candidates for one service key.
type mergeAcc struct {
	view     domain.ServiceView
	byPublic map[int]int
}

// addCandidate dedupes by public port, preferring tcp over udp.
func addCandidate(acc *mergeAcc, cand domain.PortCandidate) {
	if idx, ok := acc.byPublic[cand.Port]; ok {
		if acc.view.Ports[idx].Protocol == "udp" && cand.Protocol == "tcp" {
			acc.view.Ports[idx] = cand
		}
		return
	}
	acc.byPublic[cand.Port] = len(acc.view.Ports)
	acc.view.Ports = append(acc.view.Ports, cand)
}

// parseExposedPort splits an exposed port key like "8096/tcp".
func parseExposedPort(key string) (int, string) {
	proto := "tcp"
	if i := strings.Index(key, "/"); i >= 0 {
		proto = strings.ToLower(key[i+1:])
		key = key[:i]
	}
	var port int
	if n, err := fmt.Sscanf(strings.TrimSpace(key), "%d", &port); err != nil || n != 1 {
		return 0, ""
	}
	return port, proto
}

// BuildViews merges containers into service views keyed by compose project
// and service or standalone container name, with deduplicated scored ports.
func BuildViews(containers []Container, inspect func(id string) (*InspectInfo, error)) []domain.ServiceView {
	accs := make([]*mergeAcc, 0, len(containers))
	byKey := map[domain.ServiceKey]*mergeAcc{}

	for i := range containers {
		c := &containers[i]
		name := ""
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		if name == "" {
			name = c.ID
			if len(name) > 12 {
				name = name[:12]
			}
		}
		project := c.Labels["com.docker.compose.project"]
		service := c.Labels["com.docker.compose.service"]
		key := domain.StandaloneKey(name)
		if project != "" && service != "" {
			key = domain.ComposeKey(project, service)
		} else {
			project = ""
			service = name
		}

		acc, ok := byKey[key]
		if !ok {
			acc = &mergeAcc{
				view:     domain.ServiceView{Key: key, Project: project, Service: service},
				byPublic: map[int]int{},
			}
			byKey[key] = acc
			accs = append(accs, acc)
		}
		// Prefer the info of a RUNNING container when several share a key:
		// the first-seen container may be an old stopped replica whose name
		// no longer matches what the user sees up and running.
		if c.State == "running" && acc.view.State != "running" {
			acc.view.ContainerName = name
			acc.view.Image = c.Image
			acc.view.Status = c.Status
		} else if acc.view.ContainerName == "" {
			acc.view.ContainerName = name
			acc.view.Image = c.Image
			acc.view.Status = c.Status
		}
		if c.State == "running" {
			acc.view.State = "running"
		} else if acc.view.State == "" {
			acc.view.State = c.State
		}

		before := len(acc.view.Ports)
		for _, pm := range c.Ports {
			if pm.PublicPort <= 0 {
				continue
			}
			addCandidate(acc, domain.PortCandidate{
				Port:     pm.PublicPort,
				Private:  pm.PrivatePort,
				Protocol: strings.ToLower(pm.Type),
				Source:   "bridge",
				Score:    ScorePort(pm.PublicPort),
			})
		}
		if len(acc.view.Ports) == before && inspect != nil {
			info, err := inspect(c.ID)
			if err == nil && info != nil && info.NetworkMode == "host" {
				for portKey := range info.ExposedPorts {
					port, proto := parseExposedPort(portKey)
					if port <= 0 {
						continue
					}
					if _, ok := acc.byPublic[port]; ok {
						continue
					}
					acc.byPublic[port] = len(acc.view.Ports)
					acc.view.Ports = append(acc.view.Ports, domain.PortCandidate{
						Port:     port,
						Protocol: proto,
						Source:   "host-exposed",
						Score:    ScorePort(port),
					})
				}
			}
		}
	}

	views := make([]domain.ServiceView, 0, len(accs))
	for _, acc := range accs {
		v := acc.view
		sort.SliceStable(v.Ports, func(i, j int) bool {
			if v.Ports[i].Score != v.Ports[j].Score {
				return v.Ports[i].Score > v.Ports[j].Score
			}
			return v.Ports[i].Port < v.Ports[j].Port
		})
		if len(v.Ports) > 0 {
			v.Port = v.Ports[0].Port
		}
		hasWeb := false
		for _, p := range v.Ports {
			if p.Score >= 60 {
				hasWeb = true
				break
			}
		}
		v.IsInfra = IsInfraImage(v.Image) && !hasWeb
		// Users identify containers by their Docker container_name -
		// compose service names are frequently identical (three NocoBase
		// stacks all declare service "app"). Keep the stable ServiceKey
		// untouched; only the display label changes.
		v.DisplayName = v.ContainerName
		if v.DisplayName == "" {
			v.DisplayName = v.Service
		}
		views = append(views, v)
	}

	sort.SliceStable(views, func(i, j int) bool {
		ci := strings.HasPrefix(string(views[i].Key), "compose:")
		cj := strings.HasPrefix(string(views[j].Key), "compose:")
		if ci != cj {
			return ci
		}
		if ci {
			if views[i].Project != views[j].Project {
				return views[i].Project < views[j].Project
			}
			return views[i].Service < views[j].Service
		}
		return views[i].Service < views[j].Service
	})
	return views
}

// DetectLANIPv4 returns deduplicated, sorted local IPv4 addresses, skipping
// loopback, virtual, and link-local interfaces.
// LANInterface is one detected IPv4 address with its interface name.
type LANInterface struct {
	IP    string `json:"ip"`
	Iface string `json:"iface"`
}

// lanIfacesPreferred ranks common LAN prefixes ahead of VPN / virtual taps.
var lanIfacesPreferred = []string{"eth", "enp", "ens", "eno", "lan", "ether"}

// DetectLANIPv4 returns just the addresses of DetectLANInterfaces.
func DetectLANIPv4() []string {
	var out []string
	for _, item := range DetectLANInterfaces() {
		out = append(out, item.IP)
	}
	return out
}

// DetectLANInterfaces lists every non-loopback / non-virtual IPv4 with its
// interface name. VPN and virtual NICs are kept (not dropped) but ranked
// after common LAN prefixes so the primary address leads.
func DetectLANInterfaces() []LANInterface {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	type ranked struct {
		item LANInterface
		rank int
	}
	var out []ranked
	seen := map[string]bool{}
	for _, iface := range ifaces {
		lower := strings.ToLower(iface.Name)
		if strings.HasPrefix(lower, "lo") || strings.HasPrefix(lower, "docker") ||
			strings.HasPrefix(lower, "br-") || strings.HasPrefix(lower, "veth") ||
			strings.HasPrefix(lower, "virbr") {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipnet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipnet.IP.To4()
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
				continue
			}
			s := ip.String()
			if seen[s] {
				continue
			}
			seen[s] = true
			rank := 1
			for _, pref := range lanIfacesPreferred {
				if strings.HasPrefix(lower, pref) {
					rank = 0
					break
				}
			}
			out = append(out, ranked{item: LANInterface{IP: s, Iface: iface.Name}, rank: rank})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].rank < out[j].rank })
	result := make([]LANInterface, 0, len(out))
	for _, item := range out {
		result = append(result, item.item)
	}
	return result
}
