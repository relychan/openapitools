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

package internal

import (
	"cmp"
	"net/url"
	"slices"
	"strings"
)

// queryRoute is an operation whose pattern has a query string, e.g. /pets?type=dog.
type queryRoute struct {
	handler    MethodHandler
	pattern    string
	conditions []queryCondition
}

// queryCondition is a query parameter that the request must have.
type queryCondition struct {
	name string
	// value is empty if any value is accepted, e.g. ?uploads or ?uploadId={id}.
	value string
}

func (qr *queryRoute) match(query url.Values) bool {
	for _, condition := range qr.conditions {
		values, ok := query[condition.name]
		if !ok || (condition.value != "" && !slices.Contains(values, condition.value)) {
			return false
		}
	}

	return true
}

// compareSpecificity orders routes with more conditions first, then routes with more exact values.
func (qr *queryRoute) compareSpecificity(other *queryRoute) int {
	return cmp.Or(
		cmp.Compare(len(other.conditions), len(qr.conditions)),
		cmp.Compare(countExactValues(other.conditions), countExactValues(qr.conditions)),
	)
}

func countExactValues(conditions []queryCondition) int {
	var count int

	for _, condition := range conditions {
		if condition.value != "" {
			count++
		}
	}

	return count
}

// addQueryRoute adds an operation with query conditions.
// Returns false if there is an operation with the same conditions.
func (n *Node) addQueryRoute(
	method string,
	handler MethodHandler,
	conditions []queryCondition,
) bool {
	routes := n.queryRoutes[method]

	if slices.ContainsFunc(routes, func(route *queryRoute) bool {
		return slices.Equal(route.conditions, conditions)
	}) {
		return false
	}

	routes = append(routes, &queryRoute{handler: handler, conditions: conditions})
	// Keep the document order of routes with the same specificity.
	slices.SortStableFunc(routes, (*queryRoute).compareSpecificity)

	if n.queryRoutes == nil {
		n.queryRoutes = make(map[string][]*queryRoute)
	}

	n.queryRoutes[method] = routes

	return true
}

// setPattern sets the full pattern to the node and query routes which were just inserted.
func (n *Node) setPattern(pattern string) {
	if n.pattern == "" {
		n.pattern = pattern
	}

	for _, routes := range n.queryRoutes {
		for _, route := range routes {
			if route.pattern == "" {
				route.pattern = pattern
			}
		}
	}
}

// parseQueryConditions parses the query string of the pattern suffix.
// The result is sorted, so that the order of parameters does not matter.
func parseQueryConditions(suffix string) []queryCondition {
	if suffix == "" || suffix[0] != '?' {
		return nil
	}

	rawQuery, _, _ := strings.Cut(suffix[1:], "#")
	// Malformed pairs are skipped, the same as url.URL.Query does for requests.
	query, _ := url.ParseQuery(rawQuery)

	var conditions []queryCondition

	for name, values := range query {
		// The whole query may be a template, e.g. ?{query}.
		if name == "" || strings.Contains(name, "{") {
			continue
		}

		for _, value := range values {
			if strings.Contains(value, "{") {
				value = ""
			}

			conditions = append(conditions, queryCondition{name: name, value: value})
		}
	}

	slices.SortFunc(conditions, func(a, b queryCondition) int {
		return cmp.Or(strings.Compare(a.name, b.name), strings.Compare(a.value, b.value))
	})

	return slices.Compact(conditions)
}

// ComparePatternSuffix orders route patterns from the most general to the most specific suffix:
// no suffix, fragment only, then query string.
func ComparePatternSuffix(a string, b string) int {
	return cmp.Compare(patternSuffixRank(a), patternSuffixRank(b))
}

func patternSuffixRank(pattern string) int {
	suffix := findURLSuffix(pattern)

	switch {
	case suffix == "":
		return 0
	case suffix[0] == '#':
		return 1
	default:
		return 2
	}
}

// findURLSuffix returns the query string and fragment of the pattern, including the delimiter.
// Regular expressions of parameters can also contain these characters, so brackets are skipped.
func findURLSuffix(pattern string) string {
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '?', '#':
			return pattern[i:]
		case '{':
			_, endIndex := scanSegmentDelimiters(pattern[i:])
			i += endIndex
		default:
		}
	}

	return ""
}
