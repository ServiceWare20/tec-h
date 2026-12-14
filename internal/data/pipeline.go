package data

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

var (
	boardIDRe = regexp.MustCompile(`Board ID:?\s+([A-Za-z0-9](?:[A-Za-z0-9._/-]*[A-Za-z0-9])?)`)
	roleRe    = regexp.MustCompile(`Role:\s*([a-z][a-z-]*)`)
	goalRe    = regexp.MustCompile(`Goal:\s*(.+)`)
	folderRe  = regexp.MustCompile(`Task folder:\s*(\S+)`)
)

// pipelineRoles are the role files in ~/.claude/agents/; a new pipeline role needs a line here.
var pipelineRoles = map[string]bool{"curiosity-architect": true, "plan-checker": true, "designer": true, "design-checker": true,
	"engineer": true, "code-checker": true, "qa-tester": true, "tie-breaker": true, "gate-delegate": true}

func head(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func submatch(re *regexp.Regexp, s string) string {
	if m := re.FindStringSubmatch(head(s, 1000)); m != nil {
		return m[1]
	}
	return ""
}

// parseBrief reads the fields of an agent's first brief and its latest resume. Board ID and goal come from the
// latest when it has them; role and task folder only from the first. The task folder is raw: see taskFolder.
func parseBrief(first, latest string) (role, boardID, goal, folder string) {
	if r := submatch(roleRe, first); pipelineRoles[r] {
		role = r
	}
	if boardID = submatch(boardIDRe, latest); boardID == "" {
		boardID = submatch(boardIDRe, first)
	}
	if goal = goalLine(latest); goal == "" {
		goal = goalLine(first)
	}
	return role, boardID, goal, submatch(folderRe, first)
}

// goalLine is the whole goal line when "Goal:" starts in the first 1,000 characters: full text everywhere (7.22).
// A brief is untrusted text, so a line over goalMax is cut at a word and ends with "…".
func goalLine(s string) string {
	m := goalRe.FindStringSubmatchIndex(s)
	if m == nil || utf8.RuneCountInString(s[:m[0]]) >= 1000 {
		return ""
	}
	g := s[m[2]:m[3]]
	if len(g) <= goalMax {
		return g
	}
	g = strings.ToValidUTF8(g[:goalMax], "")
	if i := strings.LastIndexFunc(g, unicode.IsSpace); i >= len(g)-64 { // a word cut only near the end, else a hard cut
		g = g[:i]
	}
	return strings.TrimRightFunc(g, unicode.IsSpace) + "…"
}

// goalMax is the longest goal kept, in bytes: the longest real goal line is under 1,400 characters.
const goalMax = 8 << 10

const taskFileMax = 256 << 10

// taskFolder accepts a brief's task folder only when it is a real pipeline folder under $HOME: the brief is untrusted text.
func taskFolder(raw string) (string, bool) {
	if !filepath.IsAbs(raw) {
		return "", false
	}
	p, err := filepath.EvalSymlinks(filepath.Clean(raw))
	if err != nil {
		return "", false
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false
	}
	if home, err = filepath.EvalSymlinks(home); err != nil {
		return "", false
	}
	if !strings.HasPrefix(p, home+string(filepath.Separator)) || !strings.Contains(p, "/.pipeline/") {
		return "", false
	}
	if fi, err := os.Lstat(filepath.Join(p, "plan.md")); err != nil || !fi.Mode().IsRegular() {
		return "", false
	}
	return p, true
}

// readTaskFile reads a regular file of at most 256 KB.
func readTaskFile(dir, name string) (string, error) {
	p := filepath.Join(dir, name)
	fi, err := os.Lstat(p)
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s: not a regular file", p)
	}
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, taskFileMax+1))
	if err != nil {
		return "", err
	}
	if len(b) > taskFileMax {
		return "", errors.New(p + ": over 256 KB")
	}
	return string(b), nil
}

type taskFiles struct{ plan, ledger string }

func readTaskFiles(dir string) taskFiles {
	var f taskFiles
	f.plan, _ = readTaskFile(dir, "plan.md") // an unreadable file just means no board ETA
	f.ledger, _ = readTaskFile(dir, "ledger.md")
	return f
}

var (
	clockRe    = regexp.MustCompile(`\b(\d{1,2}):(\d{2})\b`)
	durationRe = regexp.MustCompile(`(\d+)\s*(min|h)`)
)

func cells(line string) []string {
	cs := strings.Split(strings.Trim(strings.TrimSpace(line), "|"), "|")
	for i, c := range cs {
		cs[i] = strings.Trim(strings.TrimSpace(c), "`*")
	}
	return cs
}

func clock(h, m string, day time.Time) (time.Time, bool) {
	hh, _ := strconv.Atoi(h)
	mm, _ := strconv.Atoi(m)
	if hh > 23 || mm > 59 {
		return time.Time{}, false
	}
	return time.Date(day.Year(), day.Month(), day.Day(), hh, mm, 0, 0, day.Location()), true
}

// boardCell returns the ETA cell of the row for id in the first table whose header has ID and ETA columns:
// an exact ID, else the longest ID that is a prefix of id followed by ".".
func boardCell(plan, id string) (string, bool) {
	for _, block := range strings.Split(plan, "\n\n") {
		lines := strings.Split(block, "\n")
		idCol, etaCol := -1, -1
		if strings.HasPrefix(lines[0], "|") {
			for i, c := range cells(lines[0]) {
				switch c {
				case "ID":
					idCol = i
				case "ETA":
					etaCol = i
				}
			}
		}
		if idCol < 0 || etaCol < 0 {
			continue
		}
		var cell string
		best := -1
		for _, l := range lines[1:] {
			cs := cells(l)
			if len(cs) <= max(idCol, etaCol) {
				continue
			}
			if rid := cs[idCol]; rid == id {
				return cs[etaCol], true
			} else if strings.HasPrefix(id, rid+".") && len(rid) > best {
				best, cell = len(rid), cs[etaCol]
			}
		}
		return cell, best >= 0
	}
	return "", false
}

