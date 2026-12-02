package manifest

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/anant-barlota/girvi-sdk/plugin/contract"
	"github.com/tetratelabs/wazero"
)

const wasiModule = "wasi_snapshot_preview1"

// alwaysGranted are host functions every plugin may import. http_request is
// not here: it needs somewhere to send requests, in http_hosts or a URL
// setting.
var alwaysGranted = map[string]bool{
	"input_len": true, "input_read": true, "output": true, "result_read": true, "log": true,
	"storage_get": true, "storage_set": true, "storage_delete": true, "wake_at": true,
}

// CheckImports refuses compiled code that imports something its manifest does
// not grant, or that Girvi could never call. Nothing in the plugin runs.
func (m Manifest) CheckImports(compiled wazero.CompiledModule) error {
	for _, f := range compiled.ImportedFunctions() {
		mod, name, _ := f.Import()
		switch {
		case mod == wasiModule:
		case mod == contract.HostModule && alwaysGranted[name]:
		case mod == contract.HostModule && name == "http_request":
			if !m.MayReachNetwork() {
				return errors.New(`the plugin makes network calls, but plugin.json lists no http_hosts and has no URL setting ("format": "uri")`)
			}
		default:
			return fmt.Errorf("the plugin asks for %s.%s, which Girvi does not provide", mod, name)
		}
	}
	if _, ok := compiled.ExportedFunctions()["on_event"]; !ok {
		return errors.New("plugin.wasm has no on_event function, so Girvi could never call it")
	}
	return nil
}

// MayReachNetwork reports whether the plugin may send any request: it lists
// http_hosts, or has a URL setting the shop types an address into.
func (m Manifest) MayReachNetwork() bool {
	return len(m.HTTPHosts) > 0 || len(m.URLSettings()) > 0
}

// URLSettings are the keys of the URL settings ("format": "uri"), in order:
// each an address the shop types that the plugin may send requests to.
func (m Manifest) URLSettings() []string {
	var keys []string
	for _, f := range m.Settings.Fields() {
		if f.Format == "uri" {
			keys = append(keys, f.Key)
		}
	}
	return keys
}

// HostGranted reports whether the plugin may send a request to u, and
// whether the grant reaches this computer or network on purpose (local). It
// may reach:
//   - An http_hosts entry: "name" or "name:port", that host on any port or on
//     that one, local only if the entry itself names a local address; or
//     "*.name", any subdomain, never local.
//   - The address the shop typed into a URL setting ("format": "uri"): its
//     exact scheme, host and port, so an https address is never sent plain
//     http. It is local only if the shop typed a local address (localhost, a
//     private IP, a .local name): a public name could be pointed at this
//     computer later, by whoever controls its DNS.
//
// Girvi also checks the address a granted name resolves to, at connect time:
// a grant that is not local never reaches this computer or network.
func (m Manifest) HostGranted(settings map[string]any, u *url.URL) (granted, local bool) {
	name := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	for _, f := range m.Settings.Fields() {
		typed, _ := settings[f.Key].(string)
		if f.Format != "uri" || typed == "" {
			continue
		}
		s, err := url.Parse(strings.TrimSpace(typed))
		if err == nil && s.Hostname() != "" && strings.EqualFold(s.Scheme, u.Scheme) && hostPort(s) == hostPort(u) {
			return true, LocalName(s.Hostname())
		}
	}
	for _, entry := range m.HTTPHosts {
		if suffix, ok := strings.CutPrefix(entry, "*"); ok {
			if strings.HasSuffix(name, suffix) {
				granted = true
			}
			continue
		}
		entryName, entryPort, _ := strings.Cut(entry, ":")
		if entryName == name && (entryPort == "" || name+":"+entryPort == hostPort(u)) {
			if LocalName(entryName) {
				return true, true
			}
			granted = true
		}
	}
	return granted, false
}

// hostPort is a URL's host as "name:port", lower case, with the scheme's
// default port filled in, so "example.com" and "example.com:443" compare equal.
func hostPort(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".") + ":" + port
}
