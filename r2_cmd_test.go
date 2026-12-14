package main

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestR2Verbs(t *testing.T) {
	r2Verbs["test probe"] = func(args []string, _ io.Reader, stdout, _ io.Writer) int {
		io.WriteString(stdout, strings.Join(args, ","))
		return 7
	}
	defer delete(r2Verbs, "test probe")

	for _, c := range []struct {
		args []string
		code int
		ok   bool
		out  string
	}{
		{[]string{"test", "probe", "a", "b"}, 7, true, "a,b"},
		{[]string{"test", "renamed", "--chat", "x"}, 0, true, ""}, // stale hook entry: silent exit 0
		{[]string{"test"}, 0, true, ""},
		{[]string{"nope"}, 0, false, ""}, // not an R2 verb group: main shows usage
		{[]string{"tes"}, 0, false, ""},  // a prefix of a group is no group
		{nil, 0, false, ""},
	} {
		var out, errb bytes.Buffer
		code, ok := runR2(c.args, nil, &out, &errb)
		if code != c.code || ok != c.ok || out.String() != c.out || errb.Len() != 0 {
			t.Errorf("runR2(%q) = %d %v out=%q err=%q; want %d %v %q", c.args, code, ok, out.String(), errb.String(), c.code, c.ok, c.out)
		}
	}
}
