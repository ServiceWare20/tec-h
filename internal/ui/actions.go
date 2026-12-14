package ui

import (
	"strings"

	"github.com/ServiceWare20/tec-h/internal/keys"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
)

// Action is one of tec-h's own keys. Component keys are not actions: they are reserved (see Reserved).
type Action struct {
	ID, Group, Desc string
	Scopes          []keys.Scope
	Default         []string // Bubble Tea KeyMsg.String() names
	Fixed           bool     // cannot be rebound
	Command         bool     // listed in the palette
}

// sc parses "browse/any, typing/box" into scopes.
func sc(s string) []keys.Scope {
	var out []keys.Scope
	for _, p := range strings.Split(s, ",") {
		m, pn, _ := strings.Cut(strings.TrimSpace(p), "/")
		out = append(out, keys.Scope{Mode: keys.Mode(m), Panel: keys.Panel(pn)})
	}
	return out
}

func ks(s string) []string { return strings.Split(s, " ") }

const (
	gMove, gChat, gAgents, gView, gOpen2, gApp = "Move", "Chat", "Agents", "Machines and view", "Open elsewhere", "App"
	gViews, gGit                               = "Views", "Git"
)

// views3 are the scopes the Git, Stats and Apps views add to the list actions (git-stats 4.6).
const views3 = ", browse/git, browse/stats, browse/apps"

