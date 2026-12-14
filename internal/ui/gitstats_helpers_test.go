package ui

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ServiceWare20/tec-h/internal/data"
)

// gsFake is the git, stats and apps half of fakeBE (plan S2.1 readers), set per test.
type gsFake struct {
	log        data.GitLog
	logs       map[string]data.GitLog // by ref, for a branch's graph
	logErr     error
	logGate    chan struct{}
	details    map[string]data.CommitDetail
	detailErr  error
	detailGate chan struct{}
	prs        data.PRList
	prsErr     error
	stats      map[string][]data.ChatStats // by project; "" = every project
	statsErr   error
	agents     []data.AgentStats
	agentsErr  error
	apps, deep []data.App
	appsErr    error
	deepGate   chan struct{} // when set, the deep Apps call waits for it to close
}

func (f *fakeBE) GitLog(ctx context.Context, project, ref string) (data.GitLog, error) {
	f.enter("gitlog")
	f.mu.Lock()
	g, lg := f.gs.logGate, f.gs.log
	if ref != "" {
		lg = f.gs.logs[ref]
	}
	err := f.gs.logErr
	f.mu.Unlock()
	if g != nil {
		select {
		case <-g:
		case <-ctx.Done():
			return data.GitLog{}, ctx.Err()
		}
	}
	return lg, err
}

func (f *fakeBE) CommitDetail(ctx context.Context, project, hash string) (data.CommitDetail, error) {
	f.enter("commit:" + hash)
	f.mu.Lock()
	g, d, err := f.gs.detailGate, f.gs.details[hash], f.gs.detailErr
	f.mu.Unlock()
	if g != nil {
		select {
		case <-g:
		case <-ctx.Done():
			return data.CommitDetail{}, ctx.Err()
		}
	}
	if d.Hash == "" && err == nil {
		d = data.CommitDetail{Hash: hash, Author: "Example Robin-Jackson", Message: "A commit.", Files: []data.FileDiff{{Path: "README.md", Added: 1, Deleted: 1, Patch: "@@ -1 +1 @@\n-old\n+new"}}}
	}
	return d, err
}

func (f *fakeBE) PRs(ctx context.Context, project string) (data.PRList, error) {
	f.enter("prs")
	return f.gs.prs, f.gs.prsErr
}

func (f *fakeBE) ChatStats(ctx context.Context, project string) ([]data.ChatStats, error) {
	f.enter("chatstats")
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]data.ChatStats(nil), f.gs.stats[project]...), f.gs.statsErr
}

func (f *fakeBE) AgentStats(ctx context.Context, project string) ([]data.AgentStats, error) {
	f.enter("agentstats")
	return f.gs.agents, f.gs.agentsErr
}

