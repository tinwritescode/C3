// Package router implements a fast, allocation-conscious segment trie router.
//
// Living under internal/ is deliberate Separation of Concerns: external callers
// depend only on c3's public routing API, while the matching data structure can
// evolve (e.g., into a compressed radix tree) without breaking compatibility.
package router

import (
	"fmt"
	"sort"
	"strings"
)

// MatchResult describes the outcome of matching an HTTP method and URL path.
type MatchResult[H any] struct {
	Handler        H
	Params         map[string]string
	AllowedMethods []string
	Found          bool
}

// Router maps (HTTP method, path pattern) pairs to generic handlers of type H.
// Being generic keeps this package completely decoupled from package c3.
type Router[H any] struct {
	root *node[H]
}

type node[H any] struct {
	staticChildren map[string]*node[H]
	paramChild     *node[H]
	paramName      string
	wildcardChild  *node[H]
	wildcardName   string
	handlers       map[string]H
}

// New constructs an empty Router.
func New[H any]() *Router[H] {
	return &Router[H]{root: newNode[H]()}
}

func newNode[H any]() *node[H] {
	return &node[H]{
		staticChildren: make(map[string]*node[H]),
		handlers:       make(map[string]H),
	}
}

// Add registers a handler for an HTTP method and path pattern.
// Supported segment forms:
//   - Static:    /api/v1/notes
//   - Parameter: /api/v1/notes/:id
//   - Wildcard:  /assets/*filepath (must be the final segment)
//
// Invalid or conflicting route definitions panic immediately at startup so
// misconfigurations never slip into production.
func (r *Router[H]) Add(method, pattern string, handler H) {
	if method == "" {
		panic("router: HTTP method must not be empty")
	}
	if !strings.HasPrefix(pattern, "/") {
		panic(fmt.Sprintf("router: pattern %q must start with '/'", pattern))
	}

	segments := splitPath(pattern)
	curr := r.root

	for i, seg := range segments {
		switch {
		case strings.HasPrefix(seg, "*"):
			name := seg[1:]
			if name == "" {
				panic(fmt.Sprintf("router: wildcard segment in %q must have a name", pattern))
			}
			if i != len(segments)-1 {
				panic(fmt.Sprintf("router: wildcard segment %q in %q must be the final segment", seg, pattern))
			}
			if curr.wildcardChild == nil {
				curr.wildcardChild = newNode[H]()
				curr.wildcardChild.wildcardName = name
			} else if curr.wildcardChild.wildcardName != name {
				panic(fmt.Sprintf("router: conflicting wildcard names %q and %q in %q", curr.wildcardChild.wildcardName, name, pattern))
			}
			curr = curr.wildcardChild

		case strings.HasPrefix(seg, ":"):
			name := seg[1:]
			if name == "" {
				panic(fmt.Sprintf("router: param segment in %q must have a name", pattern))
			}
			if curr.paramChild == nil {
				curr.paramChild = newNode[H]()
				curr.paramChild.paramName = name
			} else if curr.paramChild.paramName != name {
				panic(fmt.Sprintf("router: conflicting param names %q and %q in %q", curr.paramChild.paramName, name, pattern))
			}
			curr = curr.paramChild

		default:
			next, exists := curr.staticChildren[seg]
			if !exists {
				next = newNode[H]()
				curr.staticChildren[seg] = next
			}
			curr = next
		}
	}

	if _, duplicate := curr.handlers[method]; duplicate {
		panic(fmt.Sprintf("router: duplicate route %s %s", method, pattern))
	}
	curr.handlers[method] = handler
}

// Match resolves a request method and path with deterministic precedence:
// static segments beat named parameters, which beat wildcards.
func (r *Router[H]) Match(method, path string) MatchResult[H] {
	segments := splitPath(path)
	var params map[string]string

	matched := matchNode(r.root, segments, 0, &params)
	if matched == nil || len(matched.handlers) == 0 {
		return MatchResult[H]{}
	}

	if h, ok := matched.handlers[method]; ok {
		return MatchResult[H]{
			Handler: h,
			Params:  params,
			Found:   true,
		}
	}

	allowed := make([]string, 0, len(matched.handlers))
	for m := range matched.handlers {
		allowed = append(allowed, m)
	}
	sort.Strings(allowed)

	return MatchResult[H]{
		Params:         params,
		AllowedMethods: allowed,
		Found:          false,
	}
}

func matchNode[H any](curr *node[H], segments []string, idx int, params *map[string]string) *node[H] {
	if idx == len(segments) {
		if len(curr.handlers) > 0 {
			return curr
		}
		// Allow a wildcard at this level to match an empty remainder (e.g. /files/*path matching /files).
		if curr.wildcardChild != nil && len(curr.wildcardChild.handlers) > 0 {
			setParam(params, curr.wildcardChild.wildcardName, "")
			return curr.wildcardChild
		}
		return nil
	}

	seg := segments[idx]

	// 1. Static match has highest precedence.
	if child, ok := curr.staticChildren[seg]; ok {
		if found := matchNode(child, segments, idx+1, params); found != nil {
			return found
		}
	}

	// 2. Named parameter match.
	if curr.paramChild != nil {
		if found := matchNode(curr.paramChild, segments, idx+1, params); found != nil {
			setParam(params, curr.paramChild.paramName, seg)
			return found
		}
	}

	// 3. Catch-all wildcard match has lowest precedence.
	if curr.wildcardChild != nil && len(curr.wildcardChild.handlers) > 0 {
		setParam(params, curr.wildcardChild.wildcardName, strings.Join(segments[idx:], "/"))
		return curr.wildcardChild
	}

	return nil
}

func setParam(params *map[string]string, key, value string) {
	if *params == nil {
		*params = make(map[string]string, 2)
	}
	(*params)[key] = value
}

func splitPath(path string) []string {
	trimmed := strings.Trim(path, "/")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "/")
}
