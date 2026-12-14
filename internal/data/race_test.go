//go:build race

package data

// raceSlow scales a time limit in a test: the race detector runs code several times slower (as internal/ui).
const raceSlow = 10
