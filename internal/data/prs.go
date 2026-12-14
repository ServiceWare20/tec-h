package data

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// PR is one pull request. Chats is every chat that recorded it, oldest first; ThreadID and ThreadTitle are Chats[0].
type PR struct {
	Number, Added, Deleted                                                       int
	Title, State, Author, Head, Base, URL, Review, Checks, ThreadID, ThreadTitle string
	Draft                                                                        bool
	Updated                                                                      time.Time
	Chats                                                                        []ChatLink
	ChecksPassed, ChecksFailed, ChecksPending                                    int // from gh's rollup; 0 without gh
}

// ChatLinks is the PR's chats: Chats, or the one chat an older tec-h sends, or nil.
func (p PR) ChatLinks() []ChatLink {
	if len(p.Chats) > 0 {
		return p.Chats
	}
	if p.ThreadID == "" {
		return nil
	}
	return []ChatLink{{ThreadID: p.ThreadID, ThreadTitle: p.ThreadTitle, Action: "opened"}}
}

type PRList struct {
	PRs          []PR
	Source, Note string // Source "gh" | "t3"
}

const (
	ghTimeout     = 10 * time.Second
	ghLookTimeout = 5 * time.Second
	prLimit       = "40"
)

// checkItem is one statusCheckRollup entry: a CheckRun (Status, Conclusion) or a StatusContext (State).
type checkItem struct{ Status, Conclusion, State string }

// checks folds a rollup into pass, fail, pending or none.
func checks(items []checkItem) string {
	if len(items) == 0 {
		return "none"
	}
	pending, allOK := false, true
	for _, c := range items {
		v := c.Conclusion
		if c.State != "" {
			v = c.State
		}
		switch {
		case v == "FAILURE" || v == "ERROR" || v == "TIMED_OUT":
			return "fail"
		case c.State == "PENDING" || c.State == "EXPECTED" || (c.State == "" && c.Status != "COMPLETED"):
			pending = true
		case v != "SUCCESS" && v != "SKIPPED" && v != "NEUTRAL":
			allOK = false
		}
	}
	switch {
	case pending:
		return "pending"
	case allOK:
		return "pass"
	}
	return "fail" // finished, not passed: cancelled, action required, stale
}

// checkCounts counts a rollup's checks: passed (success, skipped, neutral), pending (not finished), failed (the rest).
func checkCounts(items []checkItem) (passed, failed, pending int) {
	for _, c := range items {
		v := c.Conclusion
		if c.State != "" {
			v = c.State
		}
		switch {
		case v == "SUCCESS" || v == "SKIPPED" || v == "NEUTRAL":
			passed++
		case c.State == "PENDING" || c.State == "EXPECTED" || (c.State == "" && c.Status != "COMPLETED"):
			pending++
		default:
			failed++
		}
	}
	return passed, failed, pending
}

// ghCmd is gh in dir with prompts, update checks and colour off.
func ghCmd(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "NO_COLOR=1")
	cmd.WaitDelay = time.Second
	return cmd
}

// gh runs gh and returns stdout, or stderr's first line as the error.
func gh(ctx context.Context, timeout time.Duration, dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := ghCmd(ctx, dir, args...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg, _, _ := strings.Cut(strings.TrimSpace(errb.String()), "\n")
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("%s", trim(msg))
	}
	return out.Bytes(), nil
}

// prRecord is one entry of a thread's pullRequests[], rolled up: thread and title are its top-level chat's, agent is
// the sub-agent's title when a sub-agent recorded it; runs are the chat's.
type prRecord struct {
	repo, state, url, thread, title, agent, project, source string
	head, base, prTitle                                     string // the PR's branches and title
	number                                                  int
	merged, linked                                          time.Time
	runs                                                    []runSpan
}

func (l *local) prRecords(ctx context.Context) []prRecord {
	db, err := l.openDB()
	if err != nil {
		return nil
	}
	defer db.Close()
	return prRecords(ctx, db)
}

