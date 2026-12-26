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

	if document.Paths.PathItems == nil {
		return rootNode, nil
	}

	options := &proxyhandler.InsertRouteOptions{
		GetEnv: getEnv,
	}

	// Many documents put a query string or a fragment in the path, e.g. /pets?type=dog or /#Action=List.
	// Insert them last so that the same path without the suffix takes precedence.
	for _, hasSuffix := range []bool{false, true} {
		for pathItem := document.Paths.PathItems.Oldest(); pathItem != nil; pathItem = pathItem.Next() {
			if internal.HasURLSuffix(pathItem.Key) != hasSuffix {
				continue
			}

			_, err := rootNode.InsertRoute(document, pathItem.Key, pathItem.Value, options)
			if err != nil {
				return nil, fmt.Errorf("failed to insert route %s: %w", pathItem.Key, err)
			}
		}
	}

	return rootNode, nil
}
