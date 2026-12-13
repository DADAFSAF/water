// Package external embeds the published Water contract.
package external

import _ "embed"

//go:embed openapi.json
var contract string

// Contract returns the build's OpenAPI document.
func Contract() string { return contract }
