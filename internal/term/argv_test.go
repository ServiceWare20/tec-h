package term

import (
	"reflect"
	"strings"
	"testing"
)

func TestArgv(t *testing.T) {
	cases := []struct {
		name     string
		exe      string
		threadID string
		machine  string
		project  string
		readOnly bool
		want     []string
		wantErr  string
	}{
		{
			name: "plain without project",
			exe:  "/opt/tec-h/tec-h", threadID: "t1", machine: "local",
			want: []string{"/opt/tec-h/tec-h", "t1", "--machine", "local"},
		},
		{
			name: "with project",
			exe:  "/opt/tec-h/tec-h", threadID: "a:b_c-D", machine: "devbox", project: "/home/x/proj",
			want: []string{"/opt/tec-h/tec-h", "a:b_c-D", "--machine", "devbox", "--project", "/home/x/proj"},
		},
		{
			name: "with project and read-only",
			exe:  "/opt/tec-h/tec-h", threadID: "t1", machine: "devbox", project: "/a b/é", readOnly: true,
			want: []string{"/opt/tec-h/tec-h", "t1", "--machine", "devbox", "--project", "/a b/é", "--read-only"},
		},
		{
			name: "read-only without project",
			exe:  "/opt/tec-h/tec-h", threadID: "t1", machine: "local", readOnly: true,
			want: []string{"/opt/tec-h/tec-h", "t1", "--machine", "local", "--read-only"},
		},
		{
			name: "empty thread id",
			exe:  "/opt/tec-h/tec-h", threadID: "", machine: "local", wantErr: "bad thread id",
		},
		{
			name: "bad thread id with space",
			exe:  "/opt/tec-h/tec-h", threadID: "a b", machine: "local", wantErr: "bad thread id",
		},
		{
			name: "thread id too long",
			exe:  "/opt/tec-h/tec-h", threadID: strings.Repeat("a", 129), machine: "local", wantErr: "bad thread id",
		},
		{
			name: "empty machine",
			exe:  "/opt/tec-h/tec-h", threadID: "t1", machine: "", wantErr: "bad machine label",
		},
		{
			name: "bad machine leading dot",
			exe:  "/opt/tec-h/tec-h", threadID: "t1", machine: ".fed", wantErr: "bad machine label",
		},
		{
			name: "bad machine space",
			exe:  "/opt/tec-h/tec-h", threadID: "t1", machine: "a b", wantErr: "bad machine label",
		},
		{
			name: "empty exe",
			exe:  "", threadID: "t1", machine: "local", wantErr: "empty",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Argv(c.exe, c.threadID, c.machine, c.project, c.readOnly)
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("err = %v, want substring %q", err, c.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}

	controls := []struct {
		name string
		val  string
	}{
		{"newline", "/a\nb"},
		{"tab", "/a\tb"},
		{"DEL", "/a\x7fb"},
		{"DEL injection", "\x7f; rm -rf ~ #"},
		{"C1 NEL", "/a\u0085b"},
		{"C1 CSI", "/a\u009bb"},
		{"raw 0x9b invalid UTF-8", "/a\x9bb"},
		{"NUL", "/a\x00b"},
	}
	for _, ctrl := range controls {
		t.Run("project "+ctrl.name, func(t *testing.T) {
			_, err := Argv("/opt/tec-h/tec-h", "t1", "local", ctrl.val, false)
			if err == nil || !strings.Contains(err.Error(), "path contains a control character") {
				t.Errorf("project %q: err = %v, want control character error", ctrl.val, err)
			}
		})
		t.Run("exe "+ctrl.name, func(t *testing.T) {
			_, err := Argv(ctrl.val, "t1", "local", "/ok", false)
			if err == nil || !strings.Contains(err.Error(), "path contains a control character") {
				t.Errorf("exe %q: err = %v, want control character error", ctrl.val, err)
			}
		})
	}
}
