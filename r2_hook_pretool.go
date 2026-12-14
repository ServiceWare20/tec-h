package main

import "github.com/ServiceWare20/tec-h/internal/control"

// `tec-h hook pre-tool [--chat <id>] [--root <dir>]`: the Guard rules PreToolUse hook (plan G.1.4).
func init() { r2Verbs["hook pre-tool"] = control.PreTool }
