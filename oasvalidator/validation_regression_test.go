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
	"encoding/json"
	"testing"

	"github.com/pb33f/libopenapi/datamodel/high/base"
	"github.com/relychan/openapitools/oaschema"
	"github.com/stretchr/testify/require"
)

func TestValidateValue_IntegerAndNumber(t *testing.T) {
	testCases := []struct {
		Name  string
		Types []string
		Value any
		Valid bool
	}{
		{"json_integer", []string{oaschema.Integer}, float64(5), true},
		{"json_integer_exponent", []string{oaschema.Integer}, float64(1e20), true},
		{"json_negative_integer", []string{oaschema.Integer}, float64(-5), true},
		{"json_fraction_as_integer", []string{oaschema.Integer}, 5.5, false},
		{"json_nullable_integer", []string{oaschema.Integer, oaschema.Null}, float64(5), true},
		{"json_integer_as_string", []string{oaschema.String}, float64(5), false},
		{"go_int_as_number", []string{oaschema.Number}, 5, true},
		{"go_int_as_string", []string{oaschema.String}, 5, false},
	}

	for _, tc := range testCases {
		t.Run(tc.Name, func(t *testing.T) {
			errs := ValidateValue(&base.Schema{Type: tc.Types}, tc.Value)
			require.Equal(t, tc.Valid, len(errs) == 0, "%v", errs)
		})
	}
}

func TestValidateValue_IntegerRulesOnJSON(t *testing.T) {
	maximum := float64(10)
	schema := &base.Schema{Type: []string{oaschema.Integer}, Maximum: &maximum}

	var value any
	require.NoError(t, json.Unmarshal([]byte("11"), &value))
	require.Len(t, ValidateValue(schema, value), 1)
}

func TestValidateValue_ExclusiveMinimumWithoutMaximum(t *testing.T) {
	schema := &base.Schema{
		Type:             []string{oaschema.Number},
		ExclusiveMinimum: &base.DynamicValue[bool, float64]{N: 1, B: 3},
	}

	errs := ValidateValue(schema, float64(3))
	require.Len(t, errs, 1)
	require.Contains(t, errs[0].Detail, "greater than 3")
	require.Empty(t, ValidateValue(schema, float64(4)))
}

func TestValidateContains_MaxContainsWithoutMinContains(t *testing.T) {
	maxContains := int64(1)
	schema := &base.Schema{
		Contains:    base.CreateSchemaProxy(&base.Schema{Type: []string{oaschema.String}}),
		MaxContains: &maxContains,
	}

	err := ValidateContains(schema, []any{"a", "b"})
	require.NotNil(t, err)
	require.Contains(t, err.Detail, "maximum 1")
}

func TestValidateValue_AllowedNilPointers(t *testing.T) {
	nullable := true
	schema := &base.Schema{Nullable: &nullable}

	for _, value := range []any{(*bool)(nil), (*string)(nil), (*int)(nil), (*float64)(nil)} {
		require.Empty(t, ValidateValue(schema, value))
		require.Len(t, ValidateValue(&base.Schema{}, value), 1)
	}
}