// prRecords reads the PR records of every listed chat and its sub-agents, in every project on this machine, in one
// query of the threads' payloads `t3 thread list` is made from (which lists open PRs only); only github.com
// owner/repo names pass.
func prRecords(ctx context.Context, db *sql.DB) []prRecord {
	rows, err := db.QueryContext(ctx, `select top.thread_id, top.title, case when top.thread_id = t.thread_id then '' else t.title end,
		p.workspace_root, coalesce(json_extract(j.value,'$.host'),''),
		coalesce(json_extract(j.value,'$.repository'),''), coalesce(json_extract(j.value,'$.number'),0), coalesce(json_extract(j.value,'$.url'),''),
		coalesce(json_extract(j.value,'$.snapshot.state'), json_extract(j.value,'$.state'), ''), coalesce(json_extract(j.value,'$.snapshot.mergedAt'),''),
		coalesce(json_extract(j.value,'$.linkedAt'),''), coalesce(json_extract(j.value,'$.source'),''),
		coalesce(json_extract(j.value,'$.snapshot.headBranch'),''), coalesce(json_extract(j.value,'$.snapshot.baseBranch'),''),
		coalesce(json_extract(j.value,'$.snapshot.title'),'')
		from orchestration_v2_projection_threads t join projection_projects p on p.project_id = t.project_id
		  join orchestration_v2_projection_threads top on top.deleted_at is null and top.archived_at is null
		    and top.thread_id = coalesce(case when json_valid(t.payload_json) then json_extract(t.payload_json,'$.lineage.rootThreadId') end, t.thread_id),
		  json_each(case when json_valid(t.payload_json) then t.payload_json else '{}' end, '$.pullRequests') j
		where t.deleted_at is null and t.archived_at is null and p.deleted_at is null and p.archived_at is null and json_valid(t.payload_json)
		order by p.pinned_at is not null desc, p.updated_at desc, t.updated_at desc`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var all []prRecord
	var chats []string
	for rows.Next() {
		var r prRecord
		var host, merged, linked string
		if rows.Scan(&r.thread, &r.title, &r.agent, &r.project, &host, &r.repo, &r.number, &r.url, &r.state, &merged, &linked, &r.source, &r.head, &r.base, &r.prTitle) != nil {
			continue
		}
		if (host == "" || host == "github.com") && validRepo(r.repo) && r.number > 0 {
			r.title, r.agent, r.url, r.state = cleanText(r.title), cleanText(r.agent), githubURL(r.url), strings.ToLower(r.state)
			r.head, r.base, r.prTitle = cleanText(r.head), cleanText(r.base), cleanText(r.prTitle)
			r.merged, _ = time.Parse(time.RFC3339Nano, merged)
			r.linked, _ = time.Parse(time.RFC3339Nano, linked)
			all = append(all, r)
			chats = append(chats, r.thread)
		}
	}
	runs := chatRuns(ctx, db, chats)
	for i := range all {
		all[i].runs = runs[all[i].thread]
	}
	return all
}

// setChats lists every (chat, agent) with a record of the PR once, by when it recorded it, main chat first; the first
// fills the older fields.
func (p *PR) setChats(recs []prRecord) {
	recs = slices.Clone(recs)
	sort.SliceStable(recs, func(i, j int) bool { return recs[i].linked.Before(recs[j].linked) })
	seen := map[[2]string]bool{}
	for _, r := range recs {
		if seen[[2]string{r.thread, r.agent}] {
			continue
		}
		seen[[2]string{r.thread, r.agent}] = true
		act := "opened"
		if r.source == "agent" {
			act = "agent"
		}
		run, _ := runAt(r.runs, r.linked)
		p.Chats = append(p.Chats, ChatLink{ThreadID: r.thread, ThreadTitle: r.title, Run: run, Action: act, At: r.linked, Agent: r.agent})
	}
	mainFirst(p.Chats)
	if len(p.Chats) > 0 {
		p.ThreadID, p.ThreadTitle = p.Chats[0].ThreadID, p.Chats[0].ThreadTitle
	}
}

// githubURL keeps a link only when it is on github.com.
func githubURL(u string) string {
	if strings.HasPrefix(u, "https://github.com/") {
		return u
	}
	return ""
}

// repoCache holds `gh api` answers for the session, failures included; the "repos" disk cache keeps them
// repoTTL for the next process.
type repoCache struct {
	mu sync.Mutex
	m  map[string]string
}

// repoTTL: transfers are rare, and the remote machine starts a new process for every call.
const repoTTL = time.Hour

type cachedRepo struct {
	Name string
	At   time.Time
}

func (d cachedRepo) fresh() bool {
	age := now().Sub(d.At)
	return age >= 0 && age <= repoTTL
}

// cachedNames is every current repo name a PR list ever looked up: gitlog never runs gh, and a name past repoTTL is
// still the best answer it has (repoTTL only says when a PR list asks again).
func (l *local) cachedNames() map[string]string {
	disk := map[string]cachedRepo{}
	loadCache("repos", &disk)
	out := map[string]string{}
	for r, d := range disk {
		out[r] = d.Name
	}
	l.repos.mu.Lock()
	maps.Copy(out, l.repos.m)
	l.repos.mu.Unlock()
	return out
}

// current maps each repo to its current owner/repo (GitHub redirects transferred repos), or to itself when gh
// cannot say. Repos not cached are looked up four at a time.
func (l *local) current(ctx context.Context, dir string, repos []string) map[string]string {
	c := &l.repos
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]string{}
	}
	disk := map[string]cachedRepo{}
	loadCache("repos", &disk)
	if disk == nil { // the file held null
		disk = map[string]cachedRepo{}
	}
	var ask []string
	for _, r := range repos {
		if _, ok := c.m[r]; ok || slices.Contains(ask, r) {
			continue
		}
		if d, ok := disk[r]; ok && d.fresh() {
			c.m[r] = d.Name
			continue
		}
		ask = append(ask, r)
	}
	if len(ask) > 0 {
		names := make([]string, len(ask))
		eachProject(len(ask), func(i int) {
			names[i] = ask[i]
			if out, err := gh(ctx, ghLookTimeout, dir, "api", "repos/"+ask[i], "--jq", ".full_name"); err == nil && validRepo(strings.TrimSpace(string(out))) {
				names[i] = strings.TrimSpace(string(out))
			}
		})
		if ctx.Err() != nil {
			// cut short by the caller: the raw names serve this call only (a 404 or ghLookTimeout is still kept)
			out := make(map[string]string, len(repos))
			for _, r := range repos {
				out[r] = r
				if n, ok := c.m[r]; ok {
					out[r] = n
				}
			}
			return out
		}
		for i, r := range ask {
			c.m[r], disk[r] = names[i], cachedRepo{names[i], now()}
		}
		saveCache("repos", disk)
	}
	out := make(map[string]string, len(repos))
	for _, r := range repos {
		out[r] = c.m[r]
	}
	return out
}

