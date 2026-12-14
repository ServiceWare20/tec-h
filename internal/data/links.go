package data

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// creatingRe matches the reflog subjects that make a commit (plan 2.4, research/q10-link-rule.py). Fetch,
// fast-forward, rebase (finish), branch creation and checkout never match, so what a run brought in stays unlinked.
var creatingRe = regexp.MustCompile(`^(commit( \((amend|merge|cherry-pick|initial)\))?|cherry-pick|` + rebased + `|(merge [^:]+|pull( [^:]*)?): Merge made)`)

// rebased is the rebase and pull-rebase part of creatingRe, which action() also reads.
const rebased = `(rebase( -i| -m)?|pull( [^(:]*)?) \((pick|continue|squash|fixup|reword)\)`

var rebasedRe = regexp.MustCompile(`^` + rebased)

// Branch names every chat works on; naming one is no sign that a chat made a commit there.
var sharedBranches = map[string]bool{"main": true, "master": true, "dev": true}

// ChatLink is one event in a commit's or a PR's log (plan S2.X.a). ThreadID and ThreadTitle are always the top-level
// chat; Agent is the sub-agent that did it, "" when the chat did. Run 0: no run of the chat had started.
type ChatLink struct {
	ThreadID, ThreadTitle string
	Run                   int
	Action                string // made amended merged cherry-picked rebased pr-merged branch; PRs: opened agent
	At                    time.Time
	Guess                 bool   // a tie between chats sharing one checkout
	Checkout              string // the worktree folder's last part, "repo root", or "" when unknown
	Agent                 string
}

// linksCap is how many entries a commit's log keeps; every chat keeps its first entry even past it.
const linksCap = 8

// OtherChats is the "+N" of a log: the top-level chats in it other than the first entry's.
func OtherChats(links []ChatLink) int {
	if len(links) == 0 {
		return 0
	}
	seen := map[string]bool{links[0].ThreadID: true}
	for _, l := range links {
		seen[l.ThreadID] = true
	}
	return len(seen) - 1
}

// linkAt is a log entry with the start of its run, which orders entries made at the same time.
type linkAt struct {
	ChatLink
	start time.Time
}

// linkCache keeps each project's run links until its newest checkpoint changes.
type linkCache struct {
	mu sync.Mutex
	m  map[string]cachedLinks
}

type cachedLinks struct {
	key   string
	links map[string][]linkAt
}

// chatRef is a thread of the project with its top-level chat; agent is its own title when it is a sub-agent.
type chatRef struct{ id, title, branch, worktree, top, topTitle, agent string }

// link is an entry of c at t in run; a sub-agent's entry, or one with no run (0), takes its top-level chat's run at t.
func (c chatRef) link(action string, t time.Time, run int, runsOf map[string][]runSpan) ChatLink {
	if c.agent != "" || run == 0 {
		run, _ = runAt(runsOf[c.top], t)
	}
	return ChatLink{ThreadID: c.top, ThreadTitle: c.topTitle, Run: run, Action: action, At: t, Agent: c.agent}
}

// run is one run of a chat that ended in a checkpoint: commits in from..to were in the repo by its end.
type run struct {
	chatRef
	ord        int
	from, to   string
	start, end time.Time
}

// addLinks marks the commits and branches of lg with the chat that made them, and gives each local branch its base.
// It is best effort: a link that cannot be worked out is left empty, and the log is shown without it.
func (l *local) addLinks(ctx context.Context, project string, lg *GitLog) {
	db, err := l.openDB()
	if err != nil {
		setBases(lg, nil)
		return
	}
	defer db.Close()
	chats, _ := projectChats(ctx, db, project) // none read: PRs merged on GitHub still link
	var tops []string
	for _, c := range chats {
		tops = append(tops, c.top)
	}
	runsOf := chatRuns(ctx, db, tops)
	all := map[string][]linkAt{}
	if len(chats) > 0 {
		for h, ls := range l.runLinks(ctx, db, project, chats, runsOf) {
			all[h] = append(all[h], ls...) // a copy: the cache keeps its own
		}
	}
	recs := l.repoRecords(lg, prRecords(ctx, db))
	prMerged(lg, recs, all)
	for i, c := range lg.Commits {
		setLinks(&lg.Commits[i], all[c.Hash])
	}
	branchLinks(lg, chats, runsOf, project)
	setBases(lg, recs)
}

