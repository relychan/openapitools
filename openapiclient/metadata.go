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

package openapiclient

import (
	"fmt"
	"slices"

	"github.com/hasura/goenvconf"
	highv3 "github.com/pb33f/libopenapi/datamodel/high/v3"
	"github.com/relychan/openapitools/openapiclient/handler/proxyhandler"
	"github.com/relychan/openapitools/openapiclient/internal"
)

// BuildMetadataTree builds the metadata tree from the API document.
func BuildMetadataTree(
	document *highv3.Document,
	getEnv goenvconf.GetEnvFunc,
) (*internal.Node, error) {
	rootNode := new(internal.Node)

	// Paths are optional since OpenAPI 3.1.
	if document.Paths == nil || document.Paths.PathItems == nil {
		return rootNode, nil
	}

	options := &proxyhandler.InsertRouteOptions{
		GetEnv: getEnv,
	}

	// Many documents put a query string or a fragment in the path, e.g. /pets?type=dog or /#Action=List.
	// Insert the most general paths first so that they are the default of requests without a matching query.
	patterns := slices.SortedStableFunc(
		document.Paths.PathItems.KeysFromOldest(),
		internal.ComparePatternSuffix,
	)

	for _, pattern := range patterns {
		_, err := rootNode.InsertRoute(
			document,
			pattern,
			document.Paths.PathItems.Value(pattern),
			options,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to insert route %s: %w", pattern, err)
		}
	}

	return rootNode, nil
}
