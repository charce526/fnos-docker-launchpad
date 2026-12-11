package discovery

import (
	"encoding/json"
	"net"
	"strings"
	"testing"

	"docklaunch/internal/domain"
)

func mustList(t *testing.T, c *Client) []Container {
	t.Helper()
	containers, err := c.List()
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	return containers
}

func TestNewMockListBuildsViews(t *testing.T) {
	var gotPath string
	listJSON := `[
  {
    "Id": "abc123def4567890",
    "Names": ["/jellyfin"],
    "Image": "jellyfin/jellyfin:10",
    "State": "running",
    "Status": "Up 2 hours",
    "Labels": {"com.docker.compose.project": "media", "com.docker.compose.service": "jellyfin"},
    "Ports": [
      {"IP": "0.0.0.0", "PrivatePort": 8096, "PublicPort": 8096, "Type": "tcp"},
      {"IP": "::", "PrivatePort": 8096, "PublicPort": 8096, "Type": "tcp"},
      {"IP": "0.0.0.0", "PrivatePort": 8096, "PublicPort": 8096, "Type": "udp"}
    ]
  },
  {
    "Id": "def456abc7890000",
    "Names": ["/web"],
    "Image": "nginx:latest",
    "State": "running",
    "Status": "Up 1 hour",
    "Labels": {},
    "Ports": [
      {"IP": "0.0.0.0", "PrivatePort": 22, "PublicPort": 22, "Type": "tcp"},
      {"IP": "0.0.0.0", "PrivatePort": 8080, "PublicPort": 8080, "Type": "tcp"}
    ]
  }
]`
	c := NewMock(func(path string) ([]byte, error) {
		gotPath = path
		return []byte(listJSON), nil
	})
	containers := mustList(t, c)
	if gotPath != "/containers/json?all=1" {
		t.Fatalf("List() path = %q, want /containers/json?all=1", gotPath)
	}
	views := BuildViews(containers, nil)
	if len(views) != 2 {
		t.Fatalf("BuildViews() len = %d, want 2", len(views))
	}

	var jellyfin *domain.ServiceView
	var web *domain.ServiceView
	for i := range views {
		switch views[i].Key {
		case "compose:media:jellyfin":
			jellyfin = &views[i]
		case "standalone:web":
			web = &views[i]
		}
	}
	if jellyfin == nil {
		t.Fatalf("missing compose:media:jellyfin view, got keys %+v", views)
	}
	if web == nil {
		t.Fatalf("missing standalone:web view, got keys %+v", views)
	}

	if len(jellyfin.Ports) != 1 {
		t.Fatalf("jellyfin ports = %+v, want exactly 1 candidate", jellyfin.Ports)
	}
	p := jellyfin.Ports[0]
	if p.Port != 8096 || p.Protocol != "tcp" || p.Source != "bridge" {
		t.Fatalf("jellyfin candidate = %+v, want 8096 tcp bridge", p)
	}
	if jellyfin.Port != 8096 {
		t.Fatalf("jellyfin Port = %d, want 8096", jellyfin.Port)
	}
	if jellyfin.Service != "jellyfin" || jellyfin.Project != "media" || jellyfin.ContainerName != "jellyfin" {
		t.Fatalf("jellyfin identity = %+v", jellyfin)
	}

	if len(web.Ports) == 0 || web.Ports[0].Port != 8080 {
		t.Fatalf("web first candidate = %+v, want 8080 first", web.Ports)
	}
	if ScorePort(8080) <= ScorePort(22) {
		t.Fatalf("ScorePort(8080)=%d should exceed ScorePort(22)=%d", ScorePort(8080), ScorePort(22))
	}
	if web.Port != 8080 {
		t.Fatalf("web Port = %d, want 8080", web.Port)
	}
}

