package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// The OpenAPI document is maintained by hand, so it drifts: a documented path the
// router does not serve (the old /v1/import JSON endpoint) sends integrators to a
// 404. Every documented path must resolve to a registered route.
func TestOpenAPIPathsAreServed(t *testing.T) {
	s := testServer(t)

	var doc struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(openAPISpec, &doc); err != nil {
		t.Fatalf("openapi.json is not valid JSON: %v", err)
	}
	if len(doc.Paths) == 0 {
		t.Fatal("openapi.json has no paths")
	}
	routes := registeredPatterns(s.router)
	for path := range doc.Paths {
		pattern := strings.TrimSuffix(path, "/")
		if !routes[pattern] {
			t.Errorf("openapi.json documents %s but no route matches %q", path, pattern)
		}
	}
}

func registeredPatterns(h http.Handler) map[string]bool {
	out := map[string]bool{}
	routes, ok := h.(chi.Routes)
	if !ok {
		return out
	}
	_ = chi.Walk(routes, func(_ string, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		out[strings.TrimSuffix(route, "/")] = true
		return nil
	})
	return out
}
