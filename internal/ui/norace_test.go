//go:build !race

package ui

// raceSlow scales a time limit in a test: the race detector runs code several times slower.
const raceSlow = 1
