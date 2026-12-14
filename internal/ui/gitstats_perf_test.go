package ui

import (
	"testing"
	"unsafe"
)

// Model is copied on every value-receiver call (View, hintBar, delegate…): the views keep their lists and the Diff
// behind m.vw, so an idle tec-h does not copy and collect another ~120 KB per call (4.e). Master's Model is 123,696 bytes.
func TestModelStaysSmall(t *testing.T) {
	if n := unsafe.Sizeof(Model{}); n > 124<<10 {
		t.Errorf("Model is %d bytes", n)
	}
}
