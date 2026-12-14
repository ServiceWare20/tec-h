package main

// tec-h feedback (tester-ready plan 2.3, R3.TR2): a report with no names, paths, titles or chat text.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"
)

// feedbackLimit bounds t3 --version and each machine probe; tests shorten it.
var feedbackLimit = 3 * time.Second

var errNoT3 = errors.New("t3 not found")

// feedbackT3 is this machine's `t3 --version`, first line; errNoT3 when t3 is not installed. Tests replace it.
var feedbackT3 = func(ctx context.Context) (string, error) {
	t3, found := data.T3Path()
	if !found {
		return "", errNoT3
	}
	cmd := exec.CommandContext(ctx, t3, "--version")
	cmd.WaitDelay = time.Second // as local.go run: a killed t3 must not be held open by its children
	b, err := cmd.Output()
	if err != nil {
		return "", err
	}
	first, _, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
	return first, nil
}

// feedbackMachines is data.Machines; tests replace it.
var feedbackMachines = data.Machines

// versionText is "<version> (<commit>)", the version with a v when the release build gave a bare one.
func versionText() string {
	v := version
	if v != "" && v[0] >= '0' && v[0] <= '9' { // goreleaser's {{ .Version }} has no v
		v = "v" + v
	}
	if commit != "" {
		v += " (" + commit + ")"
	}
	return v
}

// printable drops control characters, so a value from the environment or a program cannot move the terminal.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return -1
		}
		return r
	}, s)
}

// runFeedback prints the report; repo is releaseRepo(), "" for a build from source.
func runFeedback(stdout io.Writer, repo string) int {
	ctx, cancel := context.WithTimeout(context.Background(), feedbackLimit)
	defer cancel()
	t3 := make(chan string, 1)
	go func() {
		v, err := feedbackT3(ctx)
		switch {
		case errors.Is(err, errNoT3):
			t3 <- "not found"
		case err != nil && ctx.Err() != nil:
			t3 <- "unknown (no answer in 3 s)"
		case err != nil || v == "":
			t3 <- "unknown"
		default:
			t3 <- printable(v)
		}
	}()
	// machines: counts only, never labels. One machine can be two entries (its "· own" entry and its T3 twin share Host);
	// it is reachable when any of its entries answers its project list in time.
	var mu sync.Mutex
	hosts, reached := map[string]bool{}, map[string]bool{}
	var wg sync.WaitGroup
	for _, b := range feedbackMachines(ctx) {
		m := b.Machine()
		if !m.Remote {
			continue
		}
		hosts[m.Host] = true
		wg.Go(func() {
			if _, err := b.Projects(ctx); err == nil {
				mu.Lock()
				reached[m.Host] = true
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	machines := "none other"
	if len(hosts) > 0 {
		machines = fmt.Sprintf("%d other, %d reachable", len(hosts), len(reached))
	}
	term := printable(os.Getenv("TERM_PROGRAM"))
	if term == "" {
		term = "not set"
	}
	if os.Getenv("TMUX") != "" {
		term += ", in tmux"
	} else {
		term += ", not in tmux"
	}
	fmt.Fprintf(stdout, "tec-h feedback report\n  tec-h      %s\n  system     %s/%s\n  terminal   %s\n  t3         %s\n  machines   %s\n\n",
		versionText(), runtime.GOOS, runtime.GOARCH, term, <-t3, machines)
	fmt.Fprintln(stdout, "No names, paths, chat titles or messages are in this report.")
	if isTerminal(stdout) {
		if runtime.GOOS == "darwin" {
			fmt.Fprintln(stdout, "To copy it: tec-h feedback | pbcopy")
		} else {
			fmt.Fprintln(stdout, "To save it: tec-h feedback > tec-h-feedback.txt")
		}
	}
	fmt.Fprintln(stdout, "Say what you were doing when it went wrong.")
	if repo != "" {
		fmt.Fprintf(stdout, "Report it at https://github.com/%s/issues and paste this text.\n", repo)
	} else {
		fmt.Fprintln(stdout, "Paste this text into a new issue on tec-h's GitHub page.")
	}
	return 0
}
