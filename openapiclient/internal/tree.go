// Copyright 2026 RelyChan Pte. Ltd
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package internal implements internal functionality for the proxy client.
package internal

import (
	"cmp"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"

	highv3 "github.com/pb33f/libopenapi/datamodel/high/v3"
	"github.com/relychan/goutils"
	"github.com/relychan/goutils/httperror"
	"github.com/relychan/openapitools/oaschema"
	"github.com/relychan/openapitools/oasvalidator"
	"github.com/relychan/openapitools/oasvalidator/parameter"
	"github.com/relychan/openapitools/openapiclient/handler/proxyhandler"
)

type nodeType uint8

const (
	ntStatic   nodeType = iota // /home
	ntMixed                    // /{id}.json
	ntRegexp                   // /{id:[0-9]+}
	ntParam                    // /{user}
	ntCatchAll                 // /api/v1/*
)

// MethodHandler represents a handler data for a method.
type MethodHandler struct {
	Operation *oaschema.Operation
	Handler   proxyhandler.ProxyHandler
}

// Node presents the route tree to organize the recursive route structure.
type Node struct {
	handlers map[string]MethodHandler

	// queryRoutes are operations by method whose pattern has a query string,
	// from the most to the least specific one.
	queryRoutes map[string][]*queryRoute

	// regexp matcher for regexp nodes
	rex *regexp.Regexp

	// matcher for segments that mix parameters and static text
	mixed *mixedSegment

	// key represents the static key
	key string

	// pattern is the full pattern of the leaf
	pattern string

	// child nodes should be stored in-order for iteration,
	// in groups of the node type.
	children [ntCatchAll + 1]nodes

	// node type: static, mixed, regexp, param, catchAll
	typ nodeType
}

// InsertRoute parses the route pattern into tree nodes and creates handlers.
func (n *Node) InsertRoute(
	document *highv3.Document,
	pattern string,
	operations *highv3.PathItem,
	options *proxyhandler.InsertRouteOptions,
) (*Node, error) {
	node, err := n.insertChildNode(document, pattern, operations, nil, options)
	if err != nil {
		return nil, err
	}

	if node != nil {
		node.setPattern(pattern)
	}

	return node, err
}

// FindRoute finds the route by the request path and method.
func (n *Node) FindRoute(path string, method string) (*Route, *httperror.HTTPError) {
	return n.FindRouteWithQuery(path, method, nil)
}

// FindRouteWithQuery finds the route by the request path and method. If many operations have
// the same path and method, the one whose query string matches the request best is selected.
func (n *Node) FindRouteWithQuery(
	path string,
	method string,
	query url.Values,
) (*Route, *httperror.HTTPError) {
	route := &Route{}
	rawParams := make(map[string]string)

	// Find the routing handlers for the path
	m, pattern := route.findRouteRecursive(
		strings.TrimLeft(path, "/"),
		method,
		query,
		n,
		rawParams,
	)

	if m == nil {
		allowedMethods := n.AllowedMethods(path)
		if len(allowedMethods) > 0 {
			return nil, newMethodNotAllowedError(method, allowedMethods)
		}

		return nil, httperror.NewNotFoundError()
	}

	route.Method = m
	route.Pattern = pattern

	if m.Operation != nil {
		params, errs := validateURLParams(m.Operation, rawParams)
		if len(errs) > 0 {
			return nil, httperror.NewBadRequestError(errs...)
		}

		route.ParamValues = params
	}

	return route, nil
}

// AllowedMethods returns sorted methods of all routes that match the path.
func (n *Node) AllowedMethods(path string) []string {
	methods := map[string]struct{}{}
	route := &Route{allowedMethods: methods}

	// No operation has an empty method, so all routes of the path are visited.
	route.findRouteRecursive(strings.TrimLeft(path, "/"), "", nil, n, map[string]string{})

	return slices.Sorted(maps.Keys(methods))
}

// String implements the fmt.Stringer interface to print debug data.
func (n Node) String() string {
	switch n.typ {
	case ntCatchAll:
		return "*"
	case ntStatic, ntMixed:
		return n.key
	case ntParam:
		return "{" + n.key + "}"
	case ntRegexp:
		return "{" + n.key + ":" + n.rex.String() + "}"
	default:
		return ""
	}
}