func TestBuildViewsMergesSameKey(t *testing.T) {
	containers := []Container{
		{
			ID:    "aaa1112223334445",
			Names: []string{"/app-1"},
			Image: "myapp:1.0",
			State: "running",
			Labels: map[string]string{
				"com.docker.compose.project": "proj",
				"com.docker.compose.service": "api",
			},
			Ports: []PortMapping{{IP: "0.0.0.0", PrivatePort: 9000, PublicPort: 9000, Type: "tcp"}},
		},
		{
			ID:    "bbb2223334445556",
			Names: []string{"/app-2"},
			Image: "myapp:1.1",
			State: "exited",
			Labels: map[string]string{
				"com.docker.compose.project": "proj",
				"com.docker.compose.service": "api",
			},
			Ports: []PortMapping{{IP: "0.0.0.0", PrivatePort: 9001, PublicPort: 9001, Type: "tcp"}},
		},
	}
	views := BuildViews(containers, nil)
	if len(views) != 1 {
		t.Fatalf("len(views) = %d, want 1 merged view", len(views))
	}
	v := views[0]
	if v.Key != "compose:proj:api" {
		t.Fatalf("Key = %q, want compose:proj:api", v.Key)
	}
	if v.State != "running" {
		t.Fatalf("State = %q, want running", v.State)
	}
	ports := map[int]bool{}
	for _, p := range v.Ports {
		ports[p.Port] = true
	}
	if !ports[9000] || !ports[9001] {
		t.Fatalf("ports = %+v, want 9000 and 9001 merged", v.Ports)
	}
}

func TestBuildViewsHostMode(t *testing.T) {
	container := Container{
		ID:    "ccc3334445556667",
		Names: []string{"/hostsvc"},
		Image: "custom/svc:2.0",
		State: "running",
		Ports: nil,
	}
	inspect := func(id string) (*InspectInfo, error) {
		if id != "ccc3334445556667" {
			t.Fatalf("inspect id = %q", id)
		}
		return &InspectInfo{
			NetworkMode:  "host",
			ExposedPorts: map[string]struct{}{"8096/tcp": {}},
		}, nil
	}
	views := BuildViews([]Container{container}, inspect)
	if len(views) != 1 {
		t.Fatalf("len(views) = %d, want 1", len(views))
	}
	v := views[0]
	if len(v.Ports) != 1 {
		t.Fatalf("ports = %+v, want 1 host-exposed candidate", v.Ports)
	}
	p := v.Ports[0]
	if p.Port != 8096 || p.Source != "host-exposed" {
		t.Fatalf("candidate = %+v, want 8096 host-exposed", p)
	}
	if v.Port != 8096 {
		t.Fatalf("Port = %d, want 8096", v.Port)
	}
	if v.State != "running" {
		t.Fatalf("State = %q, want running", v.State)
	}
}

func TestBuildViewsInfra(t *testing.T) {
	postgres := Container{
		ID:    "ddd4445556667778",
		Names: []string{"/db"},
		Image: "postgres:16",
		State: "running",
		Ports: []PortMapping{{IP: "0.0.0.0", PrivatePort: 5432, PublicPort: 5432, Type: "tcp"}},
	}
	nginx := Container{
		ID:    "eee5556667778889",
		Names: []string{"/proxy"},
		Image: "nginx",
		State: "running",
		Ports: []PortMapping{{IP: "0.0.0.0", PrivatePort: 80, PublicPort: 80, Type: "tcp"}},
	}
	views := BuildViews([]Container{postgres, nginx}, nil)
	if len(views) != 2 {
		t.Fatalf("len(views) = %d, want 2", len(views))
	}
	for _, v := range views {
		switch v.Image {
		case "postgres:16":
			if !v.IsInfra {
				t.Errorf("postgres:16 IsInfra = false, want true")
			}
		case "nginx":
			if v.IsInfra {
				t.Errorf("nginx IsInfra = true, want false")
			}
		}
	}
}

func TestIsInfraImage(t *testing.T) {
	cases := []struct {
		image string
		want  bool
	}{
		{"postgres:16", true},
		{"library/postgres", true},
		{"docker.io/library/postgres:16-alpine", true},
		{"bitnami/mariadb", true},
		{"nginx", false},
		{"mongo-express", false},
	}
	for _, tc := range cases {
		if got := IsInfraImage(tc.image); got != tc.want {
			t.Errorf("IsInfraImage(%q) = %v, want %v", tc.image, got, tc.want)
		}
	}
}

func TestInspectPath(t *testing.T) {
	var gotPath string
	c := NewMock(func(path string) ([]byte, error) {
		gotPath = path
		return []byte(`{"HostConfig":{"NetworkMode":"bridge"},"Config":{"ExposedPorts":{"80/tcp":{}}}}`), nil
	})
	info, err := c.Inspect("abc")
	if err != nil {
		t.Fatalf("Inspect() error = %v", err)
	}
	if gotPath != "/containers/abc/json" {
		t.Fatalf("Inspect() path = %q, want /containers/abc/json", gotPath)
	}
	if info.NetworkMode != "bridge" {
		t.Fatalf("NetworkMode = %q, want bridge", info.NetworkMode)
	}
	if _, ok := info.ExposedPorts["80/tcp"]; !ok {
		t.Fatalf("ExposedPorts = %+v, want 80/tcp", info.ExposedPorts)
	}
}

