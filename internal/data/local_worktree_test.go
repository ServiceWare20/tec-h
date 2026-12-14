package data

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// worktreeT3 puts a t3 first on PATH whose `thread start --help` lists --worktree (FAKE_T3_NO_WORKTREE set: it does not);
// every other call goes to the usual fake.
func worktreeT3(t *testing.T) {
	t.Helper()
	td, _ := filepath.Abs("../../testdata/fake-t3/t3")
	dir := t.TempDir()
	script := `#!/bin/sh
if [ "$*" = "thread start --help" ]; then
  { printf '%s\n' "$@"; echo "--"; } >> "$FAKE_T3_LOG"
  echo "  --option string"
  [ -n "$FAKE_T3_NO_WORKTREE" ] || { echo "  --worktree string"; echo "  --branch string"; }
  exit 0
fi
exec "` + td + `" "$@"
`
	must(t, os.WriteFile(filepath.Join(dir, "t3"), []byte(script), 0o755))
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
}

// gitRepo is a temp repo on branch main.
func gitRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", "-b", "main", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	return dir
}

func TestT3StartWorktreeArgs(t *testing.T) {
	e := setup(t)
	worktreeT3(t)
	repo := gitRepo(t)
	b := machine(t, LocalLabel).(WorktreeStarter)
	res, err := b.StartInWorktree(context.Background(), repo, "go", ModelChoice{"claudeAgent", "m"}, nil, "tec-h/abc123")
	must(t, err)
	if res.ThreadID != "mcp:new-thread" || res.Worktree != "" { // Worktree is the remote side's marker only
		t.Fatalf("res %+v", res)
	}
	if got := readFile(t, e.log); !strings.Contains(got, "start\n"+repo+"\n-\n--provider\nclaudeAgent\n--model\nm\n--worktree\nmain\n--branch\ntec-h/abc123\n--json\n") {
		t.Fatalf("argv: %q", got)
	}
	for _, br := range []string{"", "-x"} {
		if _, err := b.StartInWorktree(context.Background(), repo, "go", ModelChoice{"claudeAgent", "m"}, nil, br); err == nil {
			t.Fatalf("branch %q accepted", br)
		}
	}
	if _, err := b.StartInWorktree(context.Background(), t.TempDir(), "go", ModelChoice{"claudeAgent", "m"}, nil, "b"); err == nil || err.Error() != "Not a git repository." {
		t.Fatalf("non-repo: %v", err)
	}
}

