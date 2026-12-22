// Package memory — REST fallback client.
//
// RemoteClient routes memory operations to a running gleann server's REST API
// (/api/blocks). The SQLite store (RFC 003) lets local processes (CLI, MCP
// server) open the same memory.sqlite concurrently, so this is an optional
// path rather than a way around bbolt's exclusive lock; it remains useful
// when a deployment prefers all writes to go through one server process.
package memory

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/tevfik/gleann/internal/auth"
	"github.com/tevfik/gleann/pkg/configpath"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	DefaultRemoteAddr = "http://localhost:8081"
	remoteProbePath   = "/health"
	remoteProbeTOms   = 200
)

// RemoteClient interacts with a running gleann server via REST.
type RemoteClient struct {
	base   string
	client *http.Client
}

// spawnDaemon builds the command that starts the daemon; tests replace it so
// that no real server is launched.
var spawnDaemon = spawnDaemonCmd

var (
	remoteMu      sync.RWMutex
	remoteVal     *RemoteClient
	lastProbeTime time.Time
	probeTTL      = 2 * time.Second
)

func probeAddress(addr string) bool {
	client := &http.Client{Timeout: remoteProbeTOms * time.Millisecond}
	resp, err := client.Get(addr + remoteProbePath)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2048))
	if err != nil {
		return false
	}
	var health struct {
		Engine  string `json:"engine"`
		Service string `json:"service"`
		Status  string `json:"status"`
	}
	if err := json.Unmarshal(body, &health); err != nil {
		return false
	}
	return health.Engine == "gleann-go" || health.Service == "gleann" || strings.HasPrefix(health.Engine, "gleann")
}

func normalizeURL(addr string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return ""
	}
	addr = strings.TrimRight(addr, "/")
	if strings.HasPrefix(addr, "http://") || strings.HasPrefix(addr, "https://") {
		return addr
	}
	if strings.HasPrefix(addr, ":") {
		return "http://localhost" + addr
	}
	if !strings.Contains(addr, "/") && !strings.Contains(addr, ":") {
		return "http://localhost:" + addr
	}
	return "http://" + addr
}

