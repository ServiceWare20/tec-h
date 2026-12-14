package control

import "testing"

func TestHookCommandShapes(t *testing.T) {
	cases := []struct {
		mode HookMode
		args []string
		want string
	}{
		{FailClosed, []string{"--chat", "c1", "--root", "/p/it's here"},
			`'/bin/tec h' hook 'pre-tool' '--chat' 'c1' '--root' '/p/it'\''s here'; rc=$?; [ "$rc" -eq 0 ] && exit 0; echo "Guard rules hook failed (exit $rc)" >&2; exit 2`},
		{FailClosedIfRules, nil,
			`'/bin/tec h' hook 'pre-tool'; rc=$?; [ "$rc" -eq 0 ] && exit 0; echo "Guard rules hook failed (exit $rc)" >&2; [ -e "${CLAUDE_PROJECT_DIR:-$PWD}/.tec-h/rules.json" ] && exit 2; exit 0`},
		{FailOpen, []string{"--chat", "c1"},
			`'/bin/tec h' hook 'pre-tool' '--chat' 'c1' || { echo "tec-h hook pre-tool failed" >&2; exit 1; }`},
	}
	for _, c := range cases {
		if got := HookCommand("/bin/tec h", "pre-tool", c.mode, c.args...); got != c.want {
			t.Errorf("mode %d:\n got %s\nwant %s", c.mode, got, c.want)
		}
	}
}
