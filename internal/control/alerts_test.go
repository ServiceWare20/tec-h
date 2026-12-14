package control

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func alertsEnv(t *testing.T) {
	t.Helper()
	d := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(d, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(d, "state"))
}

var alertsT0 = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

func TestAlertsShownOnce(t *testing.T) {
	alertsEnv(t)
	if err := AppendStop("c1", "pid 4242", "9.1 GB > 6 GB cap (rule caps.memory)", alertsT0); err != nil {
		t.Fatal(err)
	}
	if err := AppendStop("c2", "group 77", "other chat", alertsT0); err != nil {
		t.Fatal(err)
	}
	got, err := Alerts("c1")
	if err != nil {
		t.Fatal(err)
	}
	if got != "Guard stopped pid 4242: 9.1 GB > 6 GB cap (rule caps.memory)" {
		t.Fatalf("first call: %q", got)
	}
	if got, err := Alerts("c1"); got != "" || err != nil {
		t.Fatalf("second call printed again: %q %v", got, err)
	}
	if got, _ := Alerts("c2"); got != "Guard stopped group 77: other chat" {
		t.Fatalf("other chat: %q", got)
	}
	if err := AppendStop("c1", "pid 4242", "later", alertsT0); err != nil {
		t.Fatal(err)
	}
	if got, _ := Alerts("c1"); got != "Guard stopped pid 4242: later" {
		t.Fatalf("appended stop read from the last offset: %q", got)
	}
	if got, _ := Alerts(""); got != "" {
		t.Fatalf("no chat: %q", got)
	}
}

func TestAlertsCapQueuesTheRest(t *testing.T) {
	alertsEnv(t)
	why := strings.Repeat("x", 4000)
	for range 3 {
		if err := AppendStop("c1", "pid 1", why, alertsT0); err != nil {
			t.Fatal(err)
		}
	}
	first, _ := Alerts("c1")
	if n := len([]rune(first)); n > AlertsMax || strings.Count(first, "Guard stopped") != 2 {
		t.Fatalf("first call: %d chars, %d stops", n, strings.Count(first, "Guard stopped"))
	}
	if second, _ := Alerts("c1"); strings.Count(second, "Guard stopped") != 1 {
		t.Fatalf("queued stop not shown next: %q", second[:min(len(second), 40)])
	}
}

func TestAlertsNoStopsFile(t *testing.T) {
	alertsEnv(t)
	if got, err := Alerts("c1"); got != "" || err != nil {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("XDG_STATE_HOME"), "tec-h", "guard-stops.jsonl")); err == nil {
		t.Fatal("Alerts created the stops file")
	}
}