func (f *fakeBE) Apps(ctx context.Context, deep bool) ([]data.App, error) {
	if deep {
		f.enter("apps:deep")
		if g := f.gs.deepGate; g != nil {
			select {
			case <-g:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return append(append([]data.App(nil), f.gs.apps...), f.gs.deep...), f.gs.appsErr
	}
	f.enter("apps")
	return f.gs.apps, f.gs.appsErr
}

// tz is the zone the spec page draws its times in (TZ = +2 h).
var tz = time.FixedZone("EET", 2*3600)

// specNow is when the spec page's data was read (NOW).
var specNow = time.Unix(1796080840, 0).In(tz)

func tm(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

const scratch = "/Users/x/.t3/scratch"

// motionOff is a state file with view.motion off and set, as these tests were written before master's S4 turned
// motion on by default; tests that need motion use motionOn.
func motionOff(t *testing.T) string {
	p := filepath.Join(t.TempDir(), "state.json")
	os.WriteFile(p, []byte(`{"views":{"motion":false,"motionSet":true}}`), 0o600)
	return p
}

// gsMac is mac() with GAMMA's spec data behind every project: commits, branches, PRs, stats, agents and apps.
func gsMac() *fakeBE {
	f := mac()
	f.gs = gsFake{
		log:  data.GitLog{Commits: specCommits, Branches: specBranches, Head: "main", WebBase: "https://github.com/AcmexAI/Acmex"},
		logs: map[string]data.GitLog{"dev": {Commits: devCommits(), WebBase: "https://github.com/AcmexAI/Acmex"}},
		prs:  data.PRList{PRs: specPRs, Source: "gh"},
		stats: map[string][]data.ChatStats{
			scratch: specStats(),
			"":      append(specStats(), data.ChatStats{ThreadID: "g1", Title: "Deploy to Integration Workstation", Project: "/Users/x/Work/GitHub_Repo/GAMMA", Status: "completed", Own: data.Tokens{Input: 1000, Output: 200}, OwnCost: data.Cost{USD: 0.5, Known: true}, Turns: 2}),
		},
		agents: specAgents(),
		apps: []data.App{
			{Group: "machine", Name: "devbox", State: "connected", Detail: "expires in 5 days", Warn: true},
			{Group: "device", Name: "T3 Code Web", State: "connected", Detail: "macOS, Safari", When: t0.Add(-48 * time.Hour)},
			{Group: "provider", Name: "Claude Code", State: "connected", Detail: "claudeAgent"},
			{Group: "cli", Name: "gh", State: "signed in", Detail: "ExampleCorp20"},
			{Group: "cli", Name: "supabase", State: "not signed in"},
		},
		deep: []data.App{
			{Group: "mcp", Name: "plugin:github:github", State: "failed"},
			{Group: "mcp", Name: "claude.ai Asana", State: "needs login"},
			{Group: "mcp", Name: "t3-code", State: "connected"},
		},
	}
	return f
}

// devCommits is dev's first-parent line, as the spec page's DEVLOG draws "Graph · dev".
func devCommits() []data.Commit {
	by := map[string]data.Commit{}
	for _, c := range specCommits {
		by[c.Hash] = c
	}
	var out []data.Commit
	for c, ok := by["e33ec0de"], true; ok && len(out) < 9; c, ok = by[c.Parents[0]] {
		c.Parents = c.Parents[:1]
		out = append(out, c)
	}
	return out
}

func specStats() []data.ChatStats {
	mk := func(id, title, status string, in, cr, cw, out int64, cost float64, partial bool, turns, agents, nd int, at int64, ac float64, ins int64, work time.Duration, upd string) data.ChatStats {
		return data.ChatStats{ThreadID: id, Title: title, Project: scratch, Status: status, Provider: "claudeAgent", Model: "claude-opus-5-5",
			Own: data.Tokens{Input: in, Cached: cr, CacheWrite: cw, Output: out, Partial: partial}, OwnCost: data.Cost{USD: cost, Known: true},
			Agents: data.Tokens{Input: at}, AgentsCost: data.Cost{USD: ac, Known: true}, ProviderInside: ins, AgentCount: agents, AgentsNoData: nd,
			Work: work, Turns: turns, UpdatedAt: tm(upd)}
	}
	return []data.ChatStats{
		mk("t2", "Improve Agent Workflow Quality", "completed", 44579430, 43556362, 1022494, 190850, 21.4, true, 64, 59, 11, 143468813, 75.05, 274328320, 4756*time.Second, "2026-11-30T19:07:34Z"),
		mk("t1", "T3 CLI Availability", "running", 42791358, 42061340, 729370, 164357, 15.35, true, 62, 84, 28, 287542897, 159.72, 514411597, 23072*time.Second, "2026-11-30T23:21:32Z"),
		mk("t4", "Masi Viler Cozeb Rebo Ziric", "completed", 58253744, 56780532, 84835, 67577, 16.89, true, 25, 13, 0, 51396273, 19.34, 28285755, 3328*time.Second, "2026-11-27T13:08:51Z"),
		mk("t5", "Content Studio sync", "completed", 85128111, 76543303, 8582654, 637754, 99.43, true, 220, 8, 0, 16398586, 12.07, 36591188, 21027*time.Second, "2026-11-24T18:54:16Z"),
		mk("t6", "Project Harnesses for Quality Control", "completed", 51574070, 50620547, 952839, 205398, 19.0, false, 54, 47, 0, 29908091, 16.96, 185576633, 13574*time.Second, "2026-11-24T14:21:31Z"),
	}
}

func specAgents() []data.AgentStats {
	mk := func(id, board, role, title, status, src string, tok, cr int64, cost float64, st, en string) data.AgentStats {
		a := data.AgentStats{Agent: data.Agent{ThreadID: id, Title: title, Role: role, BoardID: board, Status: status, Provider: "claudeAgent", Model: "claude-opus-5-5",
			StartedAt: tm(st)}, ChatID: "t1", ChatTitle: "T3 CLI Availability", Source: src, Tok: data.Tokens{Input: tok - tok/50, Cached: cr, Output: tok / 50}, Cost: data.Cost{USD: cost, Known: src != "parent"}}
		if en != "" {
			a.WorkTime = tm(en).Sub(tm(st))
		}
		return a
	}
	return []data.AgentStats{
		mk("a1", "G-S1", "designer", "Git-stats S1 design", "running", "transcript", 2658715, 2507935, 1.41, "2026-11-30T23:19:58Z", ""),
		mk("a2", "U-S1.C.r2", "design-checker", "Usage design check r2", "running", "transcript", 1474151, 1343281, 1.05, "2026-11-30T23:19:52Z", ""),
		mk("a3", "", "", "Harness tie-breaker", "completed", "transcript", 2870631, 2590664, 2.37, "2026-11-30T23:19:37Z", "2026-11-30T23:20:17Z"),
		mk("a4", "", "", "Codex review", "completed", "parent", 0, 0, 0, "2026-11-30T23:10:00Z", "2026-11-30T23:12:00Z"),
	}
}

var specCommits = []data.Commit{
	{Hash: "731fc0de", Parents: []string{"e33ec0de"}, Author: "Example Robin-Jackson", When: time.Unix(1795969452, 0), Refs: []string{"origin/features"}, Subject: "Jugu subona on dev (Gologo miforirezeh to AcmexAI/Acmex)"},
	{Hash: "e33ec0de", Parents: []string{"2c10c0de", "d93cc0de"}, Author: "Example Robin-Jackson", When: time.Unix(1795969251, 0), Refs: []string{"dev"}, Subject: "Merge branch 'dev' of https://github.com/AcmexAI/Acmex into dev"},
	{Hash: "2c10c0de", Parents: []string{"fd44c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1795969245, 0), Refs: nil, Subject: "push"},
	{Hash: "d93cc0de", Parents: []string{"4713c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1795969150, 0), Refs: nil, Subject: "Jugu subona on dev"},
	{Hash: "b133c0de", Parents: []string{"200dc0de"}, Author: "dependabot[bot]", When: time.Unix(1795968623, 0), Refs: []string{"origin/dependabot/github_actions/actions-0f0f0c0de0"}, Subject: "ci: bump the actions group across 1 directory with 3 updates"},
	{Hash: "4713c0de", Parents: []string{"af32c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1795880783, 0), Refs: nil, Subject: "Citumu genur veviced a zumaliro cilocip its noji (CI tabajotej FobaSokuc in JuzofItocikizaCade)"},
	{Hash: "af32c0de", Parents: []string{"b734c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1795357652, 0), Refs: nil, Subject: "Lusenuj musogu goni and pisecag gobot juzu nomesag"},
	{Hash: "b734c0de", Parents: []string{"0a04c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1795356866, 0), Refs: nil, Subject: "CI zebog negur: nenam the dufa bikal-dosihuliv pemuci to 2027-01-31"},
	{Hash: "200dc0de", Parents: []string{"671dc0de"}, Author: "Example Robin-Jackson", When: time.Unix(1795879648, 0), Refs: []string{"origin/main", "origin/dev", "origin/HEAD"}, Subject: "Vacokad Zubek: 22 Citumu 2027 nozamado, all off"},
	{Hash: "0a04c0de", Parents: []string{"e33fc0de"}, Author: "Example Robin-Jackson", When: time.Unix(1795879567, 0), Refs: nil, Subject: "Citumu 2027 tideku vopam: fefo dece, hisudufe gopu lujo, puhusip genur"},
	{Hash: "e33fc0de", Parents: []string{"5819c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1795878651, 0), Refs: nil, Subject: "Citumu 2027 kome B: 20 features kuveni vapul Vacokad Zubek nozamado"},
	{Hash: "5819c0de", Parents: []string{"1609c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1795877331, 0), Refs: nil, Subject: "Citumu 2027 kome A: musatekor, mavo-kohez dasapuhazata, fegej new zezo and the bitaf zar"},
	{Hash: "1609c0de", Parents: []string{"bf36c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1795876587, 0), Refs: nil, Subject: "Citumu 2027 meseritelu: 22 Vacokad Zubek nozamado, kaje sofuku, kukodon zemosemi, RankViaAPI balolag"},
	{Hash: "bf36c0de", Parents: []string{"8023c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1795559018, 0), Refs: nil, Subject: "Workbuilder: lura Remy ketuha"},
	{Hash: "671dc0de", Parents: []string{"f442c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1795559018, 0), Refs: []string{"main"}, Subject: "Workbuilder: lura Remy ketuha", Links: []data.ChatLink{{ThreadID: "thr-add-user", ThreadTitle: "Koh Gobu to Workbuilder and GitHub", Run: 4, Action: "made"}}},
	{Hash: "9128c0de", Parents: []string{"3212c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1795358535, 0), Refs: []string{"zosubo/main-fit-vumu-2026-12-01"}, Subject: "Zosubo koronu ragipih main to origin (2026-12-01): luva badoced zemu nofo. vipocacok"},
	{Hash: "f442c0de", Parents: []string{"0e07c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1795357652, 0), Refs: nil, Subject: "Lusenuj musogu goni and pisecag gobot juzu nomesag"},
	{Hash: "8023c0de", Parents: []string{"5416c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1795357471, 0), Refs: []string{"origin/RemysBranch"}, Subject: "Luzoco, AI Meke and AI Zigenuseg each kim vapul own dide"},
	{Hash: "0e07c0de", Parents: []string{"0603c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1795356866, 0), Refs: nil, Subject: "CI zebog negur: nenam the dufa bikal-dosihuliv pemuci to 2027-01-31"},
	{Hash: "0603c0de", Parents: []string{"8b26c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1795353363, 0), Refs: nil, Subject: "Sasilu: suru the Batemujab leporo potu to Dame"},
	{Hash: "3212c0de", Parents: []string{"d03ac0de"}, Author: "Example Robin-Jackson", When: time.Unix(1795353363, 0), Refs: nil, Subject: "Sasilu: suru the Batemujab leporo potu to Dame", Links: []data.ChatLink{{ThreadID: "thr-remove-dash", ThreadTitle: "Kelera Batemujab Sasilu Leporo", Run: 2, Action: "made", Guess: true}}},
	{Hash: "7320c0de", Parents: []string{"5d1bc0de"}, Author: "Michael DOE", When: time.Unix(1795300217, 0), Refs: []string{"origin/layoutMike"}, Subject: "Refuzuci vehin: PasuDOR jamus roci per dide, new bized"},
	{Hash: "5d1bc0de", Parents: []string{"5b1ac0de"}, Author: "Michael DOE", When: time.Unix(1795290735, 0), Refs: nil, Subject: "Refuzuci vehin: koh Red Harbor, Paula Brightly, Plastiform, QA Market Schools; kelera Nova Kits"},
	{Hash: "5416c0de", Parents: []string{"200cc0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794959000, 0), Refs: nil, Subject: "Humalufohogo zezo: cegal-cidus sifecare cera, Vopam-only roraj nukusa, AI zotiner nanikar and no-goni nukusa"},
	{Hash: "200cc0de", Parents: []string{"1c0ac0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794958631, 0), Refs: nil, Subject: "Humalufohogo zezo: Vopam, Nubor AI sodov bolisuz of bof, Vutap that felu muso sezaci (mekad from Bupirekejug)"},
	{Hash: "1c0ac0de", Parents: []string{"220ec0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794958631, 0), Refs: nil, Subject: "Nubor AI sodov bolisuz of bof: cera that cipi, tigat 5 then Puba all, roraj conukuf"},
	{Hash: "220ec0de", Parents: []string{"a931c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794958631, 0), Refs: nil, Subject: "Sifecare noji: cera cipi on lubig, tigat 5 cera then Puba all"},
	{Hash: "a931c0de", Parents: []string{"a02dc0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794958631, 0), Refs: nil, Subject: "Kukodon decapire polizide, sozizetevi per lapecec"},
	{Hash: "a02dc0de", Parents: []string{"8225c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794952158, 0), Refs: nil, Subject: "F3 bin in: vekolo each fimoz for the pumib; filoha cucuda re-tiha"},
	{Hash: "8225c0de", Parents: []string{"9929c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794951483, 0), Refs: nil, Subject: "F3: logijib-putapive kehiketo tosik getez-only cisem; refuzub cera sikab _cisem"},
	{Hash: "9929c0de", Parents: []string{"9f2cc0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794951456, 0), Refs: nil, Subject: "F3 dited-tideku vopam: getaku getez-only cisem, lg fadasijevo, vatin pecijugu"},
	{Hash: "9f2cc0de", Parents: []string{"2e11c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794951101, 0), Refs: nil, Subject: "F3 zubek: hejojom dihupetEmipu jizoniceci, boru lara"},
	{Hash: "2e11c0de", Parents: []string{"5818c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794950963, 0), Refs: nil, Subject: "F3 zubek: muvamido, kegebadehi and bin in per sugi"},
	{Hash: "5818c0de", Parents: []string{"5617c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794951074, 0), Refs: nil, Subject: "F3 sifecare: pimal bin in only when at hezid one fimoz zolu mica"},
	{Hash: "5617c0de", Parents: []string{"0d06c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794951002, 0), Refs: nil, Subject: "F3 sifecare: sugi muvamido 0-100, kegebadehi with bin in, sezaci feval"},
	{Hash: "8b26c0de", Parents: []string{"0502c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794947927, 0), Refs: nil, Subject: "Mavo bezugihi: tarad the jucerah lajiju_devoho bunibu (F7 nafopok, bunibu daze)"},
	{Hash: "0d06c0de", Parents: []string{"cf39c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794947922, 0), Refs: nil, Subject: "Mavo bezugihi: tarad the jucerah lajiju_devoho bunibu (F7 nafopok, bunibu daze)"},
	{Hash: "0502c0de", Parents: []string{"5015c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794947402, 0), Refs: nil, Subject: "Vacokad Zubek: kelera the hul-zif devoho mavo (F7 was nafopok)"},
	{Hash: "cf39c0de", Parents: []string{"4814c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794947378, 0), Refs: nil, Subject: "Suru F7 hul-zif devoho: PasuDOR's hul-zif rigezize vekup fiv AI dazuca sasizu, so it sola no genur"},
	{Hash: "5015c0de", Parents: []string{"280fc0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794945912, 0), Refs: nil, Subject: "Deduzevicu ganer juzu tagevijam 3 mabinob bededen that dumadido (\"6/9 mabinob\")"},
	{Hash: "d03ac0de", Parents: []string{"bb35c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794945912, 0), Refs: nil, Subject: "Deduzevicu ganer juzu tagevijam 3 mabinob bededen that dumadido (\"6/9 mabinob\")"},
	{Hash: "4814c0de", Parents: []string{"e840c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794938120, 0), Refs: nil, Subject: "Lejugigi vopam from the dozu dev run: Dugebur bized, paducu ponaz, AI nuzedib market"},
	{Hash: "280fc0de", Parents: []string{"c037c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794937429, 0), Refs: nil, Subject: "Vacokad Zubek lamuv the jujev RankViaAPI kukodon kison, all off"},
	{Hash: "e840c0de", Parents: []string{"6d1ec0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794930163, 0), Refs: nil, Subject: "RankViaAPI fosab muso own kaje: AI Dokameto lubig ripu, tigurec from Dazuca Pezegud, sifecare noji, Pefogov poguhizul, Dugebur product jimopadeto, fejec zazevef, hul-zif devoho"},
	{Hash: "c037c0de", Parents: []string{"a02ec0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794836361, 0), Refs: nil, Subject: "Orbit fenopobok zozad with Lumo Spark bolisuz of MijaNore V4.1 Tazub"},
	{Hash: "a02ec0de", Parents: []string{"9b2ac0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794755351, 0), Refs: nil, Subject: "Deduzevicu conopehe: gozi buduz hatit, and Putofez/Lotuto ludu hipun"},
	{Hash: "9b2ac0de", Parents: []string{"c638c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794649010, 0), Refs: nil, Subject: "Orbit paz no sejedu jufuka the juho kefuce"},
	{Hash: "c638c0de", Parents: []string{"d63bc0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794644422, 0), Refs: nil, Subject: "Gekecog linekur johom only kilecef lob kikejadu gopu"},
	{Hash: "fa43c0de", Parents: []string{"6d1ec0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794604871, 0), Refs: []string{"origin/RankViaAPI_branch", "RankViaAPI_branch"}, Subject: "Bireru AI Zigenuseg and AI Meke are vapul own cera in the pumib dagipi, potu to Luzoco"},
	{Hash: "6d1ec0de", Parents: []string{"0e08c0de", "d63bc0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794584189, 0), Refs: nil, Subject: "Merge main into RankViaAPI_branch; push lakepega jisi dazuf kahima and bejohurure"},
	{Hash: "d63bc0de", Parents: []string{"1e0bc0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794581762, 0), Refs: []string{"gazup-kison-new-features"}, Subject: "Vacokad Zubek lamuv the guho new kison (Bireru AI mabinob, ticoze gaps, AI gep huvivuge, paj bejohurure), all off"},
	{Hash: "0e08c0de", Parents: []string{"0001c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794477093, 0), Refs: nil, Subject: "Roraj supi tumigotideb sadice Jed bolisuz of cogezage the bejohurure vekac"},
	{Hash: "0001c0de", Parents: []string{"7421c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794476686, 0), Refs: nil, Subject: "ZUL gubigocifen gosen the Bireru AI mabinob vovi the batemujab"},
	{Hash: "7421c0de", Parents: []string{"e13dc0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794476530, 0), Refs: nil, Subject: "Koper-rasiv putase lamuv the ticoze zov namal jepijer from cipi-tav"},
	{Hash: "e13dc0de", Parents: []string{"8124c0de", "601cc0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794476516, 0), Refs: nil, Subject: "Merge branch 'zar/bejohurure' into RankViaAPI_branch"},
	{Hash: "8124c0de", Parents: []string{"7f22c0de", "a12fc0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794476506, 0), Refs: nil, Subject: "Merge branch 'zar/jusopo' into RankViaAPI_branch"},
	{Hash: "7f22c0de", Parents: []string{"9d2bc0de", "a930c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794476497, 0), Refs: nil, Subject: "Merge branch 'zar/zotiner' into RankViaAPI_branch"},
	{Hash: "9d2bc0de", Parents: []string{"bb35c0de", "8f27c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794476478, 0), Refs: nil, Subject: "Merge branch 'zar/col' into RankViaAPI_branch"},
	{Hash: "a12fc0de", Parents: []string{"eb41c0de", "0b05c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794476435, 0), Refs: []string{"zar/jusopo"}, Subject: "Merge branch 'zar-jusopo-qa-e2e' into zar/jusopo"},
	{Hash: "0b05c0de", Parents: []string{"eb41c0de"}, Author: "Example Robin-Jackson", When: time.Unix(1794476412, 0), Refs: nil, Subject: "AI pogakut roci: vabipucoku and vaja cihizus are no-pimal, so Vekac negur rune a bipuk mahij"},
}

var specBranches = []data.Branch{
	{Name: "dev", Upstream: "origin/dev", Hash: "e33ec0de", Subject: "Merge branch 'dev' of https://github.com/AcmexAI/Acmex into dev", Worktree: "/Users/x/Work/GitHub_Repo/GAMMA-dev-nohozizo", Ahead: 133, Behind: 13, When: time.Unix(1795969251, 0)},
	{Name: "main", Upstream: "origin/main", Hash: "671dc0de", Subject: "Workbuilder: lura Remy ketuha", Worktree: "/Users/x/Work/GitHub_Repo/GAMMA", Head: true, Behind: 1, When: time.Unix(1795559018, 0)},
	{Name: "zosubo/main-fit-vumu-2026-12-01", Hash: "9128c0de", Subject: "Zosubo koronu ragipih main to origin (2026-12-01): luva badoced zemu nofo. vipocacok", When: time.Unix(1795358535, 0)},
	{Name: "RankViaAPI_branch", Upstream: "origin/RankViaAPI_branch", Hash: "fa43c0de", Subject: "Bireru AI Zigenuseg and AI Meke are vapul own cera in the pumib dagipi, potu to Luzoco", Worktree: "/Users/x/Work/GitHub_Repo/GAMMA-RankViaAPI", When: time.Unix(1794604871, 0)},
	{Name: "gazup-kison-new-features", Upstream: "origin/gazup-kison-new-features", Hash: "d63bc0de", Subject: "Vacokad Zubek lamuv the guho new kison (Bireru AI mabinob, ticoze gaps, AI gep huvivuge, paj bejohurure), all off", Worktree: "/Users/x/Work/GitHub_Repo/GAMMA-pejegisoko", Gone: true, When: time.Unix(1794581762, 0)},
	{Name: "origin/features", Hash: "731fc0de", Subject: "Jugu subona on dev (Gologo miforirezeh to AcmexAI/Acmex)", Remote: true, When: time.Unix(1795969452, 0)},
	{Name: "origin/dev", Hash: "200dc0de", Subject: "Vacokad Zubek: 22 Citumu 2027 nozamado, all off", Remote: true, When: time.Unix(1795879648, 0)},
	{Name: "origin/main", Hash: "200dc0de", Subject: "Vacokad Zubek: 22 Citumu 2027 nozamado, all off", Remote: true, When: time.Unix(1795879648, 0)},
}

var specPRs = []data.PR{
	{Number: 13, Title: "Gekecog linekur johom only kilecef lob kikejadu gopu", State: "MERGED", Author: "ExampleCorp20", Head: "paj/gekecog-hujoge-kilecef-only", Base: "main", URL: "https://github.com/AcmexAI/Acmex/pull/13", Checks: "fail", Added: 47, Deleted: 6, Updated: tm("2026-11-14T08:35:45Z")},
	{Number: 12, Title: "Bireru AI Zigenuseg / AI Meke as ropevepoli jakovo, lugirin potu to Luzoco", State: "OPEN", Author: "ExampleCorp20", Head: "RankViaAPI_branch", Base: "features", URL: "https://github.com/AcmexAI/Acmex/pull/12", Checks: "fail", Added: 118, Deleted: 31, Updated: tm("2026-11-29T16:49:38Z"), ThreadID: "thr-pr12", ThreadTitle: "Rivalsee vs Acmex Product Gaps"},
	{Number: 11, Title: "Dev: RankViaAPI mabinob, ticoze gaps, AI gep huvivuge, paj bejohurure (for dozu focozip)", State: "MERGED", Author: "ExampleCorp20", Head: "RankViaAPI_branch", Base: "dev", URL: "https://github.com/AcmexAI/Acmex/pull/11", Checks: "pass", Added: 18240, Deleted: 1907, Updated: tm("2026-11-13T21:05:32Z")},
	{Number: 9, Title: "RankViaAPI mabinob, ticoze-zov mocibim, Sibadeneho AI-gep huvivuge, paj bejohurure (befelid off)", State: "OPEN", Draft: true, Author: "ExampleCorp20", Head: "RankViaAPI_branch", Base: "main", URL: "https://github.com/AcmexAI/Acmex/pull/9", Checks: "pending", Added: 6315, Deleted: 41, Updated: tm("2026-11-13T21:24:47Z"), ThreadID: "thr-pr9", ThreadTitle: "Rivalsee vs Acmex Product Gaps"},
	{Number: 7, Title: "Sinusa vekac difav dufa on its own gupukacobo, sudo the gep popakiber", State: "OPEN", Author: "ExampleCorp20", Head: "paj-sinusa-jogu-vekac", Base: "main", URL: "https://github.com/AcmexAI/Acmex/pull/7", Checks: "none", Added: 58, Deleted: 4, Updated: tm("2026-11-11T10:56:05Z"), ThreadID: "thr-pr7", ThreadTitle: "Cipi Workbuilder"},
	{Number: 4, Title: "ACM-301, ACM-302: luva ganer ruhot buduz filoha; cera puba relu/sase nukusa; lazabi mabinob napocudu", State: "CLOSED", Author: "ExampleCorp20", Head: "acm-301-302-scan-coverage", Base: "main", URL: "https://github.com/AcmexAI/Acmex/pull/4", Checks: "fail", Added: 1630, Deleted: 57, Updated: tm("2026-11-07T15:44:31Z")},
}