// repoRecords keeps the records of lg's GitHub repo, under its raw name or the current name a PR list already
// resolved; gitlog never runs gh.
func (l *local) repoRecords(lg *GitLog, recs []prRecord) []prRecord {
	origin := strings.TrimPrefix(lg.WebBase, "https://github.com/")
	if origin == "" {
		return nil
	}
	names := l.cachedNames()
	var out []prRecord
	for _, r := range recs {
		if strings.EqualFold(r.repo, origin) || strings.EqualFold(names[r.repo], origin) {
			out = append(out, r)
		}
	}
	return out
}

var prSubjectRe = regexp.MustCompile(`\(#([0-9]+)\)$|^Merge pull request #([0-9]+) from `)

// prMergeWindow is how far a record's mergedAt may be from the merge commit's committer time.
const prMergeWindow = 10 * time.Minute

// prMerged links each commit GitHub made when merging a PR (a squash "Title (#N)" or "Merge pull request #N from …")
// to every chat with a record of this repo's (recs) #N merged at that time (plan S2.X.c).
func prMerged(lg *GitLog, recs []prRecord, all map[string][]linkAt) {
	byNumber := map[int][]prRecord{}
	for _, r := range recs {
		if !r.merged.IsZero() {
			byNumber[r.number] = append(byNumber[r.number], r)
		}
	}
	for _, c := range lg.Commits {
		m := prSubjectRe.FindStringSubmatch(c.Subject)
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[1] + m[2])
		for _, r := range byNumber[n] {
			if r.merged.Sub(c.committed).Abs() > prMergeWindow {
				continue
			}
			run, start := runAt(r.runs, r.merged)
			cl := ChatLink{ThreadID: r.thread, ThreadTitle: r.title, Run: run, Action: "pr-merged", At: r.merged, Agent: r.agent}
			all[c.Hash] = append(all[c.Hash], linkAt{cl, start})
		}
	}
}

// setLinks orders a commit's entries (time, sure before guess, later-started run first, then main chat first), keeps
// one per (chat, agent, run, action) and caps them, then mirrors the first into the older fields.
func setLinks(c *Commit, ls []linkAt) {
	sort.SliceStable(ls, func(i, j int) bool {
		a, b := ls[i], ls[j]
		switch {
		case !a.At.Equal(b.At):
			return a.At.Before(b.At)
		case a.Guess != b.Guess:
			return !a.Guess
		case !a.start.Equal(b.start):
			return a.start.After(b.start)
		case a.ThreadID != b.ThreadID:
			return a.ThreadID < b.ThreadID
		}
		return a.Agent < b.Agent
	})
	type key struct {
		chat, agent, action string
		run                 int
	}
	seen, chats := map[key]bool{}, map[string]bool{}
	var uniq []ChatLink
	for _, l := range ls {
		if k := (key{l.ThreadID, l.Agent, l.Action, l.Run}); !seen[k] {
			seen[k] = true
			chats[l.ThreadID] = true
			uniq = append(uniq, l.ChatLink)
		}
	}
	if len(uniq) == 0 {
		return
	}
	mainFirst(uniq)
	extra := max(linksCap, len(chats)) - len(chats) // room for entries after each chat's first
	shown := map[string]bool{}
	c.Links, c.LinksMore = nil, 0
	for _, l := range uniq {
		switch {
		case !shown[l.ThreadID]:
			shown[l.ThreadID] = true
		case extra > 0:
			extra--
		default:
			c.LinksMore++
			continue
		}
		c.Links = append(c.Links, l)
	}
	f := c.Links[0]
	c.ThreadID, c.ThreadTitle, c.RunOrdinal, c.LinkGuess = f.ThreadID, f.ThreadTitle, f.Run, f.Guess
}