type ghPR struct {
	Number, Additions, Deletions                                int
	Title, State, HeadRefName, BaseRefName, URL, ReviewDecision string
	IsDraft                                                     bool
	Author                                                      struct{ Login string }
	UpdatedAt                                                   time.Time
	StatusCheckRollup                                           []checkItem
}

func prKey(repo string, n int) string { return fmt.Sprintf("%s#%d", strings.ToLower(repo), n) }

func (l *local) PRs(ctx context.Context, project string) (PRList, error) {
	if err := checkProject(project); err != nil {
		return PRList{}, err
	}
	var origin string
	if u, err := git(ctx, project, "remote", "get-url", "origin"); err == nil {
		origin = strings.TrimPrefix(webBase(strings.TrimSpace(string(u))), "https://github.com/")
	}
	recs := l.prRecords(ctx)
	var note string
	switch _, lookErr := exec.LookPath("gh"); {
	case origin == "":
		note = "no GitHub remote"
	case lookErr != nil:
		note = "gh is not installed on " + thisMachine()
	default:
		out, err := gh(ctx, ghTimeout, project, "pr", "list", "--repo", origin, "--state", "all", "--limit", prLimit, "--json",
			"number,title,state,isDraft,author,headRefName,baseRefName,updatedAt,url,reviewDecision,statusCheckRollup,additions,deletions")
		if err == nil {
			return l.ghList(ctx, project, out, recs)
		}
		if _, authErr := gh(ctx, ghLookTimeout, project, "auth", "status"); authErr != nil {
			note = "gh is not signed in on " + thisMachine()
		} else {
			note = "gh: " + err.Error()
		}
	}
	return chatPRs(recs, project, origin, note), nil
}