func (n *Node) insertChildNode(
	document *highv3.Document,
	pattern string,
	operations *highv3.PathItem,
	paramKeys []string,
	options *proxyhandler.InsertRouteOptions,
) (*Node, error) {
	search := strings.TrimPrefix(pattern, "/")

	// Handle key exhaustion
	if search == "" || startsWithURLSuffix(search) {
		childIndex := slices.IndexFunc(n.children[ntStatic], func(child *Node) bool {
			return child.key == ""
		})

		var child *Node

		if childIndex >= 0 {
			child = n.children[ntStatic][childIndex]
		} else {
			child = &Node{
				typ: ntStatic,
			}
		}

		// Insert or update the node's leaf handler
		handlers, err := createMethods(document, pattern, operations, paramKeys, options)
		if err != nil || len(handlers) == 0 {
			return nil, err
		}

		if len(handlers) > 0 {
			err := child.mergeHandlers(handlers, search)
			if err != nil {
				return nil, err
			}

			// insert new node
			if childIndex < 0 {
				n.children[ntStatic] = append(n.children[ntStatic], child)
				n.children[ntStatic].Sort()
			}

			return child, nil
		}

		return nil, nil
	}

	if search[0] == '*' {
		hasSuffix := startsWithURLSuffix(search[1:])

		// wildcard must be placed at the edge.
		if len(search) > 1 && !hasSuffix {
			return nil, ErrWildcardMustBeLast
		}

		if len(n.children[ntCatchAll]) > 0 && !hasSuffix {
			return nil, ErrDuplicatedRoutingPattern
		}

		handlers, err := createMethods(document, pattern, operations, nil, options)
		if err != nil || len(handlers) == 0 {
			return nil, err
		}

		if len(n.children[ntCatchAll]) > 0 {
			child := n.children[ntCatchAll][0]

			return child, child.mergeHandlers(handlers, search)
		}

		child := &Node{
			typ: ntCatchAll,
		}

		n.children[ntCatchAll] = append(n.children[ntCatchAll], child)

		return child, child.mergeHandlers(handlers, search)
	}

	segment, remain := cutPatternSegment(search)

	mixed, err := parseMixedSegment(segment)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", segment, err)
	}

	if mixed != nil {
		child := n.getOrCreateMixedNode(segment, mixed)
		paramKeys = append(paramKeys, mixed.paramNames()...)

		return child.insertChildNode(document, remain, operations, paramKeys, options)
	}

	// We're going to be searching for a wild node next,
	// in this case, we need to get the tail
	if search[0] == '{' {
		return n.insertChildParamNode(document, search, operations, paramKeys, options)
	}

	// Static nodes fall below here.
	// Determine longest prefix of the search key on match.
	return n.insertChildStaticNode(document, search, operations, paramKeys, options)
}

func (n *Node) insertChildStaticNode(
	document *highv3.Document,
	search string,
	operations *highv3.PathItem,
	paramKeys []string,
	options *proxyhandler.InsertRouteOptions,
) (*Node, error) {
	rawSegment, remain := cutURLPath(search)

	childIndex := slices.IndexFunc(n.children[ntStatic], func(child *Node) bool {
		return child.key == rawSegment
	})

	var child *Node

	if childIndex >= 0 {
		child = n.children[ntStatic][childIndex]
	} else {
		child = &Node{
			typ: ntStatic,
			key: rawSegment,
		}

		n.children[ntStatic] = append(n.children[ntStatic], child)
		n.children[ntStatic].Sort()
	}

	// The trailing slash of a static path is ignored, with or without a query string or fragment.
	if remain != "" && !startsWithURLSuffix(remain) {
		return child.insertChildNode(document, remain, operations, paramKeys, options)
	}

	// Insert or update the node's leaf handler
	handlers, err := createMethods(document, search, operations, paramKeys, options)
	if err != nil || len(handlers) == 0 {
		return nil, err
	}

	if len(handlers) > 0 {
		// Patterns with and without the trailing slash (e.g. /pets and /pets/) share the same node.
		err := child.mergeHandlers(handlers, search)
		if err != nil {
			return nil, err
		}

		return child, nil
	}

	return nil, nil
}