// boardETA turns the board cell into a time: a clock time is today's; a duration alone is added to the time of
// the ledger line `[HH:MM] … <id> start`.
// shortcut: a time earlier than now is still "today"; a board that spans midnight needs a date in the cell.
func boardETA(plan, ledger, id string, today time.Time) (time.Time, bool) {
	cell, ok := boardCell(plan, id)
	if !ok {
		return time.Time{}, false
	}
	if m := clockRe.FindStringSubmatch(cell); m != nil {
		return clock(m[1], m[2], today)
	}
	var d time.Duration
	for _, m := range durationRe.FindAllStringSubmatch(cell, -1) {
		n, _ := strconv.Atoi(m[1])
		if m[2] == "h" {
			d += time.Duration(n) * time.Hour
		} else {
			d += time.Duration(n) * time.Minute
		}
	}
	if d == 0 {
		return time.Time{}, false
	}
	startRe := regexp.MustCompile(`^\[(\d{1,2}):(\d{2})\].*(?:^|[^A-Za-z0-9._/-])` + regexp.QuoteMeta(id) + ` start\b`)
	var start time.Time
	for _, l := range strings.Split(ledger, "\n") {
		if m := startRe.FindStringSubmatch(l); m != nil {
			if t, ok := clock(m[1], m[2], today); ok {
				start = t
			}
		}
	}
	if start.IsZero() {
		return time.Time{}, false
	}
	return start.Add(d), true
}

// segments returns, for each user message, the time to the last message before the next user message.
func segments(msgs []message) []time.Duration {
	var out []time.Duration
	for i, m := range msgs {
		if m.role != "user" {
			continue
		}
		j := i + 1
		for j < len(msgs) && msgs[j].role != "user" {
			j++
		}
		out = append(out, msgs[j-1].at.Sub(m.at))
	}
	return out
}

func median(ds []time.Duration) time.Duration {
	s := append([]time.Duration(nil), ds...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	if n := len(s); n%2 == 0 {
		return (s[n/2-1] + s[n/2]) / 2
	}
	return s[len(s)/2]
}

const (
	historyAgents = 50
	historyMin    = 3
	historyTTL    = 10 * time.Minute
)

// histCache keeps segment samples per role and model for 10 minutes. A `tec-h data` call is a new process and recomputes.
type histCache struct {
	mu      sync.Mutex
	at      time.Time
	samples map[string][]time.Duration
}

// historySamples reads the segments of the last 50 completed agents with this role (from their first brief) and model.
func historySamples(ctx context.Context, db *sql.DB, role, model string) ([]time.Duration, error) {
	rows, err := db.QueryContext(ctx, `select t.thread_id,
		(select substr(coalesce(json_extract(m.payload_json,'$.text'), ''), 1, 1000) from orchestration_v2_projection_messages m
		  where m.thread_id = t.thread_id and m.role = 'user' order by m.created_at limit 1)
		from orchestration_v2_projection_threads t
		where t.deleted_at is null and json_extract(t.payload_json,'$.modelSelection.model') = ?
		  and (select s.status from orchestration_v2_projection_subagents s where s.child_thread_id = t.thread_id order by s.updated_at desc limit 1) = 'completed'
		order by t.updated_at desc`, model)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		var brief sql.NullString
		if err := rows.Scan(&id, &brief); err != nil {
			rows.Close()
			return nil, err
		}
		if r, _, _, _ := parseBrief(brief.String, ""); r == role && len(ids) < historyAgents {
			ids = append(ids, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []time.Duration
	for _, id := range ids {
		mrows, err := db.QueryContext(ctx, `select role, created_at from orchestration_v2_projection_messages where thread_id = ? order by created_at`, id)
		if err != nil {
			return nil, err
		}
		var msgs []message
		for mrows.Next() {
			var m message
			var created string
			if err := mrows.Scan(&m.role, &created); err != nil {
				mrows.Close()
				return nil, err
			}
			if m.at, err = time.Parse(time.RFC3339Nano, created); err == nil {
				msgs = append(msgs, m)
			}
		}
		mrows.Close()
		if err := mrows.Err(); err != nil {
			return nil, err
		}
		out = append(out, segments(msgs)...)
	}
	return out, nil
}

// estimate sets ETA and ETASource: the pipeline board first, else the median of past segments of the same role and model.
// It is best effort: a failure here leaves the ETA empty and does not fail the tree.
func (l *local) estimate(ctx context.Context, db *sql.DB, a *Agent, folder string, lastUser time.Time, files map[string]taskFiles) {
	if dir, ok := taskFolder(folder); ok && a.BoardID != "" {
		f, seen := files[dir]
		if !seen {
			f = readTaskFiles(dir)
			files[dir] = f
		}
		if eta, ok := boardETA(f.plan, f.ledger, a.BoardID, now()); ok {
			a.ETA, a.ETASource = eta, "board"
			return
		}
	}
	if a.Role == "" || a.Model == "" || lastUser.IsZero() {
		return
	}
	h := &l.hist
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.samples == nil || now().Sub(h.at) > historyTTL {
		h.samples, h.at = map[string][]time.Duration{}, now()
	}
	key := a.Role + "|" + a.Model
	s, ok := h.samples[key]
	if !ok {
		var err error
		if s, err = historySamples(ctx, db, a.Role, a.Model); err != nil {
			return
		}
		h.samples[key] = s
	}
	if len(s) >= historyMin {
		a.ETA, a.ETASource = lastUser.Add(median(s)), "history"
	}
}
