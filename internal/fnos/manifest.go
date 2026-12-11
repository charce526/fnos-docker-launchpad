package fnos

import (
	"runtime"
	"strings"
)

// Generated sub-app package identity. These packages are generated on the
// user's fnOS device by charce526, so the developer signature and source
// URL point at this project itself.
const (
	// Maintainer is the developer / team name.
	Maintainer = "charce526"
	// MaintainerURL is the project homepage.
	MaintainerURL = "https://github.com/charce526/fnos-docker-launchpad"
	// Distributor is the publisher name.
	Distributor = "charce526"
)

// manifestField is one "key = value" line of the manifest.
type manifestField struct {
	Key   string
	Value string
}

// Manifest describes one fnOS application package's metadata.
//
// An ordered field slice plus constructor replaces the early giant
// fmt.Sprintf string concatenation: field order, indentation and
// conditional branches all lived in one unreadable blob where adding a
// field meant finding its place in hundreds of characters and leaking
// newlines easily.
//
// The field set strictly follows the fnOS developer documentation; only
// officially defined keys are written, nothing private.
type Manifest struct {
	fields []manifestField
}

// NewManifest creates the manifest and writes all mandatory fields.
//
// Field order deliberately matches the official documentation sections
// (basic info -> platform -> developer -> compatibility -> install ->
// desktop integration) so diffing against docs is easy.
func NewManifest(appName, displayName, desc string) *Manifest {
	m := &Manifest{}
	m.Set("appname", appName)
	m.Set("version", "1.0.0")
	m.Set("display_name", displayName)
	m.Set("desc", desc)
	m.Set("platform", desktopPlatform(runtime.GOARCH))
	m.Set("source", "thirdparty")
	m.Set("maintainer", Maintainer)
	m.Set("maintainer_url", MaintainerURL)
	m.Set("distributor", Distributor)
	m.Set("os_min_version", "0.9.0")
	m.Set("install_type", "root")
	m.Set("desktop_uidir", "ui")
	return m
}

func desktopPlatform(goarch string) string {
	if goarch == "arm64" {
		return "arm"
	}
	return "x86"
}

// Set adds or overwrites one field, keeping the position of the first
// insertion for stable, reviewable output.
func (m *Manifest) Set(key, value string) *Manifest {
	value = sanitizeManifestValue(value)
	for i := range m.fields {
		if m.fields[i].Key == key {
			m.fields[i].Value = value
			return m
		}
	}
	m.fields = append(m.fields, manifestField{Key: key, Value: value})
	return m
}

// WithLaunchName declares the desktop launch entry.
//
// The value must match the entry ID under {desktop_uidir}/config exactly,
// otherwise clicking the card finds no entry.
func (m *Manifest) WithLaunchName(name string) *Manifest {
	return m.Set("desktop_applaunchname", name)
}

// WithCheckPortDisabled declares checkport=false: this package has no
// resident process to probe, and with the default checkport=true the app
// center marks the icon abnormal when its probe fails.
func (m *Manifest) WithCheckPortDisabled() *Manifest {
	return m.Set("checkport", "false")
}

// Bytes renders the manifest text in stable order.
func (m *Manifest) Bytes() []byte {
	var b strings.Builder
	b.Grow(len(m.fields) * 48)
	// One line per field: "key = value" + LF only.
	for _, f := range m.fields {
		b.WriteString(f.Key)
		b.WriteString(" = ")
		b.WriteString(f.Value)
		b.WriteByte('\n')
	}
	return []byte(b.String())
}

// sanitizeManifestValue folds newlines away.
//
// The manifest is line-based "key = value" format; one newline inside a
// value breaks the file structure, and desc / display_name come from user
// input, so this must be sanitized here.
func sanitizeManifestValue(v string) string {
	v = strings.ReplaceAll(v, "\r\n", " ")
	v = strings.ReplaceAll(v, "\n", " ")
	v = strings.ReplaceAll(v, "\r", " ")
	return strings.TrimSpace(v)
}
