package ui

import (
	"fmt"
	"testing"
)

// Every state draws without panic and with every line the window's width, at any window size down to the minimum.
func TestEverySizeKeepsTheGrid(t *testing.T) {
	scenes := map[string][]string{
		"start": nil, "chat": {"enter"}, "agents": {"enter", "esc", "a"}, "palette": {"ctrl+p"}, "help": {"?"},
		"picker": {"M"}, "filter": {"2", "/", "g"}, "newchat": {"n"}, "swapped": {"z"},
	}
	sizes := [][2]int{{1, 1}, {5, 3}, {20, 6}, {30, 8}, {40, 10}, {59, 15}, {60, 24}, {79, 24}, {80, 24}, {80, 10}, {100, 30}, {119, 40}, {120, 20}, {121, 12}, {160, 50}, {250, 70}}
	for name, keys := range scenes {
		for _, s := range sizes {
			t.Run(fmt.Sprintf("%s-%dx%d", name, s[0], s[1]), func(t *testing.T) {
				f := mac()
				f.tree = sampleTree()
				h := newHarness(t, s[0], s[1], Options{}, f)
				h.press(keys...)
				assertGrid(t, name, h.view(), s[0], s[1])
			})
		}
	}
}
