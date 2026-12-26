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

package oasvalidator

import (
	"reflect"

	"github.com/pb33f/go-yaml"
	"github.com/pb33f/libopenapi/datamodel/high/base"
	"github.com/relychan/goutils"
	"github.com/relychan/goutils/httperror"
	"github.com/relychan/openapitools/oaschema"
	"github.com/relychan/openapitools/oasvalidator/regexps"
)

// maxNegatedSchemas limits the number of nested schemas to be checked in a not schema.
const maxNegatedSchemas = 1000

// validateNot validates that the value does not match the schema.
func validateNot(proxy *base.SchemaProxy, value any) *httperror.ValidationError {
	if proxy == nil {
		return nil
	}

	schema := proxy.Schema()
	if schema == nil || len(ValidateValue(schema, value)) > 0 {
		return nil
	}

	// Rules that this package does not validate are ignored, so the value seems to match the schema.
	// Accept the value in this case. Otherwise valid values are rejected.
	if !canNegateValue(schema, value) {
		return nil
	}

	checker := negationChecker{visited: make(map[*base.Schema]struct{})}
	if !checker.canNegate(schema) {
		return nil
	}

	return NotSchemaMatchedError()
}

// canNegateValue checks if all rules at the root of the schema are validated for the type of the value.
func canNegateValue(schema *base.Schema, value any) bool {
	if value == nil {
		return true
	}

	reflectValue, notNull := goutils.UnwrapPointerFromReflectValue(reflect.ValueOf(value))
	if !notNull {
		return true
	}

	switch reflectValue.Kind() {
	case reflect.Map:
		// Enums are validated for primitive values only.
		return len(schema.Enum) == 0 && schema.Const == nil
	case reflect.Slice:
		// Binary contents are not validated.
		return len(schema.Enum) == 0 && schema.Const == nil &&
			reflectValue.Type().Elem().Kind() != reflect.Uint8
	case reflect.Bool, reflect.String, reflect.Float32, reflect.Float64,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return true
	default:
		return false
	}
}

// negationChecker checks if every rule of a schema is validated by this package.
type negationChecker struct {
	visited map[*base.Schema]struct{}
	count   int
}

func (nc *negationChecker) canNegate(schema *base.Schema) bool {
	if schema == nil || nc.count >= maxNegatedSchemas {
		return false
	}

	_, visited := nc.visited[schema]
	if visited {
		return true
	}

	nc.visited[schema] = struct{}{}
	nc.count++

	if hasUnvalidatedRules(schema) {
		return false
	}

	for _, proxies := range [][]*base.SchemaProxy{
		schema.AllOf, schema.AnyOf, schema.OneOf, getNestedSchemaProxies(schema),
	} {
		for _, proxy := range proxies {
			if !nc.canNegate(getSchemaFromProxy(proxy)) {
				return false
			}
		}
	}

	return true
}

func getNestedSchemaProxies(schema *base.Schema) []*base.SchemaProxy {
	var results []*base.SchemaProxy

	if schema.Not != nil {
		results = append(results, schema.Not)
	}

	if schema.Items != nil && schema.Items.IsA() {
		results = append(results, schema.Items.A)
	}

	if schema.AdditionalProperties != nil && schema.AdditionalProperties.IsA() {
		results = append(results, schema.AdditionalProperties.A)
	}

	if schema.Properties != nil {
		for proxy := range schema.Properties.ValuesFromOldest() {
			results = append(results, proxy)
		}
	}

	if schema.PatternProperties != nil {
		for proxy := range schema.PatternProperties.ValuesFromOldest() {
			results = append(results, proxy)
		}
	}

	return results
}

// hasUnvalidatedRules checks if the schema has rules that [ValidateValue] ignores.
func hasUnvalidatedRules(schema *base.Schema) bool {
	if schema.If != nil ||
		schema.Contains != nil ||
		schema.PropertyNames != nil ||
		schema.UnevaluatedItems != nil ||
		schema.UnevaluatedProperties != nil ||
		schema.DynamicRef != "" ||
		len(schema.PrefixItems) > 0 ||
		(schema.DependentSchemas != nil && schema.DependentSchemas.Len() > 0) ||
		(schema.Items != nil && schema.Items.IsB() && !schema.Items.B) {
		return true
	}

	for _, node := range append([]*yaml.Node{schema.Const}, schema.Enum...) {
		if node != nil && node.Kind != yaml.ScalarNode {
			return true
		}
	}

	if hasUnvalidatedItems(schema) {
		return true
	}

	if schema.Pattern == "" {
		return false
	}

	_, err := regexps.Get(schema.Pattern)

	return err != nil
}

// hasUnvalidatedItems checks if the items schema has rules but no type. [ValidateArrayAndItems] skips it.
func hasUnvalidatedItems(schema *base.Schema) bool {
	if schema.Items == nil || !schema.Items.IsA() {
		return false
	}

	items := getSchemaFromProxy(schema.Items.A)

	return items == nil || (oaschema.IsSchemaTypeEmpty(items) && items.Not == nil)
}