var actions = []Action{
	{"focus.next", gMove, "Next panel", sc("browse/any, typing/box"), ks("tab"), false, true},
	{"focus.prev", gMove, "Previous panel", sc("browse/any, typing/box"), ks("shift+tab"), false, true},
	{"focus.1", gMove, "Machine panel", sc("browse/any"), ks("1"), false, true},
	{"focus.2", gMove, "Projects panel", sc("browse/any"), ks("2"), false, true},
	{"focus.3", gMove, "Chats panel", sc("browse/any"), ks("3"), false, true},
	{"focus.4", gMove, "Transcript", sc("browse/any"), ks("4"), false, true},
	{"focus.5", gMove, "Message box", sc("browse/any"), ks("5"), false, true},
	{"focus.alt.1", gMove, "Machine panel, from anywhere", sc("any/any"), ks("alt+1"), false, false},
	{"focus.alt.2", gMove, "Projects panel, from anywhere", sc("any/any"), ks("alt+2"), false, false},
	{"focus.alt.3", gMove, "Chats panel, from anywhere", sc("any/any"), ks("alt+3"), false, false},
	{"focus.alt.4", gMove, "Transcript, from anywhere", sc("any/any"), ks("alt+4"), false, false},
	{"focus.alt.5", gMove, "Message box, from anywhere", sc("any/any"), ks("alt+5"), false, false},
	{"open", gMove, "Open the selected row", sc("browse/machine, browse/projects, browse/chats, overlay/picker" + views3), ks("enter"), false, true},
	{"back", gMove, "Clear filter, or go back", sc("browse/machine, browse/projects, browse/chats, browse/agents, browse/transcript" + views3), ks("esc"), false, true},
	{"machine.up", gMove, "Machine cursor up", sc("browse/machine"), ks("k up"), false, false},
	{"machine.down", gMove, "Machine cursor down", sc("browse/machine"), ks("j down"), false, false},
	{"transcript.top", gMove, "Transcript top", sc("browse/transcript"), ks("g home"), false, false},
	{"transcript.bottom", gMove, "Transcript bottom", sc("browse/transcript"), ks("G end"), false, false},
	{"box.leave", gMove, "Leave the message box", sc("typing/box, typing/branch"), ks("esc"), false, true},
	{"chat.send", gChat, "Send the message", sc("typing/box"), ks("enter"), false, true},
	{"box.focus", gChat, "Type a message", sc("browse/transcript"), ks("i"), false, true},
	{"marker.next", gChat, "Select the next agent or run marker", sc("browse/transcript"), ks(")"), false, true},
	{"marker.prev", gChat, "Select the previous marker", sc("browse/transcript"), ks("("), false, true},
	{"marker.open", gChat, "Open the selected agent marker's chat", sc("browse/transcript"), ks("enter"), false, true},
	{"chat.new", gChat, "New chat in this project", sc("browse/any"), ks("n"), false, true},
	{"worktree.new", gChat, "New chat in a worktree", sc("browse/any"), ks("B"), false, true},
	{"branch.next", gChat, "Use this branch, then write the message", sc("typing/branch"), ks("enter"), false, false},
	{"model.pick", gChat, "Model for new chats", sc("browse/any"), ks("M"), false, true},
	{"chats.settled", gChat, "Show or hide settled chats", sc("browse/any"), ks("s"), false, true},
	{"order.menu", gChat, "Order and filter this list", sc("browse/chats, browse/agents, browse/stats"), ks("o"), false, true},
	{"picker.column", gChat, "Next picker column or menu group", sc("overlay/picker"), ks("tab"), false, false},
	{"picker.column.prev", gChat, "Previous picker column or menu group", sc("overlay/picker"), ks("shift+tab"), false, false},
	{"picker.favorite", gChat, "Choose a model by its number (1-9)", sc("overlay/picker"), ks("1 2 3 4 5 6 7 8 9"), false, false},
	{"picker.star", gChat, "Add or remove a favorite", sc("overlay/picker"), ks("*"), false, false},
	{"picker.fast", gChat, "Standard or Fast", sc("overlay/picker"), ks("F"), false, false},
	{"picker.ultracode", gChat, "Ultracode on or off", sc("overlay/picker"), ks("U"), false, false},
	{"picker.update", gChat, "Update T3 on this machine", sc("overlay/picker"), ks("T"), false, false},
	{"request.answer", gChat, "Answer the waiting question", sc("browse/any"), ks("R"), false, true},
	{"request.toggle", gChat, "Pick or unpick an option", sc("overlay/picker"), []string{" "}, false, false},
	{"guard.stop", gChat, "Stop a chat's runaway process", sc("browse/chats, browse/agents, browse/transcript"), ks("K"), false, true},
	{"control.fallback", gChat, "Fallback", sc("browse/any"), nil, false, true},
	{"control.rules", gChat, "Confirm rules.json", sc("browse/any"), nil, false, true},
	{"control.modes", gChat, "Modes for this chat", sc("browse/any"), nil, false, true},
	{"run.stop", gChat, "Stop this run", sc("browse/transcript, browse/chats"), ks("x"), false, true},
	// the / menu (DESIGN-slash §2): typing/slash is the box while the menu is open; onKey tries these first then
	{"slash.next", gChat, "Next / command", sc("typing/slash"), ks("down"), false, false},
	{"slash.prev", gChat, "Previous / command", sc("typing/slash"), ks("up"), false, false},
	{"slash.pick", gChat, "Put the / command in the box", sc("typing/slash"), ks("tab enter"), false, false},
	{"slash.close", gChat, "Close the / menu, keep the text", sc("typing/slash"), ks("esc"), false, false},
	{"slash.open", gChat, "Slash commands", sc("browse/any, typing/box"), nil, false, true},
	{"agents.toggle", gAgents, "Show or hide agents", sc("browse/any"), ks("a"), false, true},
	{"agents.expand", gAgents, "Expand agent", sc("browse/agents"), ks("l right"), false, true},
	{"agents.collapse", gAgents, "Collapse agent", sc("browse/agents"), ks("h left"), false, true},
	{"agents.open", gAgents, "Read an agent's thread", sc("browse/agents"), ks("enter"), false, true},
	{"agents.wider", gAgents, "Agent pane or side detail wider", sc("browse/any"), ks(">"), false, true},
	{"agents.narrower", gAgents, "Agent pane or side detail narrower", sc("browse/any"), ks("<"), false, true},
	{"machine.next", gView, "Next machine", sc("browse/any"), ks("m"), false, true},
	{"refresh", gView, "Refresh", sc("browse/any"), ks("r"), false, true},
	{"sidebar.toggle", gView, "Hide or show the sidebar", sc("browse/any"), ks("z"), false, true},
	{"view.live", gView, "Live info on or off", sc("browse/any"), ks("L"), false, true},
	{"view.waiting", gView, "Waiting details on or off", sc("browse/any"), ks("W"), false, true},
	{"view.motion", gView, "Animation on or off", sc("browse/any"), ks("N"), false, true},
	{"view.spinner", gView, "Pick the loading animation", sc("browse/any"), nil, false, true},
	{"view.full", gView, "Show the selected item's full text under its list; closes on move", sc("browse/machine, browse/projects, browse/chats, browse/agents, browse/transcript"), ks("E"), false, true},
	{"usage.open", gView, "Usage of each subscription", sc("browse/machine, browse/projects, browse/chats, browse/agents, browse/transcript"), ks("ctrl+u"), false, true},
	{"view.chats", gViews, "Chats view", sc("browse/any"), ks("!"), false, true},
	{"view.git", gViews, "Git: commits, branches and PRs", sc("browse/any"), ks("@"), false, true},
	{"view.stats", gViews, "Stats: tokens and cost~", sc("browse/any"), ks("#"), false, true},
	{"view.apps", gViews, "Apps: what is connected", sc("browse/any"), ks("$"), false, true},
	{"view.kit", gViews, "Kit: what is loaded, Context saver, History", sc("browse/any"), ks("%"), false, true},
	{"view.next", gViews, "Next view", sc("browse/any"), ks("]"), false, true},
	{"view.prev", gViews, "Previous view", sc("browse/any"), ks("["), false, true},
	{"view.bar", gViews, "Pin or unpin the tab bar", sc("browse/any"), ks("T"), false, true},
	{"subview.next", gViews, "Next sub-view", sc("browse/git, browse/stats, browse/kit"), ks("}"), false, true},
	{"subview.prev", gViews, "Previous sub-view", sc("browse/git, browse/stats, browse/kit"), ks("{"), false, true},
	{"kit.fallback", gViews, "Fallback settings, from Kit", sc("browse/kit"), ks("f"), false, false},
	{"kit.modes", gViews, "Mode picker, from Kit", sc("browse/kit"), ks("m"), false, false},
	{"kit.account", gViews, "Next account in Kit", sc("browse/kit"), ks("a"), false, false},
	{"detail.side", gViews, "Side detail on or off", sc("browse/git, browse/stats, browse/apps"), ks("e"), false, true},
	{"stats.rows", gViews, "Token column on or off", sc("browse/any"), ks("S"), false, true},
	{"stats.agents", gViews, "Sub-agents on or off", sc("browse/stats"), ks("A"), false, true},
	{"git.chat", gGit, "Open the chat that made it", sc("browse/git"), ks("c"), false, true},
	{"git.copy", gGit, "Copy the full commit hash", sc("browse/git"), ks("y"), false, true},
	{"worktree.remove", gGit, "Remove the selected branch's worktree", sc("browse/git"), ks("D"), false, false},
	{"ghostty.split", gOpen2, "Open chat in a right split", sc("browse/any"), ks("v"), false, true},
	{"ghostty.tab", gOpen2, "Open chat in a new tab", sc("browse/any"), ks("t"), false, true},
	{"ghostty.down", gOpen2, "Open chat in a split below", sc("browse/any"), ks("V"), false, true},
	{"ghostty.place", gOpen2, "Choose where to open the chat", sc("browse/any"), ks("P"), false, true},
	{"web.open", gOpen2, "Open in the web app", sc("browse/any, overlay/picker"), ks("w"), false, true},
	{"palette", gApp, "Open or close commands", sc("any/any"), ks("ctrl+p"), false, true},
	{"palette.run", gApp, "Run the selected command", sc("typing/palette"), ks("enter"), false, true},
	{"palette.up", gApp, "Command cursor up", sc("typing/palette"), ks("up"), false, false},
	{"palette.down", gApp, "Command cursor down", sc("typing/palette"), ks("down"), false, false},
	{"help", gApp, "Keys and help", sc("browse/any, overlay/any"), ks("?"), false, true},
	{"overlay.close", gApp, "Clear filter, or close", sc("overlay/picker, overlay/help, typing/palette"), ks("esc"), false, true},
	{"quit", gApp, "Quit", sc("browse/machine, browse/projects, browse/chats" + views3), ks("q"), false, true},
	{"quit.force", gApp, "Quit now", sc("any/any"), ks("ctrl+c"), true, true},
	{"keys.edit", gApp, "Change the selected key", sc("overlay/help"), ks("enter"), false, true},
	{"keys.reset", gApp, "Put back the default key", sc("overlay/help"), ks("backspace"), false, true},
}