func readConfigServerAddr() string {
	dir, err := configpath.GetConfigDir()
	if err != nil {
		return ""
	}
	cfgPath := filepath.Join(dir, "config.json")
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return ""
	}
	var raw struct {
		ServerAddr string `json:"server_addr"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return ""
	}
	return strings.TrimSpace(raw.ServerAddr)
}

func readPIDServerAddr() string {
	dir, err := configpath.GetConfigDir()
	if err != nil {
		return ""
	}
	pidPath := filepath.Join(dir, "server.pid")
	data, err := os.ReadFile(pidPath)
	if err != nil {
		return ""
	}
	var p struct {
		Addr string `json:"addr"`
	}
	if err := json.Unmarshal(data, &p); err != nil {
		return ""
	}
	return strings.TrimSpace(p.Addr)
}

// Remote returns a cached RemoteClient if a gleann server is reachable.
// Candidates are probed in order:
//  1. GLEANN_REMOTE_ADDR (env var)
//  2. server_addr from ~/.gleann/config.json
//  3. addr from ~/.gleann/server.pid
//  4. DefaultRemoteAddr (http://localhost:8081)
//
// If GLEANN_REMOTE_ADDR is explicitly "off", remote connection is disabled and nil is returned.
// Re-probes periodically (every 2s).
func Remote() *RemoteClient {
	envAddr := os.Getenv("GLEANN_REMOTE_ADDR")
	if envAddr == "off" {
		return nil
	}

	remoteMu.RLock()
	if remoteVal != nil && time.Since(lastProbeTime) < probeTTL {
		c := remoteVal
		remoteMu.RUnlock()
		return c
	}
	remoteMu.RUnlock()

	remoteMu.Lock()
	defer remoteMu.Unlock()

	// Double check under lock
	if remoteVal != nil && time.Since(lastProbeTime) < probeTTL {
		return remoteVal
	}

	lastProbeTime = time.Now()

	var candidates []string
	addCandidate := func(raw string) {
		norm := normalizeURL(raw)
		if norm == "" {
			return
		}
		for _, c := range candidates {
			if c == norm {
				return
			}
		}
		candidates = append(candidates, norm)
	}

	if envAddr != "" {
		addCandidate(envAddr)
	} else {
		addCandidate(readConfigServerAddr())
		addCandidate(readPIDServerAddr())
		addCandidate(DefaultRemoteAddr)
	}

	for _, cand := range candidates {
		if probeAddress(cand) {
			remoteVal = &RemoteClient{
				base:   cand,
				client: newRemoteHTTPClient(),
			}
			return remoteVal
		}
	}

	remoteVal = nil
	return nil
}

// EnsureDaemon ensures a gleann daemon is running at addr.
// If not reachable, it auto-spawns `gleann serve` in the background.
func EnsureDaemon(addr string) (*RemoteClient, error) {
	if c := Remote(); c != nil {
		return c, nil
	}

	envAddr := os.Getenv("GLEANN_REMOTE_ADDR")
	if envAddr == "off" {
		return nil, fmt.Errorf("remote daemon disabled via GLEANN_REMOTE_ADDR=off")
	}

	if addr == "" {
		addr = envAddr
	}
	if addr == "" {
		addr = readConfigServerAddr()
	}
	if addr == "" {
		addr = DefaultRemoteAddr
	}
	addr = normalizeURL(addr)

	// Attempt to spawn gleann serve
	binPath, err := os.Executable()
	if err != nil {
		binPath = "gleann"
	}

	// Extract port or host:port
	serveAddr := addr
	if strings.HasPrefix(serveAddr, "http://") {
		serveAddr = strings.TrimPrefix(serveAddr, "http://")
	} else if strings.HasPrefix(serveAddr, "https://") {
		serveAddr = strings.TrimPrefix(serveAddr, "https://")
	}

	cmd := spawnDaemon(binPath, serveAddr)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("auto-spawn daemon: %w", err)
	}

	// Wait up to 2 seconds for daemon to become ready
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
		if probeAddress(addr) {
			remoteMu.Lock()
			lastProbeTime = time.Now()
			remoteVal = &RemoteClient{
				base:   addr,
				client: newRemoteHTTPClient(),
			}
			c := remoteVal
			remoteMu.Unlock()
			return c, nil
		}
	}

	return nil, fmt.Errorf("daemon at %s failed to become healthy within 2s", addr)
}

// NewRemoteClient creates a RemoteClient pointing to the given base URL.
func NewRemoteClient(baseURL string) *RemoteClient {
	return &RemoteClient{
		base:   strings.TrimRight(baseURL, "/"),
		client: newRemoteHTTPClient(),
	}
}

// ResetRemoteForTesting resets the cached RemoteClient singleton.
func ResetRemoteForTesting() {
	remoteMu.Lock()
	defer remoteMu.Unlock()
	remoteVal = nil
	lastProbeTime = time.Time{}
}

// AddScopedNote adds a scoped note (e.g. for session tracking) via REST.
func (r *RemoteClient) AddScopedNote(scope string, tier Tier, label, content string) (*Block, error) {
	return r.AddBlock(&Block{
		Scope:   scope,
		Tier:    tier,
		Label:   label,
		Content: content,
		Source:  "mcp-session",
	})
}

// ListScoped returns blocks filtered by scope and tier via REST.
func (r *RemoteClient) ListScoped(scope string, tier Tier) ([]Block, error) {
	u := fmt.Sprintf("%s/api/blocks?scope=%s", r.base, url.QueryEscape(scope))
	if tier != "" {
		u += "&tier=" + string(tier)
	}
	return r.fetchBlocks(u)
}

// ── Read operations ──────────────────────────────────────────────────────────

// List returns blocks for the specified tier, or all tiers if tier is empty.
func (r *RemoteClient) List(tier Tier) ([]Block, error) {
	u := r.base + "/api/blocks"
	if tier != "" {
		u += "?tier=" + string(tier)
	}
	return r.fetchBlocks(u)
}

// Search performs full-text search across memory blocks.
func (r *RemoteClient) Search(query string) ([]Block, error) {
	u := fmt.Sprintf("%s/api/blocks/search?q=%s", r.base, url.QueryEscape(query))
	return r.fetchBlocks(u)
}

// SearchScoped performs full-text search across memory blocks visible to a scope.
func (r *RemoteClient) SearchScoped(scope, query string) ([]Block, error) {
	u := fmt.Sprintf("%s/api/blocks/search?q=%s", r.base, url.QueryEscape(query))
	if scope != "" {
		u += "&scope=" + url.QueryEscape(scope)
	}
	return r.fetchBlocks(u)
}

// Stats returns memory store statistics.
func (r *RemoteClient) Stats() (Stats, error) {
	var stats Stats
	resp, err := r.client.Get(r.base + "/api/blocks/stats")
	if err != nil {
		return stats, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return stats, decodeError(resp)
	}
	if err := json.NewDecoder(resp.Body).Decode(&stats); err != nil {
		return stats, fmt.Errorf("decode stats: %w", err)
	}
	return stats, nil
}

// Context fetches the compiled LLM context window XML.
func (r *RemoteClient) Context(scope string) (string, error) {
	u := r.base + "/api/blocks/context?format=xml"
	if scope != "" {
		u += "&scope=" + url.QueryEscape(scope)
	}
	resp, err := r.client.Get(u)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", decodeError(resp)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read context: %w", err)
	}
	return string(body), nil
}

// ── Write operations ─────────────────────────────────────────────────────────

// Add creates a new memory block with basic fields.
func (r *RemoteClient) Add(tier Tier, label, content string, tags []string) (*Block, error) {
	return r.AddBlock(&Block{
		Tier:    tier,
		Label:   label,
		Content: content,
		Tags:    tags,
		Source:  "cli",
	})
}

// AddBlock writes a full memory block to the server.
func (r *RemoteClient) AddBlock(b *Block) (*Block, error) {
	body := map[string]any{
		"content":      b.Content,
		"tier":         string(b.Tier),
		"label":        b.Label,
		"tags":         b.Tags,
		"source":       b.Source,
		"metadata":     b.Metadata,
		"char_limit":   b.CharLimit,
		"scope":        b.Scope,
		"repo":         b.Repo,
		"paths":        b.Paths,
		"symbols":      b.Symbols,
		"commit":       b.Commit,
		"suspect":      b.Suspect,
		"stale_reason": b.StaleReason,
	}
	if b.ExpiresAt != nil {
		// Pass duration from now if expires in future.
		remaining := time.Until(*b.ExpiresAt)
		if remaining > 0 {
			body["expires_in"] = remaining.String()
		}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal block: %w", err)
	}
	resp, err := r.client.Post(r.base+"/api/blocks", "application/json", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		return nil, decodeError(resp)
	}
	var created Block
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		return nil, fmt.Errorf("decode block: %w", err)
	}
	return &created, nil
}

// Forget deletes blocks matching an exact ID or content query string. With
// all false, a content match of several blocks is refused with a
// *ForgetAmbiguousError (HTTP 409); all true sets ?all=true.
func (r *RemoteClient) Forget(idOrQuery string, all bool) (int, error) {
	u := fmt.Sprintf("%s/api/blocks/%s", r.base, url.PathEscape(idOrQuery))
	if all {
		u += "?all=true"
	}
	req, err := http.NewRequest(http.MethodDelete, u, nil)
	if err != nil {
		return 0, err
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusConflict {
		body, _ := io.ReadAll(resp.Body)
		var amb struct {
			Matches []ForgetMatch `json:"matches"`
		}
		if json.Unmarshal(body, &amb) == nil && len(amb.Matches) > 1 {
			return 0, &ForgetAmbiguousError{Query: idOrQuery, Matches: amb.Matches}
		}
		return 0, fmt.Errorf("server %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if resp.StatusCode != http.StatusOK {
		return 0, decodeError(resp)
	}
	var env struct {
		Deleted int `json:"deleted"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return 0, fmt.Errorf("decode delete: %w", err)
	}
	return env.Deleted, nil
}

