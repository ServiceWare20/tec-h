// Package control holds tec-h's R2 decisions: Fallback, Guard rules, modes. Pure functions plus the
// small files they read; the own runner and the T3 backend run them (plan R2, "one seam").
//
// The Fallback guards and idempotency key are ported from T3's limitRecoveryCommand
// (pingdotgg/t3code apps/server/src/orchestration-v2/usageLimitRecovery.ts, MIT,
// Copyright (c) T3 Tools Inc.). T3 resumes the same account at the reset; tec-h instead
// continues now on the next Fallback step.
package control

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Step is one Fallback step: an account id ("claude", "claude:work", "codex") and a model.
type Step struct {
	Account string `json:"account"`
	Model   string `json:"model"`
}

// Provider is the provider of an account id: the part before ':'.
func Provider(account string) string { p, _, _ := strings.Cut(account, ":"); return p }

// Chat is what the decision reads about one chat and its latest run.
type Chat struct {
	ID, RunID          string
	Status, ErrorClass string    // T3 "failed" + "usage_limit"; the own runner maps its run end to the same words
	ResetAt            time.Time // already parsed (R3 runs.reset_at, T3 usageLimitResetAt); zero = none
	RunEnd             time.Time // the run's end, else the chat's last update
	Archived, Settled  bool
	Pending            bool // a request (approval, question) waits for the user
	On                 Step // the step the chat runs on now
}

// FallbackDecision is Wait (Move false) or Move to To. Rule says why, for fallback.log and the notices.
type FallbackDecision struct {
	Move    bool
	To      Step
	IdemKey string
	Rule    string
	Notice  string // display-only, never sent to the model (Q7)
}

// Fallback decides whether chat c moves now. copyVersion is the version of the consent text tec-h
// shows now; outside is true when fallback.json changed outside tec-h (W.5). limits maps an account id
// to its known reset; used is fallback.log (any chats).
func Fallback(c Chat, cfg FallbackConfig, copyVersion string, outside bool, limits map[string]time.Time, used []FallbackEntry, now time.Time) FallbackDecision {
	if c.Status != "failed" || c.ErrorClass != "usage_limit" || c.RunID == "" || c.ResetAt.IsZero() ||
		c.Archived || c.Settled || c.Pending {
		return FallbackDecision{Rule: "not_limit"}
	}
	// T3: an already-expired window reported with a fresh failure cannot start a retry loop.
	if !c.ResetAt.After(c.RunEnd) {
		return FallbackDecision{Rule: "expired"}
	}
	// The account is free again, so there is nothing to move away from; this also covers T3's 24 h overdue cap.
	if !c.ResetAt.After(now) {
		return FallbackDecision{Rule: "window_over"}
	}
	if cfg.Consent == nil || cfg.Consent.CopyVersion != copyVersion || outside {
		return FallbackDecision{Rule: "no_consent"}
	}
	key := c.ID + ":" + c.RunID + ":" + strconv.FormatInt(c.ResetAt.UnixMilli(), 10)
	inWindow := map[Step]bool{}
	for _, e := range used {
		if e.Chat != c.ID {
			continue
		}
		if e.IdemKey == key { // any earlier try, also a failed one: never a second send for one limit event
			return FallbackDecision{Rule: "done"}
		}
		if e.ResetAt.After(now) { // Hermes: never bounce back to a step inside its window
			inWindow[e.From], inWindow[e.To] = true, true
		}
	}
	steps := cfg.Steps
	if s, ok := cfg.Chats[c.ID]; ok {
		steps = s
	}
	cur := -1
	for i, s := range steps {
		if s == c.On {
			cur = i
			break
		}
	}
	for i := cur + 1; i < len(steps); i++ {
		s := steps[i]
		if s.Account == c.On.Account || limits[s.Account].After(now) || inWindow[s] || !AllowedModel(Provider(s.Account), s.Model) {
			continue
		}
		loc := now.Location()
		return FallbackDecision{Move: true, To: s, IdemKey: key, Rule: "usage_limit", Notice: fmt.Sprintf(
			"→ Moved to %s · %s at %s\n  %s hit its usage limit at %s; it resets at %s. Step %d of %d in Fallback. Shown to you only.",
			s.Account, s.Model, now.Format("15:04"), c.On.Account, c.RunEnd.In(loc).Format("15:04"),
			c.ResetAt.In(loc).Format("15:04"), i+1, len(steps))}
	}
	return FallbackDecision{Rule: "no_step"}
}

// Current is the step chat runs on: the target of its last successful move, else start.
// A new sub-agent starts on its orchestrator's Current (Q-F3 A); running ones stay where they are.
func Current(chat string, start Step, log []FallbackEntry) Step {
	for i := len(log) - 1; i >= 0; i-- {
		if log[i].Chat == chat && log[i].Result == "moved" {
			return log[i].To
		}
	}
	return start
}

var opusVersion = regexp.MustCompile(`opus-(\d+)[-.](\d+)`) // minor required: "opus-5" could be any 5.x

// AllowedModel: never Fable; the highest Claude model tec-h runs is Opus 5.5 (owner rule 2026-12-09).
func AllowedModel(provider, model string) bool {
	m := strings.ToLower(model)
	if m == "" || strings.Contains(m, "fable") {
		return false
	}
	switch provider {
	case "codex":
		return true
	case "claude":
		// Allowlist: aliases like "default", "best" or "opus" follow the latest model, which can be Fable or above Opus 5.5.
		if strings.Contains(m, "sonnet") || strings.Contains(m, "haiku") {
			return true
		}
		v := opusVersion.FindStringSubmatch(m)
		if v == nil {
			return false
		}
		major, _ := strconv.Atoi(v[1])
		minor, _ := strconv.Atoi(v[2])
		return major < 5 || major == 5 && minor <= 5
	}
	return false
}

// HandoffMax is the most bytes a handoff message holds (Q3).
const HandoffMax = 8000

// Msg is one chat message for the handoff text.
type Msg struct{ Role, Text string }

// Handoff is the first message of a new session on another account when the transcript can't move
// (other provider, or a failed resume): a header, the chat's first user message and the newest turns
// that fit in HandoffMax. Messages are never cut; one that does not fit is left out.
func Handoff(from Step, msgs []Msg) string {
	text, _ := HandoffParts(from, msgs)
	return text
}

// HandoffParts is Handoff's text and the number of messages in it (the "last <n> turns" of the move notice).
func HandoffParts(from Step, msgs []Msg) (text string, turns int) {
	who := from.Account
	if from.Model != "" { // the default model has no name: no trailing slash
		who += "/" + from.Model
	}
	head := "Continued from " + who + " after a usage limit.\n\n"
	block := func(m Msg) string { return m.Role + ": " + m.Text + "\n" }
	size := len(head)
	add := func(b string) bool {
		n := len(b)
		if size > len(head) {
			n++ // the blank line between blocks
		}
		if size+n > HandoffMax {
			return false
		}
		size += n
		return true
	}
	first := -1
	for i, m := range msgs {
		if m.Role == "user" {
			first = i
			break
		}
	}
	var out []string
	if first >= 0 && add(block(msgs[first])) {
		out = append(out, block(msgs[first]))
	}
	var tail []string
	for i := len(msgs) - 1; i > first && add(block(msgs[i])); i-- {
		tail = append(tail, block(msgs[i]))
	}
	for i := len(tail) - 1; i >= 0; i-- {
		out = append(out, tail[i])
	}
	return head + strings.Join(out, "\n"), len(out)
}
