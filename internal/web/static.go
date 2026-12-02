package web

import (
	"embed"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strings"
)

// Run pnpm frontend:build before compiling release binaries. The source landing
// page keeps Go-only tests buildable; missing SPA assets fail explicitly at HTTP.
//
//go:embed assets
var staticAssets embed.FS

const (
	routeID   = `[0-9a-f-]{36}`
	routeUUID = `[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}`
	routeV4   = `[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}`
)

// Static navigation serves the same shell for approved direct links. It does
// not grant access to the data behind a page or act as a catch-all for APIs.
var uiRoute = regexp.MustCompile(`^/(?:` +
	`admin/backup-restore|` +
	`overview|search|administration|` +
	`switching(?:/(?:bonds|vlans|topology|openflow(?:/(?:flows|groups-meters|controllers))?|` +
	`(?:tunnels|mirrors)(?:/(?:new|` + routeID + `))?|(?:spanning-tree|isolation|multicast|qos)(?:/` + routeID + `)?))?|` +
	`(?:switching/)?(?:ports(?:/` + routeID + `(?:/vlan)?)?|bridges(?:/` + routeID + `)?|interfaces(?:/` + routeID + `(?:/(?:mtu|policing))?)?)|` +
	`changes/(?:candidate|drift|workspace(?:/diff)?|(?:candidates|validations|apply)/` + routeID + `|transactions(?:/` + routeID + `)?|checkpoints(?:/` + routeV4 + `)?)|` +
	`operations/(?:health|diagnostics|support-bundles?|packet-capture|(?:jobs|events|audit)(?:/` + routeID + `)?)|` +
	`admin/(?:settings|about|management-plane|management-network|configuration|configuration-transfer|ovs-lifecycle|access/(?:users|api-tokens|tls|aaa)|capabilities(?:/` + routeV4 + `)?)|` +
	`visibility(?:/(?:local-topology|dpdk|offload|(?:telemetry|statistics|neighbors|lldp|fdb|endpoints)(?:/` + routeUUID + `)?))?` +
	`)?$`)

func staticHandler(assets fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; font-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		if (r.Method != http.MethodGet && r.Method != http.MethodHead) || r.ContentLength != 0 || len(r.TransferEncoding) != 0 || r.URL.RawPath != "" {
			r.Close = true
			w.Header().Set("Connection", "close")
			http.Error(w, "Invalid static request", http.StatusBadRequest)
			return
		}
		name := "index.html"
		asset := strings.HasPrefix(r.URL.Path, "/assets/")
		if asset {
			name = strings.TrimPrefix(r.URL.Path, "/")
			if !fs.ValidPath(name) || path.Clean(name) != name || (path.Ext(name) != ".js" && path.Ext(name) != ".css") {
				http.NotFound(w, r)
				return
			}
		} else if !uiRoute.MatchString(r.URL.Path) {
			http.NotFound(w, r)
			return
		}
		body, err := fs.ReadFile(assets, "assets/spa/"+name)
		if err != nil {
			if !asset {
				http.Error(w, "UI assets unavailable. Build the frontend before packaging ovs-webd.", http.StatusServiceUnavailable)
			} else {
				http.NotFound(w, r)
			}
			return
		}
		w.Header().Set("Content-Type", mime.TypeByExtension(path.Ext(name)))
		if asset {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		if r.Method != http.MethodHead {
			_, _ = w.Write(body)
		}
	})
}
