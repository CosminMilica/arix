// Package arix holds the files compiled into the arix binary.
package arix

import _ "embed"

//go:embed tools.lock
var ToolsLock []byte