func TestT3StartWorktreeDetached(t *testing.T) {
	e := setup(t)
	worktreeT3(t)
	repo := gitRepo(t)
	for _, args := range [][]string{
		{"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "x"},
		{"checkout", "-q", "--detach"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	sha, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	must(t, err)
	_, err = machine(t, LocalLabel).(WorktreeStarter).StartInWorktree(context.Background(), repo, "go", ModelChoice{"claudeAgent", "m"}, nil, "b")
	must(t, err)
	if got := readFile(t, e.log); !strings.Contains(got, "--worktree\n"+strings.TrimSpace(string(sha))+"\n--branch\nb\n") {
		t.Fatalf("argv: %q", got)
	}
}

// The branch goes through worktree.ValidateBranch, as own chats do, before t3 runs.
func TestT3StartWorktreeValidateBranch(t *testing.T) {
	e := setup(t)
	worktreeT3(t)
	repo := gitRepo(t)
	if out, err := exec.Command("git", "-C", repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "x").CombinedOutput(); err != nil {
		t.Fatalf("commit: %v %s", err, out)
	}
	b := machine(t, LocalLabel).(WorktreeStarter)
	must(t, os.Remove(e.log))
	for name, want := range map[string]string{
		"main":      "branch main already exists",
		"a..b":      `"a..b" is not a valid branch name.`,
		"has space": `"has space" is not a valid branch name.`,
		"":          `"" is not a valid branch name.`,
		"-x":        `"-x" is not a valid branch name.`,
	} {
		if _, err := b.StartInWorktree(context.Background(), repo, "go", ModelChoice{"claudeAgent", "m"}, nil, name); err == nil || err.Error() != want {
			t.Fatalf("%q: %v, want %q", name, err, want)
		}
	}
	if _, err := os.Stat(e.log); err == nil {
		t.Fatalf("t3 ran for a refused branch: %q", readFile(t, e.log))
	}
}

func TestT3StartWorktreeOneHelp(t *testing.T) {
	e := setup(t)
	worktreeT3(t)
	_, err := machine(t, LocalLabel).(WorktreeStarter).StartInWorktree(context.Background(), gitRepo(t), "go", ModelChoice{"claudeAgent", "m"}, []ModelOption{{"effort", "high"}}, "b")
	must(t, err)
	if n := strings.Count(readFile(t, e.log), "--help"); n != 1 {
		t.Fatalf("thread start --help ran %d times", n)
	}
	b := machine(t, LocalLabel).(WorktreeStarter)
	must(t, os.Remove(e.log))
	if _, err := b.StartInWorktree(context.Background(), gitRepo(t), "go", ModelChoice{"claudeAgent", "m"}, []ModelOption{{"effort", "high"}}, "-b"); err == nil {
		t.Fatal("-b accepted")
	}
	if _, err := os.Stat(e.log); err == nil {
		t.Fatalf("t3 ran for a bad branch: %q", readFile(t, e.log))
	}
}

func TestRemoteStartBranchTimeout(t *testing.T) {
	// The client outlasts the remote's own bound, so ssh is never killed while the remote may still make the chat.
	if got := callTimeout(request{Verb: "start", Branch: "b"}); got != 35*time.Second || got <= remoteWorktreeStartTimeout || remoteWorktreeStartTimeout != 30*time.Second {
		t.Fatalf("worktree start: client %v, remote %v", got, remoteWorktreeStartTimeout)
	}
	if got := callTimeout(request{Verb: "start"}); got != remoteTimeout {
		t.Fatalf("start: %v", got)
	}
}

func TestT3StartWorktreeOldT3(t *testing.T) {
	e := setup(t)
	worktreeT3(t)
	t.Setenv("FAKE_T3_NO_WORKTREE", "1")
	_, err := machine(t, LocalLabel).(WorktreeStarter).StartInWorktree(context.Background(), gitRepo(t), "go", ModelChoice{"claudeAgent", "m"}, nil, "b")
	if err == nil || err.Error() != "this machine's t3 cannot start a chat in a worktree" {
		t.Fatalf("old t3: %v", err)
	}
	if strings.Contains(readFile(t, e.log), "start\n/") {
		t.Fatal("thread start ran on a t3 without --worktree")
	}
}

func TestThreadsWorktreeFields(t *testing.T) {
	e := setup(t)
	db, err := sql.Open("sqlite", filepath.Join(e.home, ".t3", "userdata", "statev2.sqlite"))
	must(t, err)
	defer db.Close()
	for _, q := range []string{
		`create table orchestration_v2_projection_threads (thread_id text primary key, payload_json text not null)`,
		`insert into orchestration_v2_projection_threads values ('t-run','{"branch":"tec-h/abc","worktreePath":"/wt/app-1/tec-h-abc"}')`,
		`insert into orchestration_v2_projection_threads values ('t-wait','{"branch":"main","worktreePath":null}')`,
	} {
		_, err := db.Exec(q)
		must(t, err)
	}
	ts, err := machine(t, LocalLabel).Threads(context.Background(), "/work/a")
	must(t, err)
	if len(ts) != 2 || ts[0].Branch != "tec-h/abc" || ts[0].Worktree != "/wt/app-1/tec-h-abc" || ts[1].Branch != "" || ts[1].Worktree != "" {
		t.Fatalf("threads %+v", ts)
	}
}

func TestRemoteStartBranch(t *testing.T) {
	e := setup(t)
	worktreeT3(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(e.home, ".config"))
	writeMachines(t, `["devbox"]`)
	repo := gitRepo(t)
	res, err := machine(t, "devbox").(WorktreeStarter).StartInWorktree(context.Background(), repo, "go", ModelChoice{"claudeAgent", "m"}, nil, "tec-h/abc123")
	must(t, err)
	if res.ThreadID != "mcp:new-thread" || res.Worktree != "tec-h/abc123" || res.Note != "" { // set by RunCommand
		t.Fatalf("res %+v", res)
	}
	// The request's branch reached the remote side: its t3 got the worktree flags.
	if got := readFile(t, e.log); !strings.Contains(got, "--worktree\nmain\n--branch\ntec-h/abc123\n") {
		t.Fatalf("remote side did not start in a worktree: %q", got)
	}
}

// The note comes only from the remote's reply: a fake remote that sets worktree gets none; bare id or no field gets it.
func TestRemoteStartBranchOldRemote(t *testing.T) {
	e := setup(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(e.home, ".config"))
	writeMachines(t, `["devbox"]`)
	const older = "Started in the main checkout: tec-h on devbox is older. Update it to use worktrees."
	for reply, note := range map[string]string{
		`"mcp:old"`:                             older,
		`{"threadId":"mcp:old"}`:                older,
		`{"threadId":"mcp:old","worktree":"b"}`: "",
	} {
		fake := filepath.Join(t.TempDir(), "remote-tec-h")
		must(t, os.WriteFile(fake, []byte("#!/bin/sh\ncat > /dev/null\necho '"+reply+"'\n"), 0o755))
		t.Setenv("FAKE_SSH_EXEC", fake)
		res, err := machine(t, "devbox").(WorktreeStarter).StartInWorktree(context.Background(), "/work/a", "go", ModelChoice{"claudeAgent", "m"}, nil, "b")
		must(t, err)
		if res.ThreadID != "mcp:old" || res.Note != note {
			t.Fatalf("%s -> %+v", reply, res)
		}
	}
}

// RunCommand marks every successful worktree start, whatever backend served it.
func TestRemoteStartBranchMarksReply(t *testing.T) {
	setup(t)
	worktreeT3(t)
	repo := gitRepo(t)
	var out strings.Builder
	if RunCommand(strings.NewReader(`{"verb":"start","project":"`+repo+`","text":"go","provider":"p","model":"m","branch":"tec-h/x"}`), &out) != 0 ||
		!strings.Contains(out.String(), `"worktree":"tec-h/x"`) {
		t.Fatalf("reply %s", out.String())
	}
}