// mainFirst groups each top-level chat's entries in the order the chats first appear, the chat's own before its
// sub-agents' (owner 2026-12-12: "main chat first").
func mainFirst(ls []ChatLink) {
	rank := map[string]int{}
	for _, l := range ls {
		if _, ok := rank[l.ThreadID]; !ok {
			rank[l.ThreadID] = len(rank)
		}
	}
	sort.SliceStable(ls, func(i, j int) bool {
		a, b := ls[i], ls[j]
		if rank[a.ThreadID] != rank[b.ThreadID] {
			return rank[a.ThreadID] < rank[b.ThreadID]
		}
		return a.Agent == "" && b.Agent != ""
	})
}

type runSpan struct {
	ord        int
	start, end time.Time
}

// chatRuns is the runs of each of the chats in order, for a link with no run of its own; nil when they cannot be read.
func chatRuns(ctx context.Context, db *sql.DB, chats []string) map[string][]runSpan {
	ids, _ := json.Marshal(chats)
	rows, err := db.QueryContext(ctx, `select thread_id, ordinal, coalesce(json_extract(payload_json,'$.startedAt'),''), coalesce(completed_at,'')
		from orchestration_v2_projection_runs where thread_id in (select value from json_each(?))
		order by thread_id, ordinal`, string(ids))
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := map[string][]runSpan{}
	for rows.Next() {
		var id, start, end string
		var r runSpan
		if rows.Scan(&id, &r.ord, &start, &end) != nil {
			continue
		}
		var err error
		if r.start, err = time.Parse(time.RFC3339Nano, start); err != nil {
			continue
		}
		if r.end, err = time.Parse(time.RFC3339Nano, end); err != nil {
			r.end = now() // still running
		}
		out[id] = append(out[id], r)
	}
	return out
}

// runAt is the run whose window holds t, else the last run started before t, with its start; 0 when no run had started.
func runAt(runs []runSpan, t time.Time) (int, time.Time) {
	var last runSpan
	for _, r := range runs {
		if r.start.After(t) {
			continue
		}
		if !t.After(r.end) {
			return r.ord, r.start
		}
		last = r
	}
	return last.ord, last.start
}

