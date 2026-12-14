//go:build tools

// Keeps mvdan.cc/sh/v3 in go.mod for R2's rules matcher (R2 Ask 5) until R2 imports it;
// the tools tag is never built, so nothing is linked. Delete when internal/control imports it.
package own

import _ "mvdan.cc/sh/v3/syntax"