// Actions returns the action table in help order.
func Actions() []Action { return append([]Action(nil), actions...) }

// Specs is the one converter from actions to the keys package's input.
func Specs(a []Action) []keys.Spec {
	out := make([]keys.Spec, len(a))
	for i, x := range a {
		out[i] = keys.Spec{ID: x.ID, Scopes: x.Scopes, Default: x.Default, Fixed: x.Fixed}
	}
	return out
}

// ComponentKeyMaps are the component KeyMaps with tec-h's edits. Every removal is Unbind (keys = nil), never SetEnabled(false):
// list.updateKeybindings only toggles Enabled, and Enabled() stays false while keys are nil.
type ComponentKeyMaps struct {
	List     list.KeyMap // projects, chats and the picker, with Quit, ForceQuit, help and ClearFilter removed
	Agents   list.KeyMap
	Palette  list.KeyMap
	Input    textinput.KeyMap
	Viewport viewport.KeyMap
	Textarea textarea.KeyMap
}

func baseList() list.KeyMap {
	k := list.DefaultKeyMap()
	k.Quit.Unbind()
	k.ForceQuit.Unbind()
	k.ShowFullHelp.Unbind()
	k.CloseFullHelp.Unbind()
	return k
}

func componentKeyMaps() ComponentKeyMaps {
	c := ComponentKeyMaps{}
	c.List = baseList()
	c.List.ClearFilter.Unbind()
	c.Agents = baseList()
	c.Agents.ClearFilter.Unbind() // esc is back, which clears a kept filter first
	c.Agents.PrevPage = key.NewBinding(key.WithKeys("pgup", "b", "u"))
	c.Agents.NextPage = key.NewBinding(key.WithKeys("pgdown", "f", "d"))
	c.Palette = baseList()
	c.Palette.AcceptWhileFiltering.Unbind()
	c.Palette.CancelWhileFiltering.Unbind()
	c.Input = textinput.DefaultKeyMap
	c.Input.AcceptSuggestion.Unbind()
	c.Input.NextSuggestion.Unbind()
	c.Input.PrevSuggestion.Unbind()
	c.Viewport = viewport.DefaultKeyMap()
	c.Viewport.HalfPageUp = key.NewBinding(key.WithKeys("u")) // ctrl+u is usage.open in the transcript
	c.Textarea = textarea.DefaultKeyMap
	c.Textarea.LinePrevious = key.NewBinding(key.WithKeys("up"))
	c.Textarea.InsertNewline = key.NewBinding(key.WithKeys("ctrl+j", "alt+enter"))
	return c
}