// projectChats is every thread of the project with its top-level chat (T3 stamps each thread with the top of its
// tree); a thread whose top-level chat is deleted is left out.
func projectChats(ctx context.Context, db *sql.DB, project string) (map[string]chatRef, error) {
	rows, err := db.QueryContext(ctx, `select t.thread_id, t.title, coalesce(json_extract(t.payload_json,'$.branch'),''),
		coalesce(json_extract(t.payload_json,'$.worktreePath'),''), top.thread_id, top.title
		from orchestration_v2_projection_threads t join orchestration_v2_projection_threads top
		  on top.thread_id = coalesce(json_extract(t.payload_json,'$.lineage.rootThreadId'), t.thread_id) and top.deleted_at is null
		where t.deleted_at is null and t.project_id in (select project_id from projection_projects where workspace_root = ? and deleted_at is null)`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	chats := map[string]chatRef{}
	for rows.Next() {
		var c chatRef
		if err := rows.Scan(&c.id, &c.title, &c.branch, &c.worktree, &c.top, &c.topTitle); err != nil {
			return nil, err
		}
		c.title, c.topTitle = cleanText(c.title), cleanText(c.topTitle)
		if c.top != c.id {
			c.agent = c.title
		}
		chats[c.id] = c
	}
	return chats, rows.Err()
}

// runLinks links each commit to every run that made it (plan S2.X.b), cached per project until its newest checkpoint
// changes.
func (l *local) runLinks(ctx context.Context, db *sql.DB, project string, chats map[string]chatRef, runsOf map[string][]runSpan) map[string][]linkAt {
	rows, err := db.QueryContext(ctx, `select c.checkpoint_id, c.thread_id, c.app_run_ordinal, coalesce(json_extract(c.payload_json,'$.ref'),''),
		c.captured_at, coalesce(json_extract(r.payload_json,'$.startedAt'),'')
		from orchestration_v2_projection_checkpoints c
		left join orchestration_v2_projection_runs r on r.run_id = c.run_id
		where c.app_run_ordinal is not null and c.thread_id in (select thread_id from orchestration_v2_projection_threads
		  where project_id in (select project_id from projection_projects where workspace_root = ? and deleted_at is null))
		order by c.thread_id, c.app_run_ordinal`, project)
	if err != nil {
		return nil
	}
	type cp struct {
		thread, ref    string
		ord            int
		start, capture time.Time
	}
	var cps []cp
	var newest, newestAt string
	for rows.Next() {
		var id, thread, ref, captured, started string
		var ord int
		if rows.Scan(&id, &thread, &ord, &ref, &captured, &started) != nil {
			continue
		}
		if captured > newestAt {
			newest, newestAt = id, captured
		}
		capT, err1 := time.Parse(time.RFC3339Nano, captured)
		startT, err2 := time.Parse(time.RFC3339Nano, started)
		if _, ok := chats[thread]; ok && err1 == nil && err2 == nil && ref != "" {
			cps = append(cps, cp{thread, ref, ord, startT, capT})
		}
	}
	rows.Close()
	key := newest + "|" + strconv.Itoa(len(cps))
	c := &l.links
	c.mu.Lock()
	defer c.mu.Unlock()
	if got, ok := c.m[project]; ok && got.key == key {
		return got.links
	}

	links := map[string][]linkAt{}
	done := false // a failed git call is not cached: the next load tries again
	defer func() {
		if !done {
			return
		}
		if c.m == nil {
			c.m = map[string]cachedLinks{}
		}
		c.m[project] = cachedLinks{key, links}
	}()
	out, err := git(ctx, project, "for-each-ref", "refs/t3/orchestration-v2/checkpoints", "--format=%(refname)%1f%(objectname)")
	if err != nil {
		return links
	}
	obj := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		if ref, o, ok := strings.Cut(line, gitFieldSep); ok {
			obj[ref] = o
		}
	}
	var objs []string
	for _, p := range cps {
		if o := obj[p.ref]; o != "" {
			objs = append(objs, o)
		}
	}
	// each checkpoint commit's parent is HEAD at the end of that run
	if out, err = gitInput(ctx, project, strings.Join(objs, "\n"), "rev-list", "--no-walk", "--parents", "--stdin"); err != nil {
		return links
	}
	head := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		if f := strings.Fields(line); len(f) > 1 {
			head[f[0]] = f[1]
		}
	}
	var runs []run
	prev := map[string]string{}
	for _, p := range cps {
		to := head[obj[p.ref]]
		from := prev[p.thread]
		prev[p.thread] = to
		if from != "" && to != "" && from != to {
			runs = append(runs, run{chatRef: chats[p.thread], ord: p.ord, from: from, to: to, start: p.start, end: p.capture})
		}
	}
	if len(runs) == 0 {
		done = true
		return links
	}
	tips := map[string]bool{}
	for _, r := range runs {
		tips[r.to] = true
	}
	var tipList []string
	for t := range tips {
		tipList = append(tipList, t)
	}
	g, err := readDAG(ctx, project, tipList)
	if err != nil {
		return links
	}
	made, root, err := creations(ctx, project)
	if err != nil {
		return links
	}
	for h, entries := range made {
		n, ok := g.nodes[h]
		if !ok {
			continue
		}
		inRange := map[int]bool{} // by run: h is in its prevParent..parent
		for _, e := range entries {
			if e.worktree == "" && slices.ContainsFunc(entries, func(o creation) bool {
				return o.worktree != "" && o.at.Equal(e.at) && o.action == e.action
			}) {
				continue // the branch's own line for a checkout's entry
			}
			var cands, match []run
			for i, r := range runs {
				if n.at.Before(r.start) || n.at.After(r.end) || e.at.Before(r.start) || e.at.After(r.end) {
					continue
				}
				in, ok := inRange[i]
				if !ok {
					in = g.reaches(r.to, h) && !g.reaches(r.from, h)
					inRange[i] = in
				}
				if !in {
					continue
				}
				cands = append(cands, r)
				wt := r.worktree
				if wt == "" {
					wt = root
				}
				if e.worktree != "" && samePath(e.worktree, wt) {
					match = append(match, r)
				}
			}
			pick, guess := match, len(match) > 1
			if len(match) == 0 {
				pick, guess = cands, true
			}
			for _, r := range pick {
				cl := r.link(e.action, e.at, r.ord, runsOf)
				cl.Guess, cl.Checkout = guess, checkout(e.worktree, root)
				links[h] = append(links[h], linkAt{cl, r.start})
			}
		}
	}
	done = true
	return links
}

