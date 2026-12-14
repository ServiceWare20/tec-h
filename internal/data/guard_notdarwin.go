//go:build !darwin

package data

import "errors"

// Linux reads T3's agent scopes instead (guardLinux); the Mac monitor path is never taken.
func kinfoProcs() (map[int]Proc, error) { return nil, errors.New("kern.proc.all: macOS only") }

func t3Monitors() []t3Mon { return nil }

func procArgs(int) (string, string, []string) { return "", "", nil }