// Clear removes all blocks in a tier (or all tiers if tier is empty).
func (r *RemoteClient) Clear(tier Tier) (int, error) {
	u := r.base + "/api/blocks"
	if tier != "" {
		u += "?tier=" + string(tier)
	}
	req, err := http.NewRequest(http.MethodDelete, u, nil)
	if err != nil {
		return 0, err
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, decodeError(resp)
	}
	var env struct {
		Cleared int `json:"cleared"`
		Deleted int `json:"deleted"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return 0, fmt.Errorf("decode clear: %w", err)
	}
	if env.Cleared > 0 {
		return env.Cleared, nil
	}
	return env.Deleted, nil
}

// Compact triggers memory compaction on the server, purging expired and unreliable blocks.
func (r *RemoteClient) Compact(minValidity float64) (int, error) {
	u := fmt.Sprintf("%s/api/blocks/compact?min_validity=%f", r.base, minValidity)
	resp, err := r.client.Post(u, "application/json", nil)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, decodeError(resp)
	}
	var env struct {
		Pruned int `json:"pruned"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return 0, fmt.Errorf("decode compact: %w", err)
	}
	return env.Pruned, nil
}

// ── Helpers ──────────────────────────────────────────────────────────────────

func (r *RemoteClient) fetchBlocks(u string) ([]Block, error) {
	resp, err := r.client.Get(u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, decodeError(resp)
	}
	var env struct {
		Blocks []Block `json:"blocks"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return nil, fmt.Errorf("decode blocks: %w", err)
	}
	return env.Blocks, nil
}

func decodeError(resp *http.Response) error {
	body, _ := io.ReadAll(resp.Body)
	var env struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &env) == nil && env.Error != "" {
		return fmt.Errorf("server %d: %s", resp.StatusCode, env.Error)
	}
	return fmt.Errorf("server %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
}

// authTransport adds the local bearer token (GLEANN_API_TOKEN or
// ~/.gleann/auth/admin.token) to requests so the CLI and stdio MCP can use a
// token-protected local server without any configuration. The token is read per
// request so `gleann token rotate` takes effect immediately.
type authTransport struct{ base http.RoundTripper }

func (t authTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Header.Get("Authorization") == "" {
		if tok := auth.ClientToken(); tok != "" {
			req = req.Clone(req.Context())
			req.Header.Set("Authorization", "Bearer "+tok)
		}
	}
	return t.base.RoundTrip(req)
}

func newRemoteHTTPClient() *http.Client {
	return &http.Client{Timeout: 30 * time.Second, Transport: authTransport{base: http.DefaultTransport}}
}
