package gleann

// Feature names reported by the REST health endpoint and the MCP health tool.
const FeatureUpstreamHeader = "upstream_header"

// HealthInfo is the shared health/capability payload of GET /health and the
// gleann_health MCP tool.
type HealthInfo struct {
	Status   string   `json:"status"`
	Version  string   `json:"version"`
	Engine   string   `json:"engine"`
	Features []string `json:"features"`
}

// BuildHealthInfo returns the health payload for a server version. Both REST
// and MCP call this so the version and feature list cannot drift apart.
func BuildHealthInfo(version string) HealthInfo {
	return HealthInfo{
		Status:   "ok",
		Version:  version,
		Engine:   "gleann-go",
		Features: []string{FeatureUpstreamHeader},
	}
}