// checkout names a worktree folder for the log: its last part, "repo root", or "" when unknown.
func checkout(wt, root string) string {
	switch {
	case wt == "":
		return ""
	case samePath(wt, root):
		return "repo root"
	}
	return filepath.Base(wt)
}

func samePath(a, b string) bool { return realPaths{}.same(a, b) }

// realPaths keeps each folder's EvalSymlinks for one load: comparing every branch with every chat resolved each
// path again, an lstat per path part, and was most of gitlog's time on a repo with many of both (S5 L7).
type realPaths map[string]string

func (r realPaths) same(a, b string) bool {
	if a == b {
		return true
	}
	ra, rb := r.of(a), r.of(b)
	return ra != "" && ra == rb
}

// of is p with its symlinks resolved, "" when it cannot be resolved.
func (r realPaths) of(p string) string {
	rp, ok := r[p]
	if !ok {
		rp, _ = filepath.EvalSymlinks(p)
		r[p] = rp
	}
	return rp
}

type dagNode struct {
	at      time.Time
	parents []string
	gen     int
}

type dag struct{ nodes map[string]*dagNode }

// readDAG reads the history behind tips with committer times; gen is the longest path to a root, so a commit can
// only reach commits of a lower gen.
func readDAG(ctx context.Context, project string, tips []string) (dag, error) {
	out, err := gitInput(ctx, project, strings.Join(tips, "\n"), "rev-list", "--parents", "--timestamp", "--ignore-missing", "--stdin")
	if err != nil {
		return dag{}, err
	}
	g := dag{nodes: map[string]*dagNode{}}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		g.nodes[f[1]] = &dagNode{at: unixTime(f[0]), parents: f[2:]}
	}
	var gen func(h string) int
	gen = func(h string) int {
		n, ok := g.nodes[h]
		if !ok {
			return 0
		}
		if n.gen == 0 {
			n.gen = 1
			for _, p := range n.parents {
				n.gen = max(n.gen, gen(p)+1)
			}
		}
		return n.gen
	}
	for h := range g.nodes {
		gen(h)
	}
	return g, nil
}

func (g dag) reaches(from, to string) bool {
	target, ok := g.nodes[to]
	if !ok {
		return false
	}
	seen := map[string]bool{}
	stack := []string{from}
	for len(stack) > 0 {
		h := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		n, ok := g.nodes[h]
		if h == to {
			return true
		}
		if !ok || seen[h] || n.gen <= target.gen {
			continue
		}
		seen[h] = true
		stack = append(stack, n.parents...)
	}
	return false
}

type creation struct {
	at       time.Time
	worktree string // "" when the entry is not a checkout's HEAD
	action   string
}

// action is what a creating reflog entry did, as the log shows it.
func action(subject string) string {
	switch {
	case strings.HasPrefix(subject, "commit (amend)"):
		return "amended"
	case strings.HasPrefix(subject, "commit (merge)"):
		return "merged"
	case strings.HasPrefix(subject, "commit (cherry-pick)"), strings.HasPrefix(subject, "cherry-pick"):
		return "cherry-picked"
	case strings.HasPrefix(subject, "commit"):
		return "made"
	case rebasedRe.MatchString(subject):
		return "rebased"
	}
	return "merged" // merge …: Merge made, pull …: Merge made
}