// ghList is gh's list, each PR marked with the chat whose record names it (current repo name + number).
func (l *local) ghList(ctx context.Context, project string, out []byte, recs []prRecord) (PRList, error) {
	var raw []ghPR
	if err := json.Unmarshal(out, &raw); err != nil {
		return PRList{}, fmt.Errorf("gh pr list: %w", err)
	}
	repos := make([]string, len(recs))
	for i, r := range recs {
		repos[i] = r.repo
	}
	names := l.current(ctx, project, repos)
	made := map[string][]prRecord{}
	for _, r := range recs {
		k := prKey(names[r.repo], r.number)
		made[k] = append(made[k], r)
	}
	list := PRList{Source: "gh"}
	for _, g := range raw {
		pr := PR{Number: g.Number, Added: g.Additions, Deleted: g.Deletions, Title: cleanText(g.Title), State: strings.ToLower(g.State),
			Author: cleanText(g.Author.Login), Head: cleanText(g.HeadRefName), Base: cleanText(g.BaseRefName), URL: githubURL(g.URL),
			Review: g.ReviewDecision, Checks: checks(g.StatusCheckRollup), Draft: g.IsDraft, Updated: g.UpdatedAt}
		pr.ChecksPassed, pr.ChecksFailed, pr.ChecksPending = checkCounts(g.StatusCheckRollup)
		// gh gives each URL under the repo's current name
		if parts := strings.Split(strings.TrimPrefix(pr.URL, "https://github.com/"), "/"); len(parts) >= 2 {
			pr.setChats(made[prKey(parts[0]+"/"+parts[1], pr.Number)])
		}
		list.PRs = append(list.PRs, pr)
	}
	rank := func(p PR) int {
		switch {
		case p.State == "open" && !p.Draft:
			return 0
		case p.State == "open":
			return 1
		}
		return 2
	}
	sort.SliceStable(list.PRs, func(i, j int) bool {
		a, b := list.PRs[i], list.PRs[j]
		if rank(a) != rank(b) {
			return rank(a) < rank(b)
		}
		return a.Updated.After(b.Updated)
	})
	return list, nil
}

// chatPRs is the list when gh cannot answer: the PRs T3's records name, with state only. Records of this
// project's own chats count by number when the project has a GitHub origin; others need the origin's name.
func chatPRs(recs []prRecord, project, origin, note string) PRList {
	list := PRList{Source: "t3", Note: note}
	row, byNumber := map[string]int{}, false
	var made [][]prRecord // by row
	for _, r := range recs {
		own, same := r.project == project, origin != "" && strings.EqualFold(r.repo, origin)
		if !own && !same {
			continue
		}
		k := prKey(r.repo, r.number)
		if origin != "" { // every row is the origin's PR, whatever name its records use
			k = prKey(origin, r.number)
		}
		i, ok := row[k]
		if !ok {
			i = len(list.PRs)
			row[k] = i
			byNumber = byNumber || (origin != "" && !same)
			list.PRs = append(list.PRs, PR{Number: r.number, State: r.state, URL: r.url})
			made = append(made, nil)
		}
		made[i] = append(made[i], r)
		if list.PRs[i].Title == "" {
			list.PRs[i].Title = r.prTitle
		}
	}
	for i := range list.PRs {
		list.PRs[i].setChats(made[i])
	}
	if byNumber {
		list.Note += " · chats matched by number"
	}
	sort.SliceStable(list.PRs, func(i, j int) bool {
		a, b := list.PRs[i], list.PRs[j]
		if (a.State == "open") != (b.State == "open") {
			return a.State == "open"
		}
		return a.Number > b.Number
	})
	return list
}
