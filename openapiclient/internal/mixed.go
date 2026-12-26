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
	"regexp"
	"slices"
	"strings"
)

// mixedSegment matches a path segment that mixes parameters and static text,
// e.g. {id}.json, v{version} or {owner}-{repo}.
type mixedSegment struct {
	rex    *regexp.Regexp
	params []mixedParam
	// number of static characters in the segment
	staticLength int
	// number of parameters with a regular expression
	regexpCount int
}

type mixedParam struct {
	name string
	// index of the capturing group in the regular expression
	group int
}

// match returns parameter values of the path segment, or nil if the segment does not match.
func (ms *mixedSegment) match(segment string) map[string]string {
	matches := ms.rex.FindStringSubmatch(segment)
	if matches == nil {
		return nil
	}

	values := make(map[string]string, len(ms.params))

	for _, param := range ms.params {
		values[param.name] = matches[param.group]
	}

	return values
}

func (ms *mixedSegment) paramNames() []string {
	names := make([]string, len(ms.params))

	for i, param := range ms.params {
		names[i] = param.name
	}

	return names
}

// compareSpecificity orders segments with more static text first, then with more regular expressions.
func (ms *mixedSegment) compareSpecificity(other *mixedSegment) int {
	return cmp.Or(
		cmp.Compare(other.staticLength, ms.staticLength),
		cmp.Compare(other.regexpCount, ms.regexpCount),
	)
}

func (n *Node) getOrCreateMixedNode(segment string, mixed *mixedSegment) *Node {
	children := n.children[ntMixed]

	index := slices.IndexFunc(children, func(child *Node) bool {
		return child.key == segment
	})
	if index >= 0 {
		return children[index]
	}

	child := &Node{
		typ:   ntMixed,
		key:   segment,
		mixed: mixed,
	}

	n.children[ntMixed] = append(children, child)
	n.children[ntMixed].Sort()

	return child
}

// parseMixedSegment parses a segment that mixes parameters and static text.
// Returns nil if the segment is static or has a single parameter only.
// If a value can be split in many ways, the first parameter takes as much as possible,
// e.g. {name}.{ext} splits a.tar.gz to a.tar and gz.
func parseMixedSegment(segment string) (*mixedSegment, error) {
	var (
		result = &mixedSegment{}
		parts  = []string{"^"}
		group  = 1
		remain = segment
	)

	for remain != "" {
		startIndex, length := findParam(remain)
		if length == 0 {
			break
		}

		if length == len(segment) {
			return nil, nil
		}

		param, err := patNextSegment(remain[startIndex : startIndex+length])
		if err != nil {
			return nil, err
		}

		expression := ".+"

		if param.NodeType == ntRegexp {
			expression = trimRegexpAnchors(param.Regexp)
			result.regexpCount++
		}

		rex, err := regexp.Compile(expression)
		if err != nil {
			return nil, err
		}

		result.staticLength += startIndex
		result.params = append(result.params, mixedParam{name: param.ParamName, group: group})
		// The expression of the parameter may have capturing groups.
		group += 1 + rex.NumSubexp()

		parts = append(parts, regexp.QuoteMeta(remain[:startIndex]), "(", expression, ")")

		remain = remain[startIndex+length:]
	}

	if len(result.params) == 0 {
		return nil, nil
	}

	result.staticLength += len(remain)

	rex, err := regexp.Compile(strings.Join(parts, "") + regexp.QuoteMeta(remain) + "$")
	if err != nil {
		return nil, err
	}

	result.rex = rex

	return result, nil
}

// findParam returns the position and length of the first parameter in the segment.
// The length is zero if there is no parameter.
func findParam(segment string) (int, int) { //nolint:revive
	for i := range len(segment) {
		// {?limit} and {&limit} are query expressions of URI templates, not path parameters.
		if segment[i] != '{' ||
			(i+1 < len(segment) && strings.IndexByte("?&#", segment[i+1]) >= 0) {
			continue
		}

		_, endIndex := scanSegmentDelimiters(segment[i:])
		if endIndex > 0 {
			return i, endIndex + 1
		}
	}

	return 0, 0
}

// trimRegexpAnchors removes anchors of the entire segment, which patNextSegment adds.
func trimRegexpAnchors(expression string) string {
	expression = strings.TrimPrefix(expression, "^")

	if strings.HasSuffix(expression, `\$`) {
		return expression
	}

	return strings.TrimSuffix(expression, "$")
}
