// Package clientpin resolves the index a client is restricted to. REST, the
// OpenAI proxy, A2A and MCP share it, so the same request means the same
// restriction on every surface.
package clientpin

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// Headers and query parameters that name the index a client is restricted to.
const (
	TargetHeader = "X-Gleann-Target"
	IndexHeader  = "X-Gleann-Index"
)

// Pin holds every index name the request was restricted to. Two different
// names contradict each other: such a pin allows no index at all, so a client
// cannot widen a restriction that a gateway added in another place. The zero
// Pin restricts nothing.
type Pin struct{ names []string }

// FromRequest collects the pins of a request: X-Gleann-Target,
// X-Gleann-Index, ?target= and ?index=.
func FromRequest(r *http.Request) Pin {
	q := r.URL.Query()
	return New(slices.Concat(r.Header.Values(TargetHeader), r.Header.Values(IndexHeader), q["target"], q["index"])...)
}

// ExplicitTarget is FromRequest without X-Gleann-Index and ?index=, for the
// OpenAI proxy, where they choose the indexes to search.
func ExplicitTarget(r *http.Request) Pin {
	return New(slices.Concat(r.Header.Values(TargetHeader), r.URL.Query()["target"])...)
}

// New returns the pin made of names; empty ones are left out.
func New(names ...string) Pin {
	var p Pin
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n != "" && !slices.ContainsFunc(p.names, func(o string) bool { return strings.EqualFold(o, n) }) {
			p.names = append(p.names, n)
		}
	}
	return p
}

// Empty reports whether the client is not restricted.
func (p Pin) Empty() bool { return len(p.names) == 0 }

// Allows reports whether the client may use the index.
func (p Pin) Allows(index string) bool { return p.Check(index) == nil }

// Check returns why the client may not use the index, or nil.
func (p Pin) Check(index string) error {
	for _, n := range p.names {
		if !strings.EqualFold(n, index) {
			return fmt.Errorf("access denied: client target is restricted to %q, cannot access index %q", n, index)
		}
	}
	return nil
}

// Name returns the one index the client is restricted to ("" when it is not
// restricted), or an error when the request names several.
func (p Pin) Name() (string, error) {
	switch len(p.names) {
	case 0:
		return "", nil
	case 1:
		return p.names[0], nil
	}
	return "", fmt.Errorf("access denied: the request is restricted to different targets (%s)", strings.Join(p.names, ", "))
}

// Names returns the names as given.
func (p Pin) Names() []string { return slices.Clone(p.names) }

type ctxKey struct{}

// NewContext returns ctx carrying p.
func NewContext(ctx context.Context, p Pin) context.Context {
	if p.Empty() {
		return ctx
	}
	return context.WithValue(ctx, ctxKey{}, p)
}

// FromContext returns the pin carried by ctx (the zero Pin without one).
func FromContext(ctx context.Context) Pin {
	if ctx == nil {
		return Pin{}
	}
	p, _ := ctx.Value(ctxKey{}).(Pin)
	return p
}