// reservedDef is a reserved binding with its help group and text.
type reservedDef struct {
	keys.Reserved
	Group, Desc string
}

func reservedDefs() []reservedDef {
	c := componentKeyMaps()
	var out []reservedDef
	add := func(name, group, desc string, b key.Binding, scopes string) {
		if len(b.Keys()) == 0 {
			return
		}
		out = append(out, reservedDef{keys.Reserved{Name: name, Scopes: sc(scopes), Keys: b.Keys()}, group, desc})
	}
	l := c.List
	const lists = "browse/projects, browse/chats, overlay/picker" + views3
	add("list.CursorUp", "Lists", "Up", l.CursorUp, lists)
	add("list.CursorDown", "Lists", "Down", l.CursorDown, lists)
	add("list.PrevPage", "Lists", "Previous page", l.PrevPage, lists)
	add("list.NextPage", "Lists", "Next page", l.NextPage, lists)
	add("list.GoToStart", "Lists", "Go to start", l.GoToStart, lists)
	add("list.GoToEnd", "Lists", "Go to end", l.GoToEnd, lists)
	add("list.Filter", "Lists", "Filter", l.Filter, "browse/projects, browse/chats, browse/agents, overlay/picker"+views3)
	a := c.Agents
	add("list.CursorUp", "Lists", "Up", a.CursorUp, "browse/agents")
	add("list.CursorDown", "Lists", "Down", a.CursorDown, "browse/agents")
	add("list.PrevPage", "Lists", "Previous page", a.PrevPage, "browse/agents")
	add("list.NextPage", "Lists", "Next page", a.NextPage, "browse/agents")
	add("list.GoToStart", "Lists", "Go to start", a.GoToStart, "browse/agents")
	add("list.GoToEnd", "Lists", "Go to end", a.GoToEnd, "browse/agents")
	add("list.CancelWhileFiltering", "Lists", "Clear the filter", l.CancelWhileFiltering, "typing/filter")
	add("list.AcceptWhileFiltering", "Lists", "Keep the filter", l.AcceptWhileFiltering, "typing/filter")
	v := c.Viewport
	const vp = "browse/transcript, overlay/help, browse/git" // browse/git: the Diff
	add("viewport.PageDown", "Scroll", "Page down", v.PageDown, vp)
	add("viewport.PageUp", "Scroll", "Page up", v.PageUp, vp)
	add("viewport.HalfPageUp", "Scroll", "Half page up", v.HalfPageUp, vp)
	add("viewport.HalfPageDown", "Scroll", "Half page down", v.HalfPageDown, vp)
	add("viewport.Up", "Scroll", "Up", v.Up, vp)
	add("viewport.Down", "Scroll", "Down", v.Down, vp)
	add("viewport.Left", "Scroll", "Scroll left", v.Left, vp)
	add("viewport.Right", "Scroll", "Scroll right", v.Right, vp)
	i := c.Input
	const in = "typing/filter, typing/palette, typing/branch"
	add("textinput.CharacterForward", "Editing", "Character forward", i.CharacterForward, in)
	add("textinput.CharacterBackward", "Editing", "Character back", i.CharacterBackward, in)
	add("textinput.WordForward", "Editing", "Word forward", i.WordForward, in)
	add("textinput.WordBackward", "Editing", "Word back", i.WordBackward, in)
	add("textinput.DeleteWordBackward", "Editing", "Delete word back", i.DeleteWordBackward, in)
	add("textinput.DeleteWordForward", "Editing", "Delete word forward", i.DeleteWordForward, in)
	add("textinput.DeleteAfterCursor", "Editing", "Delete after cursor", i.DeleteAfterCursor, in)
	add("textinput.DeleteBeforeCursor", "Editing", "Delete before cursor", i.DeleteBeforeCursor, in)
	add("textinput.DeleteCharacterBackward", "Editing", "Delete character back", i.DeleteCharacterBackward, in)
	add("textinput.DeleteCharacterForward", "Editing", "Delete character", i.DeleteCharacterForward, in)
	add("textinput.LineStart", "Editing", "Line start", i.LineStart, in)
	add("textinput.LineEnd", "Editing", "Line end", i.LineEnd, in)
	add("textinput.Paste", "Editing", "Paste", i.Paste, in)
	t := c.Textarea
	const ta = "typing/box"
	add("textarea.CharacterForward", "Editing", "Character forward", t.CharacterForward, ta)
	add("textarea.CharacterBackward", "Editing", "Character back", t.CharacterBackward, ta)
	add("textarea.WordForward", "Editing", "Word forward", t.WordForward, ta)
	add("textarea.WordBackward", "Editing", "Word back", t.WordBackward, ta)
	add("textarea.LineNext", "Editing", "Next line", t.LineNext, ta)
	add("textarea.LinePrevious", "Editing", "Previous line", t.LinePrevious, ta)
	add("textarea.DeleteWordBackward", "Editing", "Delete word back", t.DeleteWordBackward, ta)
	add("textarea.DeleteWordForward", "Editing", "Delete word forward", t.DeleteWordForward, ta)
	add("textarea.DeleteAfterCursor", "Editing", "Delete after cursor", t.DeleteAfterCursor, ta)
	add("textarea.DeleteBeforeCursor", "Editing", "Delete before cursor", t.DeleteBeforeCursor, ta)
	add("textarea.InsertNewline", "Editing", "New line", t.InsertNewline, ta)
	add("textarea.DeleteCharacterBackward", "Editing", "Delete character back", t.DeleteCharacterBackward, ta)
	add("textarea.DeleteCharacterForward", "Editing", "Delete character", t.DeleteCharacterForward, ta)
	add("textarea.LineStart", "Editing", "Line start", t.LineStart, ta)
	add("textarea.LineEnd", "Editing", "Line end", t.LineEnd, ta)
	add("textarea.Paste", "Editing", "Paste", t.Paste, ta)
	add("textarea.InputBegin", "Editing", "Start of message", t.InputBegin, ta)
	add("textarea.InputEnd", "Editing", "End of message", t.InputEnd, ta)
	add("textarea.CapitalizeWordForward", "Editing", "Capitalize word", t.CapitalizeWordForward, ta)
	add("textarea.LowercaseWordForward", "Editing", "Lowercase word", t.LowercaseWordForward, ta)
	add("textarea.UppercaseWordForward", "Editing", "Uppercase word", t.UppercaseWordForward, ta)
	add("textarea.TransposeCharacterBackward", "Editing", "Swap characters", t.TransposeCharacterBackward, ta)
	return out
}