func TestScorePort(t *testing.T) {
	if !(ScorePort(80) > ScorePort(8080) && ScorePort(8080) > ScorePort(3306)) {
		t.Fatalf("want ScorePort(80) > ScorePort(8080) > ScorePort(3306), got %d %d %d",
			ScorePort(80), ScorePort(8080), ScorePort(3306))
	}
}

func TestDetectLANIPv4(t *testing.T) {
	addrs := DetectLANIPv4()
	for _, a := range addrs {
		ip := net.ParseIP(a)
		if ip == nil {
			t.Fatalf("DetectLANIPv4 returned non-IP %q", a)
		}
		if ip.IsLoopback() {
			t.Fatalf("DetectLANIPv4 returned loopback %q", a)
		}
	}
}

func TestScorePortFallbacks(t *testing.T) {
	if ScorePort(443) != 95 {
		t.Errorf("ScorePort(443) = %d, want 95", ScorePort(443))
	}
	if ScorePort(6379) != 5 {
		t.Errorf("ScorePort(6379) = %d, want 5", ScorePort(6379))
	}
	if ScorePort(80) != 100 {
		t.Errorf("ScorePort(80) = %d, want 100", ScorePort(80))
	}
}

func TestBuildViewsUnmarshalRoundTrip(t *testing.T) {
	raw := []byte(`{"Id":"id","Names":["/x"],"Image":"img","State":"running","Status":"Up","Ports":[{"IP":"0.0.0.0","PrivatePort":80,"PublicPort":80,"Type":"tcp"}]}`)
	var c Container
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatalf("unmarshal error = %v", err)
	}
	if !strings.HasSuffix(c.Names[0], "x") {
		t.Fatalf("Names = %+v", c.Names)
	}
	if len(c.Ports) != 1 || c.Ports[0].PublicPort != 80 {
		t.Fatalf("Ports = %+v", c.Ports)
	}
}

// TestDisplayNamePrefersContainerName: three NocoBase stacks all declare
// compose service "app" - the label must be the container_name, while the
// stable key stays compose:<container_name>:<service>... note the key
// uses the compose project, which the user named after the stack.
func TestDisplayNamePrefersContainerName(t *testing.T) {
	containers := []Container{
		{
			ID:     "aaa",
			Names:  []string{"/nocobase_todo"},
			Image:  "nocobase/nocobase:latest",
			State:  "running",
			Labels: map[string]string{"com.docker.compose.project": "nocobase_todo", "com.docker.compose.service": "app"},
		},
	}
	views := BuildViews(containers, nil)
	if len(views) != 1 {
		t.Fatalf("views = %d", len(views))
	}
	v := views[0]
	if v.DisplayName != "nocobase_todo" {
		t.Errorf("DisplayName = %q, want container name nocobase_todo", v.DisplayName)
	}
	if v.Key != "compose:nocobase_todo:app" {
		t.Errorf("Key = %q, want compose:nocobase_todo:app (unchanged)", v.Key)
	}
}

// TestMergePrefersRunningContainerInfo: when a stopped old container and a
// running new one share a key, the running container's name/image/status
// win.
func TestMergePrefersRunningContainerInfo(t *testing.T) {
	containers := []Container{
		{
			ID:     "old",
			Names:  []string{"/web-old"},
			Image:  "nginx:1.24",
			State:  "exited",
			Labels: map[string]string{"com.docker.compose.project": "web", "com.docker.compose.service": "app"},
		},
		{
			ID:     "new",
			Names:  []string{"/web-new"},
			Image:  "nginx:1.27",
			State:  "running",
			Labels: map[string]string{"com.docker.compose.project": "web", "com.docker.compose.service": "app"},
		},
	}
	views := BuildViews(containers, nil)
	if len(views) != 1 {
		t.Fatalf("views = %d, want merged", len(views))
	}
	v := views[0]
	if v.State != "running" {
		t.Errorf("State = %q, want running", v.State)
	}
	if v.ContainerName != "web-new" {
		t.Errorf("ContainerName = %q, want the running container web-new", v.ContainerName)
	}
	if v.Image != "nginx:1.27" {
		t.Errorf("Image = %q, want the running image", v.Image)
	}
}