// mergeHandlers merges method handlers into the node.
// The first handler of a method is the default one. Patterns with a query string are also added
// to the query routes. Returns an error if a method handler of the same method already exists,
// unless the pattern has a query string or fragment. If such a pattern can't be told apart
// from an existing one, it is skipped instead of failing the whole document.
func (n *Node) mergeHandlers(handlers map[string]MethodHandler, pattern string) error {
	if n.handlers == nil {
		n.handlers = make(map[string]MethodHandler, len(handlers))
	}

	suffix := findURLSuffix(pattern)
	conditions := parseQueryConditions(suffix)

	for method, handler := range handlers {
		_, exists := n.handlers[method]
		if !exists {
			n.handlers[method] = handler
		}

		if len(conditions) > 0 {
			exists = !n.addQueryRoute(method, handler, conditions)
		}

		if !exists {
			continue
		}

		if suffix == "" {
			return fmt.Errorf("%w: method %s", ErrDuplicatedRoutingPattern, method)
		}

		slog.Warn(
			"ignored an operation because requests can not be told apart from another operation",
			slog.String("method", method),
			slog.String("pattern", pattern),
			slog.String("existing_pattern", n.pattern),
		)
	}

	return nil
}

func (n *Node) insertChildParamNode(
	document *highv3.Document,
	search string,
	operations *highv3.PathItem,
	paramKeys []string,
	options *proxyhandler.InsertRouteOptions,
) (*Node, error) {
	rawSegment, remain := cutPatternSegment(search)

	segment, err := patNextSegment(rawSegment)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", rawSegment, err)
	}

	paramKeys = append(paramKeys, segment.ParamName)

	if segment.NodeType == ntParam {
		childIndex := slices.IndexFunc(n.children[ntParam], func(child *Node) bool {
			return child.key == segment.ParamName
		})

		var child *Node

		if childIndex >= 0 {
			child = n.children[ntParam][childIndex]
		} else {
			child = &Node{
				typ: ntParam,
				key: segment.ParamName,
			}

			n.children[ntParam] = append(n.children[ntParam], child)
			n.children[ntParam].Sort()
		}

		return child.insertChildNode(document, remain, operations, paramKeys, options)
	}

	childIndex := slices.IndexFunc(n.children[ntRegexp], func(child *Node) bool {
		return child.key == segment.ParamName && child.rex.String() == segment.Regexp
	})

	var child *Node

	if childIndex >= 0 {
		child = n.children[ntRegexp][childIndex]
	} else {
		rex, err := regexp.Compile(segment.Regexp)
		if err != nil {
			return nil, err
		}

		child = &Node{
			typ: ntRegexp,
			key: segment.ParamName,
			rex: rex,
		}

		n.children[ntRegexp] = append(n.children[ntRegexp], child)
		n.children[ntRegexp].Sort()
	}

	return child.insertChildNode(document, remain, operations, paramKeys, options)
}

// Recursive edge traversal by checking all nodeTyp groups along the way.
// It's like searching through a multi-dimensional radix trie.
func (r *Route) findRouteRecursive( //nolint:gocognit
	search string,
	method string,
	query url.Values,
	node *Node,
	params map[string]string,
) (*MethodHandler, string) {
	left, remain, _ := strings.Cut(search, "/")

	for t, nds := range node.children {
		ntyp := nodeType(t)

		if len(nds) == 0 {
			continue
		}

		switch ntyp {
		case ntStatic:
			for _, nd := range nds {
				if nd.key != left {
					continue
				}

				if remain == "" {
					method, pattern := r.findMethod(nd, method, query)
					if method != nil {
						return method, pattern
					}
				} else {
					method, pattern := r.findRouteRecursive(remain, method, query, nd, params)
					if method != nil {
						return method, pattern
					}
				}
			}
		case ntMixed:
			for _, nd := range nds {
				values := nd.mixed.match(left)
				if values == nil {
					continue
				}

				method, pattern := r.findRouteRecursive(remain, method, query, nd, params)
				if method != nil {
					maps.Copy(params, values)

					return method, pattern
				}
			}
		case ntParam, ntRegexp:
			// short-circuit and return no matching route for empty param values
			if search == "" {
				continue
			}

			// serially loop through each node grouped by the tail delimiter
			for _, nd := range nds {
				if nd.rex != nil && !nd.rex.MatchString(left) {
					continue
				}

				method, pattern := r.findRouteRecursive(
					remain,
					method,
					query,
					nd,
					params,
				)
				if method != nil {
					params[nd.key] = left

					return method, pattern
				}
			}
		default:
			// catch-all nodes
			return r.findMethod(nds[0], method, query)
		}
	}

	return nil, ""
}

// findMethod finds the method of the node, and collects its methods if the route requires them.
func (r *Route) findMethod(node *Node, name string, query url.Values) (*MethodHandler, string) {
	if r.allowedMethods != nil {
		for method := range node.handlers {
			r.allowedMethods[method] = struct{}{}
		}
	}

	return node.findMethod(name, query)
}

