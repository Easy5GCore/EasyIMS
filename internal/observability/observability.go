// Package observability connects EasyIMS to the monitoring stack it
// installs (ADR-0019): Prometheus scrapes every IMS function and the host
// on loopback, and Grafana serves the dashboards. Grafana is reached only
// through easyims-api, which reverse-proxies /grafana/ and signs the user
// in with Grafana's auth.proxy headers.
package observability

// These values are shared by the rendered grafana.ini (internal/ims) and
// the proxy: they must agree.
const (
	// SubPath is where Grafana is served (root_url and serve_from_sub_path).
	SubPath = "/grafana/"
	// GrafanaSocket is Grafana's listener. A Unix socket, not a TCP port:
	// auth.proxy trusts whoever can reach Grafana, and only members of the
	// grafana group (easyims-api) can open this socket.
	GrafanaSocket = "/run/grafana/grafana.sock"
	// GrafanaOrigin is the origin of Grafana's root_url. The proxy presents
	// it as the Origin and Host of the requests it forwards, so Grafana's
	// CSRF and Live (WebSocket) origin checks see a same-origin request.
	GrafanaOrigin = "http://localhost"
	// GrafanaHost is the host part of GrafanaOrigin.
	GrafanaHost = "localhost"

	// HeaderUser, HeaderName and HeaderRole are the auth.proxy headers.
	HeaderUser = "X-WEBAUTH-USER"
	HeaderName = "X-WEBAUTH-NAME"
	HeaderRole = "X-WEBAUTH-ROLE"

	// DashboardsDir holds the provisioned dashboard JSON files.
	DashboardsDir = "/etc/grafana/dashboards/easyims"
	// DatasourceUID is the provisioned Prometheus data source.
	DatasourceUID = "easyims-prometheus"
	// FolderUID is the Grafana folder of the provisioned dashboards.
	FolderUID = "easyims"
)