// Reserved returns one entry per bound binding of each static component KeyMap.
func Reserved() []keys.Reserved {
	defs := reservedDefs()
	out := make([]keys.Reserved, len(defs))
	for i, d := range defs {
		out[i] = d.Reserved
	}
	return out
}

// keyLabel shows a Bubble Tea key name the way help does: " " is "space".
func keyLabel(k string) string {
	if k == " " {
		return "space"
	}
	return k
}

func keyLabels(ks []string) []string {
	out := make([]string, len(ks))
	for i, k := range ks {
		out[i] = keyLabel(k)
	}
	return out
}

// scopesWhere names scopes by their panel for help (DESIGN.md 7.4): browsing, overlays, anywhere, and "lists" for machine, projects and chats together.
func scopesWhere(ss []keys.Scope) string {
	var w []string
	has := map[string]bool{}
	for _, s := range ss {
		if s.String() == "any/any" {
			return "anywhere"
		}
		name := string(s.Panel)
		switch s.String() {
		case "browse/any":
			name = "browsing"
		case "overlay/any":
			name = "overlays"
		}
		has[name] = true
		w = append(w, name)
	}
	if has["machine"] && has["projects"] && has["chats"] {
		out := []string{"lists"}
		for _, n := range w {
			if n != "machine" && n != "projects" && n != "chats" {
				out = append(out, n)
			}
		}
		w = out
	}
	return strings.Join(w, ", ")
}