// creations reads every reflog entry that made a commit, with the checkout it was made in, and the repo root.
func creations(ctx context.Context, project string) (map[string][]creation, string, error) {
	out, err := git(ctx, project, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, "", err
	}
	var root string
	wts := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		if p, ok := strings.CutPrefix(line, "worktree "); ok {
			if root == "" {
				root = p
			}
			wts[filepath.Base(p)] = p // shortcut: git names a worktree's admin folder after its path's last part unless that clashes
		}
	}
	if out, err = git(ctx, project, "reflog", "show", "--all", "--date=unix", "--format=%H%x1f%gd%x1f%gs"); err != nil {
		return nil, "", err
	}
	made := map[string][]creation{}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.SplitN(line, gitFieldSep, 3)
		if len(f) != 3 || !creatingRe.MatchString(f[2]) {
			continue
		}
		ref, stamp, ok := strings.Cut(strings.TrimSuffix(f[1], "}"), "@{")
		if !ok {
			continue
		}
		c := creation{at: unixTime(stamp), action: action(f[2])}
		if ref == "HEAD" {
			c.worktree = root
		} else if name, ok := strings.CutPrefix(ref, "worktrees/"); ok && strings.HasSuffix(name, "/HEAD") {
			c.worktree = wts[strings.TrimSuffix(name, "/HEAD")]
		}
		made[f[0]] = append(made[f[0]], c)
	}
	return made, root, nil
}

// branchLinks: a branch belongs to the top-level chat working in its worktree, else to the one top-level chat that
// names it (a sub-agent's name counts for its chat); a commit with no link and on exactly one local branch takes that
// branch's named chat.
func branchLinks(lg *GitLog, chats map[string]chatRef, runsOf map[string][]runSpan, root string) {
	ids := slices.Sorted(maps.Keys(chats)) // the same owner on every load when two chats share a worktree
	named := map[string][]chatRef{}        // one per top-level chat, its own entry before its sub-agents'
	for _, id := range ids {
		c := chats[id]
		if c.branch == "" || sharedBranches[c.branch] {
			continue
		}
		switch i := slices.IndexFunc(named[c.branch], func(o chatRef) bool { return o.top == c.top }); {
		case i < 0:
			named[c.branch] = append(named[c.branch], c)
		case c.agent == "":
			named[c.branch][i] = c
		}
	}
	idx := map[string]int{}
	for i, c := range lg.Commits {
		idx[c.Hash] = i
	}
	wt, real := map[string]string{}, realPaths{}
	on := make([][]string, len(lg.Commits))
	for i, b := range lg.Branches {
		if b.Remote {
			continue
		}
		wt[b.Name] = b.Worktree
		for _, id := range ids {
			if c := chats[id]; c.worktree != "" && b.Worktree != "" && real.same(c.worktree, b.Worktree) {
				lg.Branches[i].ThreadID, lg.Branches[i].ThreadTitle = c.top, c.topTitle
				break
			}
		}
		if cs := named[b.Name]; lg.Branches[i].ThreadID == "" && len(cs) == 1 {
			lg.Branches[i].ThreadID, lg.Branches[i].ThreadTitle = cs[0].top, cs[0].topTitle
		}
		seen := map[int]bool{}
		for stack := []string{b.Hash}; len(stack) > 0; {
			j, ok := idx[stack[len(stack)-1]]
			stack = stack[:len(stack)-1]
			if !ok || seen[j] {
				continue
			}
			seen[j] = true
			on[j] = append(on[j], b.Name)
			stack = append(stack, lg.Commits[j].Parents...)
		}
	}
	for i, c := range lg.Commits {
		if len(c.Links) > 0 || len(on[i]) != 1 {
			continue
		}
		if cs := named[on[i][0]]; len(cs) == 1 {
			cl := cs[0].link("branch", c.When, 0, runsOf)
			cl.Checkout = checkout(wt[on[i][0]], root)
			setLinks(&lg.Commits[i], []linkAt{{ChatLink: cl}})
		}
	}
}