func (n *Node) findMethod(name string, query url.Values) (*MethodHandler, string) {
	for _, route := range n.queryRoutes[name] {
		if route.match(query) {
			return &route.handler, route.pattern
		}
	}

	h, ok := n.handlers[name]
	if !ok {
		return nil, ""
	}

	return &h, n.pattern
}

type nodes []*Node

// Sort the list of nodes by label.
func (ns nodes) Sort() {
	slices.SortFunc(ns, func(a, b *Node) int {
		if a.mixed != nil && b.mixed != nil {
			return cmp.Or(a.mixed.compareSpecificity(b.mixed), strings.Compare(a.key, b.key))
		}

		if a.typ == b.typ {
			return strings.Compare(a.key, b.key)
		}

		return int(a.typ) - int(b.typ)
	})
}

// scanSegmentDelimiters returns the index of the first ':' after the opening '{'
// and the index of the matching closing '}'. Returns 0 if not found.
func scanSegmentDelimiters(pattern string) (regexIndex int, endIndex int) {
	depth := 0

	for i := 1; i < len(pattern); i++ {
		switch pattern[i] {
		case ':':
			if regexIndex == 0 && depth == 0 {
				regexIndex = i
			}
		case '\\':
			// skip escaped characters in the regular expression
			if regexIndex > 0 {
				i++
			}
		case '{':
			depth++
		case '}':
			if depth == 0 {
				return regexIndex, i
			}

			depth--
		default:
		}
	}

	return regexIndex, 0
}

type patNextSegmentResult struct {
	ParamName string
	Regexp    string
	NodeType  nodeType
}

// patNextSegment returns the next segment details from a pattern.
// The regexp delimiter is the first ':' after the opening '{' and the closing '}'
// is the brace that matches the opening one, so regular expressions may contain ':' and '{...}',
// e.g. {id:(?:a|b)} or {id:[0-9]{2,3}}.
func patNextSegment(pattern string) (*patNextSegmentResult, error) {
	regexIndex, endIndex := scanSegmentDelimiters(pattern)

	if endIndex == 0 {
		return nil, ErrMissingClosingBracket
	}

	// Param/Regexp pattern is next
	nt := ntParam

	var rePattern string

	paramName := strings.Trim(pattern[1:endIndex], "*")

	if regexIndex > 0 {
		if regexIndex >= endIndex {
			return nil, ErrInvalidRegexpPatternParamInRoute
		}

		nt = ntRegexp

		paramName = pattern[1:regexIndex]
		rePattern = pattern[regexIndex+1 : endIndex]

		if rePattern == "" {
			return nil, ErrInvalidRegexpPatternParamInRoute
		}

		// make sure that the regular expression evaluates the exact match.
		if rePattern[0] != '^' {
			rePattern = "^" + rePattern
		}

		if rePattern[len(rePattern)-1] != '$' {
			rePattern += "$"
		}
	}

	if paramName == "" {
		return nil, ErrParamKeyRequired
	}

	result := &patNextSegmentResult{
		NodeType:  nt,
		ParamName: paramName,
		Regexp:    rePattern,
	}

	// Leaf node with query or fragment params are valid.
	if endIndex == len(pattern)-1 || startsWithURLSuffix(pattern[endIndex+1:]) {
		return result, nil
	}

	return nil, ErrInvalidParamPattern
}

func validateURLParams(
	operation *oaschema.Operation,
	values map[string]string,
) (map[string]any, []httperror.ValidationError) {
	result := goutils.ToAnyMap(values)

	if operation == nil || len(operation.Parameters) == 0 {
		return result, nil
	}

	var errs []httperror.ValidationError

	for _, param := range operation.Parameters {
		if param.In != oaschema.InPath {
			continue
		}

		rawValue, ok := values[param.Name]
		if !ok {
			if param.Required {
				errs = append(errs, httperror.ValidationError{
					Code:      oasvalidator.ErrCodeInvalidURLParam,
					Detail:    "Parameter is required",
					Parameter: param.Name,
				})
			}

			continue
		}

		value, decodeErrors := parameter.DecodePathValue(param, rawValue)
		if len(decodeErrors) > 0 {
			errs = append(errs, decodeErrors...)
		} else {
			result[param.Name] = value
		}
	}

	return result, errs
}
