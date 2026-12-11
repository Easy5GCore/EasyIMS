package observability

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
)

//go:embed dashboards/*.json
var dashboardFS embed.FS

// Dashboard is a provisioned Grafana dashboard.
type Dashboard struct {
	UID         string   `json:"uid"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	// File is the JSON file's name in DashboardsDir.
	File string `json:"file"`
	// URL is the dashboard's path behind the proxy.
	URL  string `json:"url"`
	JSON []byte `json:"-"`
}

// Dashboards returns the dashboards EasyIMS provisions, the IMS overview
// first.
func Dashboards() ([]Dashboard, error) {
	entries, err := fs.ReadDir(dashboardFS, "dashboards")
	if err != nil {
		return nil, err
	}
	var out []Dashboard
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := fs.ReadFile(dashboardFS, path.Join("dashboards", e.Name()))
		if err != nil {
			return nil, err
		}
		var meta struct {
			UID         string   `json:"uid"`
			Title       string   `json:"title"`
			Description string   `json:"description"`
			Tags        []string `json:"tags"`
		}
		if err := json.Unmarshal(b, &meta); err != nil {
			return nil, fmt.Errorf("dashboard %s: %w", e.Name(), err)
		}
		if meta.UID == "" || meta.Title == "" {
			return nil, fmt.Errorf("dashboard %s: uid and title are required", e.Name())
		}
		if meta.Tags == nil {
			meta.Tags = []string{}
		}
		out = append(out, Dashboard{UID: meta.UID, Title: meta.Title, Description: meta.Description, Tags: meta.Tags,
			File: e.Name(), URL: SubPath + "d/" + meta.UID, JSON: b})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].UID == HomeDashboardUID) != (out[j].UID == HomeDashboardUID) {
			return out[i].UID == HomeDashboardUID
		}
		return out[i].File < out[j].File
	})
	return out, nil
}

// HomeDashboardUID is Grafana's home dashboard.
const HomeDashboardUID = "easyims-overview"
