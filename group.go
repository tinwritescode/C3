package c3

import (
	"net/http"
	"strings"
)

// Group scopes a common URL prefix and middleware stack to a related set of
// routes (e.g., /api/v1 with authentication middleware).
type Group struct {
	app         *App
	prefix      string
	middlewares []Middleware
}

// Use appends middleware that applies to every route registered on this group
// and its child groups.
func (g *Group) Use(middlewares ...Middleware) {
	g.middlewares = append(g.middlewares, middlewares...)
}

// Group creates a nested sub-group inheriting the parent prefix and middlewares.
func (g *Group) Group(prefix string, middlewares ...Middleware) *Group {
	combined := make([]Middleware, 0, len(g.middlewares)+len(middlewares))
	combined = append(combined, g.middlewares...)
	combined = append(combined, middlewares...)

	return &Group{
		app:         g.app,
		prefix:      joinPaths(g.prefix, prefix),
		middlewares: combined,
	}
}

// Handle registers a route under the group's prefix with the group's middlewares
// followed by any route-specific middlewares.
func (g *Group) Handle(method, pattern string, handler HandlerFunc, middlewares ...Middleware) {
	combined := make([]Middleware, 0, len(g.middlewares)+len(middlewares))
	combined = append(combined, g.middlewares...)
	combined = append(combined, middlewares...)

	g.app.Handle(method, joinPaths(g.prefix, pattern), handler, combined...)
}

func (g *Group) GET(pattern string, handler HandlerFunc, mw ...Middleware) {
	g.Handle(http.MethodGet, pattern, handler, mw...)
}

func (g *Group) POST(pattern string, handler HandlerFunc, mw ...Middleware) {
	g.Handle(http.MethodPost, pattern, handler, mw...)
}

func (g *Group) PUT(pattern string, handler HandlerFunc, mw ...Middleware) {
	g.Handle(http.MethodPut, pattern, handler, mw...)
}

func (g *Group) PATCH(pattern string, handler HandlerFunc, mw ...Middleware) {
	g.Handle(http.MethodPatch, pattern, handler, mw...)
}

func (g *Group) DELETE(pattern string, handler HandlerFunc, mw ...Middleware) {
	g.Handle(http.MethodDelete, pattern, handler, mw...)
}

func joinPaths(base, sub string) string {
	base = strings.TrimRight(base, "/")
	if sub == "" || sub == "/" {
		if base == "" {
			return "/"
		}
		return base
	}
	if !strings.HasPrefix(sub, "/") {
		sub = "/" + sub
	}
	return base + sub
}
