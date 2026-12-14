package term

import (
	"errors"
	"testing"
)

func fakeEnv(goos string, vars map[string]string, bins ...string) Env {
	has := map[string]bool{}
	for _, b := range bins {
		has[b] = true
	}
	return Env{
		GOOS:   goos,
		Getenv: func(k string) string { return vars[k] },
		LookPath: func(name string) (string, error) {
			if has[name] {
				return "/usr/bin/" + name, nil
			}
			return "", errors.New("not found")
		},
	}
}

func TestDetect(t *testing.T) {
	cases := []struct {
		name    string
		env     Env
		want    Kind
		wantWhy string
	}{
		{
			name: "tmux on linux",
			env:  fakeEnv("linux", map[string]string{"TMUX": "/tmp/tmux-1000/default,123,0", "TMUX_PANE": "%0"}, "tmux"),
			want: Tmux,
		},
		{
			name: "tmux set but binary missing falls through to no-terminal",
			env:  fakeEnv("linux", map[string]string{"TMUX": "/tmp/tmux-1000/default,123,0", "TMUX_PANE": "%0"}),
			want: None, wantWhy: "no-terminal",
		},
		{
			name: "ghostty on darwin local",
			env:  fakeEnv("darwin", map[string]string{"TERM_PROGRAM": "ghostty"}),
			want: Ghostty,
		},
		{
			name: "ghostty on linux is not darwin ghostty",
			env:  fakeEnv("linux", map[string]string{"TERM_PROGRAM": "ghostty"}),
			want: None, wantWhy: "no-terminal",
		},
		{
			name: "ssh via SSH_CONNECTION on linux",
			env:  fakeEnv("linux", map[string]string{"SSH_CONNECTION": "1.2.3.4 5555 5.6.7.8 22"}),
			want: None, wantWhy: "ssh",
		},
		{
			name: "ssh via SSH_TTY on darwin",
			env:  fakeEnv("darwin", map[string]string{"SSH_TTY": "/dev/ttys001"}),
			want: None, wantWhy: "ssh",
		},
		{
			name: "Terminal.app on darwin",
			env:  fakeEnv("darwin", map[string]string{"TERM_PROGRAM": "Apple_Terminal"}),
			want: MacWindow,
		},
		{
			name: "Cursor on darwin",
			env:  fakeEnv("darwin", map[string]string{"TERM_PROGRAM": "vscode"}),
			want: MacWindow,
		},
		{
			name: "unknown terminal on darwin",
			env:  fakeEnv("darwin", map[string]string{}),
			want: MacWindow,
		},
		{
			name: "linux without ssh or tmux",
			env:  fakeEnv("linux", map[string]string{}),
			want: None, wantWhy: "no-terminal",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, why := Detect(c.env)
			if got != c.want || why != c.wantWhy {
				t.Errorf("Detect() = (%v, %q), want (%v, %q)", got, why, c.want, c.wantWhy)
			}
		})
	}
}

func TestDetectGhosttyOverSSH(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		e := fakeEnv(goos, map[string]string{"TERM_PROGRAM": "ghostty", "SSH_TTY": "/dev/ttys1"})
		got, why := Detect(e)
		if got != None || why != "ssh" {
			t.Errorf("goos=%s: Detect() = (%v, %q), want (None, \"ssh\")", goos, got, why)
		}
	}
}

func TestDetectTmuxOverSSH(t *testing.T) {
	e := fakeEnv("linux", map[string]string{
		"TMUX":           "/tmp/tmux-1000/default,99,0",
		"TMUX_PANE":      "%3",
		"SSH_CONNECTION": "10.0.0.1 51234 10.0.0.2 22",
	}, "tmux")
	got, why := Detect(e)
	if got != Tmux || why != "" {
		t.Fatalf("Detect() = (%v, %q), want (Tmux, \"\")", got, why)
	}
}

func TestDetectTmuxBadPane(t *testing.T) {
	for _, pane := range []string{"", "3", "%3;x", "%", "%1234567890"} {
		e := fakeEnv("linux", map[string]string{
			"TMUX":      "/tmp/tmux-1000/default,99,0",
			"TMUX_PANE": pane,
		}, "tmux")
		got, why := Detect(e)
		if got == Tmux {
			t.Errorf("TMUX_PANE=%q: got Tmux, want fallback", pane)
		}
		if got != None || why != "no-terminal" {
			t.Errorf("TMUX_PANE=%q: got (%v, %q), want (None, \"no-terminal\")", pane, got, why)
		}
	}
}

func TestDetectTmuxInsideGhostty(t *testing.T) {
	e := fakeEnv("darwin", map[string]string{
		"TERM_PROGRAM": "ghostty",
		"TMUX":         "/private/tmp/tmux-501/default,42,0",
		"TMUX_PANE":    "%0",
	}, "tmux")
	got, why := Detect(e)
	if got != Tmux || why != "" {
		t.Fatalf("Detect() = (%v, %q), want (Tmux, \"\")", got, why)
	}
}

func TestDetectLinuxDesktop(t *testing.T) {
	for _, vars := range []map[string]string{
		{"DISPLAY": ":0"},
		{"WAYLAND_DISPLAY": "wayland-0"},
	} {
		e := fakeEnv("linux", vars)
		got, why := Detect(e)
		if got != None || why != "no-terminal" {
			t.Errorf("vars=%v: Detect() = (%v, %q), want (None, \"no-terminal\")", vars, got, why)
		}
	}
}
