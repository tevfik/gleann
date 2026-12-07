package server

import (
	"net/http"
	"net/url"
	"strings"
)

// foreignBrowserRequest reports whether r looks like a request a web page on
// another origin caused in the user's browser. Browsers do not preflight a
// GET (an <img>, <script> or no-cors fetch is enough), so the CSRF guard for
// unsafe methods does not cover GETs that do more than read: those call this.
//
//   - Sec-Fetch-Site cross-site or same-site (another port on localhost counts
//     as same-site) is foreign, unless an Origin header names an origin
//     listed in cors_origins. "same-origin" and "none" (typed in the address
//     bar) pass;
//   - an Origin that is not the server's own origin (null included) and not
//     listed in cors_origins is foreign;
//   - without Origin and Sec-Fetch-Site, a Referer naming another host:port is
//     foreign.
//
// Requests with none of these headers (CLI, MCP, curl, agents) pass. sc may be
// nil (no allow-list).
func foreignBrowserRequest(sc *securityConfig, r *http.Request) bool {
	listed := func(o string) bool {
		return sc != nil && sc.corsOrigins[strings.TrimRight(strings.TrimSpace(o), "/")]
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin != "" {
		if strings.EqualFold(origin, "null") {
			return true
		}
		return !sameOrigin(r) && !listed(origin)
	}
	switch strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))) {
	case "cross-site", "same-site":
		return true
	case "same-origin", "none":
		return false
	}
	if ref := r.Header.Get("Referer"); ref != "" {
		u, err := url.Parse(ref)
		return err != nil || !strings.EqualFold(u.Host, r.Host)
	}
	return false
}

// refuseForeignBrowserRequest writes 403 and returns true when r is a
// foreign browser request (see foreignBrowserRequest).
func (s *Server) refuseForeignBrowserRequest(w http.ResponseWriter, r *http.Request) bool {
	if !foreignBrowserRequest(s.sec, r) {
		return false
	}
	writeError(w, http.StatusForbidden, "cross-site request rejected: this route is for the web UI of this server, the CLI and API clients (add the origin to cors_origins to allow a browser app)")
	return true
}
