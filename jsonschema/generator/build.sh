#!/bin/bash

set -euo pipefail

cleanup() {
	rm -f go.work go.work.sum
}

trap cleanup EXIT
cleanup

# go work init uses the highest go version that the modules require.
go work init . ./jsonschema/generator

go run ./jsonschema/generator
