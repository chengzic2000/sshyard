package app

import (
	"errors"
	"maps"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/Licoy/sshyard/internal/icons"
	"github.com/Licoy/sshyard/internal/keymap"
	"github.com/Licoy/sshyard/internal/layout"
	"github.com/Licoy/sshyard/locales"
	"github.com/egoist/mygo/ui"
)

// The actions a shortcut runs, by the ID the settings keep their
// shortcut under (settings.Shortcuts).
const (
	actQuickConnect   = "quickConnect"
	actCommandPalette = "commandPalette"
	actNewTab         = "newTab"
	actNewWindow      = "newWindow"
	actClosePane      = "closePane"
	actSplitRight     = "splitRight"
	actSplitDown      = "splitDown"
	actOpenFiles      = "openFiles"
	actFind           = "find"
	actTermCopy       = "terminalCopy"
	actTermPaste      = "terminalPaste"
	actTermSuggest    = "terminalAcceptSuggestion"
	actClearScreen    = "clearScreen"
	actReconnect      = "reconnect"
	actOpenAI         = "openAI"
	actStopAI         = "stopAI"
	actStopAllAI      = "stopAllAI"
	actSaveFile       = "saveFile"
	actZoomIn         = "zoomIn"
	actZoomOut        = "zoomOut"
	actZoomReset      = "zoomReset"
	actFilesZoomIn    = "filesZoomIn"
	actFilesZoomOut   = "filesZoomOut"
	actFilesZoomReset = "filesZoomReset"
	actSendBreak      = "sendBreak"
	actBroadcast      = "broadcast"
	actSessionLogs    = "sessionLogs"
	actHistory        = "commandHistory"
	// actTab is the prefix of the actions that show the tab of their
	// number, 1 to tabJumps; the last shows the last tab.
	actTab          = "selectTab"
	actCompletePath = "completePath"
	actLock         = "lockApp"
	actToggleHidden = "toggleHiddenFiles"
	actSidebar      = "toggleSidebar"
)

// tabJumps is how many tabs have a shortcut of their own: the first
// eight by their number, and the last, by the ninth.
const tabJumps = 9

// tabActions are the actions showing a tab by its number.
func tabActions() []action {
	out := make([]action, 0, tabJumps)
	for n := 1; n <= tabJumps; n++ {
		label := func(m locales.Messages) string { return m.GoToTab(strconv.Itoa(n)) }
		if n == tabJumps {
			label = locales.Messages.GoToLastTab
		}
		out = append(out, action{actTab + strconv.Itoa(n), label, icons.OpenInTab, keymap.Combo{Mods: appMods, Key: ui.Key0 + ui.Key(n)}, scopeMain})
	}
	return out
}

// tabOfNumber is the place among count tabs of the one the shortcut of
// number n shows: the n-th, the last for tabJumps; -1 for none.
func tabOfNumber(n, count int) int {
	switch {
	case n < 1 || n > tabJumps || count == 0:
		return -1
	case n == tabJumps:
		return count - 1
	case n > count:
		return -1
	}
	return n - 1
}

// tabNumber is the number of the tab action id shows, 0 for another.
func tabNumber(id string) int {
	s, ok := strings.CutPrefix(id, actTab)
	if !ok {
		return 0
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > tabJumps {
		return 0
	}
	return n
}

// selectTabNumber shows the tab of number n (tabOfNumber), if there is one.
func (a *App) selectTabNumber(n int) {
	i := tabOfNumber(n, len(a.ws.Tabs))
	if i < 0 {
		return
	}
	a.ws.Active = i
	a.page = pageWorkspace
	a.focusReq = a.ws.Tabs[i].Focused().ID
}

// actionScope is where an action's shortcut acts.
type actionScope uint8

const (
	scopeMain     actionScope = iota
	scopeEditor               // editor window, where Ctrl alone is free
	scopeTerminal             // terminal pane itself, leaving text inputs' editing shortcuts alone
)

// termClipboardMods are the default modifiers for copying and pasting in
// a terminal on goos: ⌘ on macOS, Ctrl on Windows and Ctrl+Shift elsewhere.
func termClipboardMods(goos string) ui.Modifiers {
	switch goos {
	case "darwin":
		return ui.Super
	case "windows":
		return ui.Ctrl
	}
	return ui.Ctrl | ui.Shift
}

// Super+Right also sends End in EncodeKey on systems that deliver it.
var suggestionDefaults = [...]keymap.Combo{
	{Key: ui.KeyRight}, {Key: ui.KeyEnd}, {Mods: ui.Super, Key: ui.KeyRight},
}

// action is an action with a shortcut: what it is called, its icon in the
// command palette, and the shortcut it has until one is recorded.
type action struct {
	id    string
	label func(locales.Messages) string
	icon  *icons.Icon
	def   keymap.Combo
	scope actionScope
}

// actions are the actions with a shortcut, in the order the settings
// list them.
var actions = append([]action{
	{actCommandPalette, locales.Messages.CommandPalette, icons.Command, keymap.Combo{Mods: aiMods, Key: ui.KeyP}, scopeMain},
	{actQuickConnect, locales.Messages.QuickConnect, icons.Quick, keymap.Combo{Mods: appMods, Key: ui.KeyK}, scopeMain},
	{actNewTab, locales.Messages.NewTab, icons.Add, keymap.Combo{Mods: appMods, Key: ui.KeyT}, scopeMain},
	{actNewWindow, locales.Messages.NewWindow, icons.NewWindow, keymap.Combo{Mods: appMods, Key: ui.KeyN}, scopeMain},
	{actClosePane, locales.Messages.ClosePane, icons.Close, keymap.Combo{Mods: appMods, Key: ui.KeyW}, scopeMain},
	{actSplitRight, locales.Messages.SplitRight, icons.SplitRight, keymap.Combo{Mods: appMods, Key: ui.KeyD}, scopeMain},
	{actSplitDown, locales.Messages.SplitDown, icons.SplitDown, keymap.Combo{Mods: appMods, Key: ui.KeyE}, scopeMain},
	{actOpenFiles, locales.Messages.OpenFilesSplit, icons.Folder, keymap.Combo{Mods: appMods, Key: ui.KeyO}, scopeMain},
	{actFind, locales.Messages.Find, icons.Search, keymap.Combo{Mods: appMods, Key: ui.KeyF}, scopeMain},
	{actTermCopy, locales.Messages.ShortcutTerminalCopy, icons.Copy, keymap.Combo{Mods: termClipboardMods(runtime.GOOS), Key: ui.KeyC}, scopeTerminal},
	{actTermPaste, locales.Messages.ShortcutTerminalPaste, icons.Paste, keymap.Combo{Mods: termClipboardMods(runtime.GOOS), Key: ui.KeyV}, scopeTerminal},
	{actTermSuggest, locales.Messages.ShortcutAcceptSuggestion, icons.Completion, suggestionDefaults[0], scopeTerminal},
	{actClearScreen, locales.Messages.ClearScreen, icons.Clear, keymap.Combo{Mods: clearMods, Key: ui.KeyK}, scopeMain},
	{actReconnect, locales.Messages.Reconnect, icons.Reconnect, keymap.Combo{Mods: appMods, Key: ui.KeyR}, scopeMain},
	{actOpenAI, locales.Messages.OpenAIRight, icons.Robot, keymap.Combo{Mods: aiMods, Key: ui.KeyA}, scopeMain},
	{actStopAI, locales.Messages.ShortcutStopAI, icons.Stop, keymap.Combo{Mods: stopMods, Key: ui.KeyPeriod}, scopeMain},
	{actStopAllAI, locales.Messages.StopAllAI, icons.Stop, keymap.Combo{Mods: stopAllMods, Key: ui.KeyPeriod}, scopeMain},
	{actSaveFile, locales.Messages.ShortcutSaveFile, icons.Save, keymap.Combo{Mods: saveMods, Key: ui.KeyS}, scopeEditor},
	{actZoomIn, locales.Messages.ZoomIn, icons.ZoomIn, keymap.Combo{Mods: appMods, Key: ui.KeyEqual}, scopeMain},
	{actZoomOut, locales.Messages.ZoomOut, icons.ZoomOut, keymap.Combo{Mods: appMods, Key: ui.KeyMinus}, scopeMain},
	{actZoomReset, locales.Messages.ZoomReset, icons.Reset, keymap.Combo{Mods: appMods, Key: ui.Key0}, scopeMain},
	{actFilesZoomIn, locales.Messages.FilesZoomIn, icons.ZoomIn, keymap.Combo{Mods: filesZoomMods, Key: ui.KeyEqual}, scopeMain},
	{actFilesZoomOut, locales.Messages.FilesZoomOut, icons.ZoomOut, keymap.Combo{Mods: filesZoomMods, Key: ui.KeyMinus}, scopeMain},
	{actFilesZoomReset, locales.Messages.FilesZoomReset, icons.Reset, keymap.Combo{Mods: filesZoomMods, Key: ui.Key0}, scopeMain},
	{actSidebar, locales.Messages.ToggleSidebar, icons.HideSidebar, keymap.Combo{Mods: aiMods, Key: ui.KeyS}, scopeMain},
	{actSendBreak, locales.Messages.SendBreak, icons.SendBreak, keymap.Combo{Mods: appMods, Key: ui.KeyB}, scopeMain},
	{actBroadcast, locales.Messages.Broadcast, icons.Broadcast, keymap.Combo{Mods: aiMods, Key: ui.KeyM}, scopeMain},
	{actSessionLogs, locales.Messages.SessionLogs, icons.FileText, keymap.Combo{Mods: aiMods, Key: ui.KeyL}, scopeMain},
	{actHistory, locales.Messages.CommandHistory, icons.History, keymap.Combo{Mods: aiMods, Key: ui.KeyH}, scopeMain},
	{actCompletePath, locales.Messages.CompletePath, icons.PathList, keymap.Combo{Mods: appMods, Key: ui.KeyJ}, scopeMain},
	{actLock, locales.Messages.AppLockAction, icons.Lock, keymap.Combo{Mods: appMods, Key: ui.KeyY}, scopeMain},
	// Beside the ⌘⇧. of Finder, which stops every AI turn here.
	{actToggleHidden, locales.Messages.ShowHiddenFiles, icons.ShowHidden, keymap.Combo{Mods: aiMods, Key: ui.KeyComma}, scopeMain},
}, tabActions()...)

// actionOf is the action with id.
func actionOf(id string) (action, bool) {
	i := slices.IndexFunc(actions, func(ac action) bool { return ac.id == id })
	if i < 0 {
		return action{}, false
	}
	return actions[i], true
}

// shortcutOf is the shortcut of action id with the shortcuts recorded in
// custom: its own, unless it has none or one it may not have.
func shortcutOf(custom map[string]string, id string) keymap.Combo {
	k, _ := shortcutFor(runtime.GOOS, custom, id)
	return k
}

// keyOf is the shortcut of action id.
func (a *App) keyOf(id string) keymap.Combo { return shortcutOf(a.settings.Shortcuts, id) }

// bound is menu entry e with the shortcut of action id beside it.
func (a *App) bound(id string, e menuEntry) menuEntry {
	k := a.keyOf(id)
	e.Mods, e.Key = k.Mods, k.Key
	return e
}

// shortcutFor returns the effective shortcut and whether it overrides the
// default. Recording just → replaces the entire set of suggestion keys.
func shortcutFor(goos string, custom map[string]string, id string) (keymap.Combo, bool) {
	ac, _ := actionOf(id)
	k, changed := ac.binding(goos, custom)
	if id == actTermSuggest && changed {
		if clipboard, _ := clipboardAction(goos, custom, k); clipboard != "" {
			return ac.def, false
		}
	}
	return k, changed
}

func (ac action) binding(goos string, custom map[string]string) (keymap.Combo, bool) {
	def := ac.def
	if ac.id == actTermCopy || ac.id == actTermPaste {
		def.Mods = termClipboardMods(goos)
	}
	if s, ok := custom[ac.id]; ok {
		if k, ok := keymap.Parse(s); ok && shortcutRule(goos, ac, k) == ruleOK {
			return k, k != def || ac.id == actTermSuggest
		}
	}
	return def, false
}

// clipboardAction resolves explicit bindings before aliases, both for
// terminal input and when checking a suggestion shortcut for conflicts.
// The second result reports an alias (Ctrl+Insert needs a selection).
func clipboardAction(goos string, custom map[string]string, k keymap.Combo) (string, bool) {
	copyAction, _ := actionOf(actTermCopy)
	pasteAction, _ := actionOf(actTermPaste)
	copyKey, copyCustom := copyAction.binding(goos, custom)
	pasteKey, pasteCustom := pasteAction.binding(goos, custom)
	switch k {
	case copyKey:
		return actTermCopy, false
	case pasteKey:
		return actTermPaste, false
	case keymap.Combo{Key: ui.KeyInsert, Mods: ui.Ctrl}:
		return actTermCopy, true
	case keymap.Combo{Key: ui.KeyInsert, Mods: ui.Shift}:
		return actTermPaste, true
	}
	if goos == "windows" && k.Mods == ui.Ctrl|ui.Shift {
		if k.Key == ui.KeyC && !copyCustom {
			return actTermCopy, true
		}
		if k.Key == ui.KeyV && !pasteCustom {
			return actTermPaste, true
		}
	}
	return "", false
}

// isAppShortcut reports a key the terminal leaves to the app, with the
// shortcuts recorded in custom: the main window's actions. Saving is the
// editor's, so Ctrl+S still reaches the shell. Terminal shortcuts are
// taken by the terminal itself.
func isAppShortcut(custom map[string]string, k ui.Key, mods ui.Modifiers) bool {
	for _, ac := range actions {
		if ac.scope == scopeMain && shortcutOf(custom, ac.id) == (keymap.Combo{Mods: mods, Key: k}) {
			return true
		}
	}
	return false
}

// rule is whether a shortcut may be an action's, or why not.
type rule int

const (
	ruleOK       rule = iota
	ruleKey           // the key is not one a shortcut may use
	ruleMods          // without the modifiers the window's shortcuts need
	ruleReserved      // the system's, or editing text's
)

// shortcutMods are the modifiers a shortcut of the main window must hold
// on goos, so the keys without them reach the shell, and those of the
// editor's.
func shortcutMods(goos string, editor bool) ui.Modifiers {
	switch {
	case goos == "darwin":
		return ui.Super
	case editor:
		return ui.Ctrl
	}
	return ui.Ctrl | ui.Shift
}

// altDigit reports a shortcut of a tab action that may go without the
// window's modifiers: Alt (⌥ on macOS) and a digit alone, as other
// terminals switch tabs. Recording it gives the shell's Alt and that digit
// (readline's digit argument, the ⌥ character on macOS) to the app.
func altDigit(ac action, k keymap.Combo) bool {
	return tabNumber(ac.id) > 0 && k.Mods == ui.Alt && k.Key >= ui.Key0 && k.Key <= ui.Key9
}

// termShortcutModsOK reports whether k has modifiers a terminal clipboard
// shortcut may use: Ctrl, Alt or Super, or Shift+Insert.
func termShortcutModsOK(k keymap.Combo) bool {
	return k.Mods&(ui.Ctrl|ui.Alt|ui.Super) != 0 || k.Mods == ui.Shift && k.Key == ui.KeyInsert
}

// reserved are the shortcuts no action of scope may take on goos: editing
// text (Select All, Copy, Paste, Cut, Undo, Redo), the system's and the
// menu bar's (Close Window); for the editor, also closing its tab. Terminal
// copy and paste are actions of their own, so they may take ⌘C/⌘V on macOS
// and Ctrl+Shift+C/V elsewhere, with conflicts checked among actions.
func reserved(goos string, scope actionScope) []keymap.Combo {
	k := func(m ui.Modifiers, key ui.Key) keymap.Combo { return keymap.Combo{Mods: m, Key: key} }
	if goos == "darwin" {
		out := []keymap.Combo{k(ui.Super, ui.KeyA), k(ui.Super, ui.KeyX),
			k(ui.Super, ui.KeyZ), k(ui.Super|ui.Shift, ui.KeyZ), k(ui.Super, ui.KeyQ), k(ui.Super, ui.KeyH),
			k(ui.Super, ui.KeyM), k(ui.Super, ui.KeyBackquote), k(ui.Super|ui.Shift, ui.KeyW)}
		if scope != scopeTerminal {
			out = append(out, k(ui.Super, ui.KeyC), k(ui.Super, ui.KeyV))
		}
		if scope == scopeEditor {
			out = append(out, k(ui.Super, ui.KeyW))
		}
		return out
	}
	cs := ui.Ctrl | ui.Shift
	out := []keymap.Combo{k(cs, ui.KeyZ), k(cs, ui.KeyI)}
	if scope == scopeEditor {
		out = append(out, k(ui.Ctrl, ui.KeyA), k(ui.Ctrl, ui.KeyC), k(ui.Ctrl, ui.KeyV), k(ui.Ctrl, ui.KeyX),
			k(ui.Ctrl, ui.KeyZ), k(ui.Ctrl, ui.KeyY), k(ui.Ctrl, ui.KeyW))
	}
	return out
}

// Only suggestion acceptance can use these keys. Other actions must
// leave them to focus traversal and text navigation.
func suggestionOnly(k ui.Key) bool {
	return k == ui.KeyRight || k == ui.KeyEnd || k == ui.KeyTab
}

func suggestionRule(goos string, k keymap.Combo) rule {
	switch {
	case k.Mods == 0 && (suggestionOnly(k.Key) || k.Key >= ui.KeyF1 && k.Key <= ui.KeyF12):
		return ruleOK
	case k.Mods&(ui.Ctrl|ui.Alt|ui.Super) == 0:
		return ruleMods
	case k == (keymap.Combo{Key: ui.KeyC, Mods: ui.Ctrl}), slices.Contains(reserved(goos, scopeMain), k):
		return ruleReserved
	}
	return ruleOK
}

// shortcutRule says whether k may be the shortcut of ac on goos. Its own
// default always may.
func shortcutRule(goos string, ac action, k keymap.Combo) rule {
	if !keymap.Bindable(k.Key) {
		return ruleKey
	}
	if ac.id == actTermSuggest {
		return suggestionRule(goos, k)
	}
	if suggestionOnly(k.Key) {
		return ruleKey
	}
	if ac.scope == scopeTerminal {
		if !termShortcutModsOK(k) {
			return ruleMods
		}
		if slices.Contains(reserved(goos, ac.scope), k) {
			return ruleReserved
		}
		return ruleOK
	}
	switch {
	case k == ac.def:
		return ruleOK
	case altDigit(ac, k):
		return ruleOK
	case k.Mods&shortcutMods(goos, ac.scope == scopeEditor) != shortcutMods(goos, ac.scope == scopeEditor):
		return ruleMods
	case slices.Contains(reserved(goos, ac.scope), k):
		return ruleReserved
	}
	return ruleOK
}

// shortcutProblem is why k cannot be the shortcut of action id, or "".
func (a *App) shortcutProblem(m locales.Messages, id string, k keymap.Combo) string {
	ac, _ := actionOf(id)
	r := shortcutRule(runtime.GOOS, ac, k)
	if id == actTermSuggest {
		if clipboard, _ := clipboardAction(runtime.GOOS, a.settings.Shortcuts, k); clipboard != "" {
			other, _ := actionOf(clipboard)
			return m.ShortcutTaken(shortcutText(runtime.GOOS, k.Mods, k.Key), other.label(m))
		}
		if r == ruleKey || r == ruleMods {
			return m.ShortcutSuggestionKeys(shortcutText(runtime.GOOS, ui.Super, 0))
		}
	}
	switch r {
	case ruleKey:
		return m.ShortcutKeyInvalid()
	case ruleMods:
		if ac.scope == scopeTerminal {
			return m.ShortcutTerminalNeedsMods()
		}
		mods := shortcutText(runtime.GOOS, shortcutMods(runtime.GOOS, ac.scope == scopeEditor), 0)
		if tabNumber(id) > 0 {
			return m.ShortcutNeedsModsOrAlt(mods, shortcutText(runtime.GOOS, ui.Alt, 0))
		}
		return m.ShortcutNeedsMods(mods)
	case ruleReserved:
		return m.ShortcutReserved(shortcutText(runtime.GOOS, k.Mods, k.Key))
	}
	for _, other := range actions {
		if other.id != id && a.keyOf(other.id) == k {
			return m.ShortcutTaken(shortcutText(runtime.GOOS, k.Mods, k.Key), other.label(m))
		}
	}
	// Restoring a Windows clipboard default also reclaims its shifted key.
	if k == ac.def && (id == actTermCopy || id == actTermPaste) {
		suggestion := a.keyOf(actTermSuggest)
		if clipboard, _ := clipboardAction(runtime.GOOS, nil, suggestion); clipboard == id {
			return m.ShortcutTaken(shortcutText(runtime.GOOS, suggestion.Mods, suggestion.Key), m.ShortcutAcceptSuggestion())
		}
	}
	return ""
}

// setShortcut records k for id. An empty combo restores all defaults.
func (a *App) setShortcut(m locales.Messages, id string, k keymap.Combo) error {
	ac, _ := actionOf(id)
	reset := k.Key == ui.KeyUnknown
	target := k
	if reset {
		target = ac.def
	}
	if problem := a.shortcutProblem(m, id, target); problem != "" {
		return errors.New(problem)
	}
	s := a.settings
	s.Shortcuts = maps.Clone(s.Shortcuts)
	if reset || id != actTermSuggest && k == ac.def {
		delete(s.Shortcuts, id)
	} else {
		if s.Shortcuts == nil {
			s.Shortcuts = map[string]string{}
		}
		s.Shortcuts[id] = k.String()
	}
	return a.ApplySettings(s)
}

// shortcuts runs the main window's actions by their shortcuts. None
// takes a key while one is being recorded.
func (a *App) shortcuts(c *ui.Context) {
	if a.recording != "" {
		if a.page == pageSettings && a.prefNow() == prefShortcuts {
			return
		}
		a.recording, a.recordErr = "", ""
	}
	for _, ac := range actions {
		if ac.scope != scopeMain {
			continue
		}
		if k := a.keyOf(ac.id); c.Shortcut(k.Mods, k.Key) {
			a.runAction(ac.id)
		}
	}
}

// altTabKey runs the tab action recorded as Alt (⌥ on macOS) and the
// digit of ev, a key down the terminal got, and reports whether there was
// one. The terminal takes such a key as it comes rather than leave it to
// the window's shortcuts: Windows looks for a menu of an Alt and a
// character no one took, and sounds its alert for none.
func (a *App) altTabKey(ev ui.InputEvent) bool {
	if ev.Kind != ui.InputKeyDown || ev.Mods != ui.Alt {
		return false
	}
	for _, ac := range actions {
		if k := a.keyOf(ac.id); altDigit(ac, k) && k.Key == ev.Key {
			a.runAction(ac.id)
			return true
		}
	}
	return false
}

// runAction runs the main window's action id, by its shortcut or from
// the command palette.
func (a *App) runAction(id string) {
	switch id {
	case actLock:
		// With no lock set up, it shows where one is.
		if !a.lock.cfg.Enabled() {
			a.openSettings(prefSecurity)
			return
		}
		a.LockApp()
	case actCommandPalette:
		a.openPalette()
	case actQuickConnect:
		a.OpenQuickConnect()
	case actFind:
		if a.page == pageSettings {
			a.prefSearch.focus = true
		} else if cn := a.focused(); a.page == pageWorkspace && cn != nil && cn.kind == layout.Terminal {
			a.finding = true
		}
	case actClearScreen:
		if cn := a.focused(); a.page == pageWorkspace && cn != nil && cn.tv != nil {
			cn.tv.clearScreen()
		}
	case actReconnect:
		if a.page == pageWorkspace {
			a.reconnectPane(a.focused())
		}
	case actNewTab:
		if cn := a.focused(); cn != nil {
			a.Connect(cn.host.ID, openAt{})
		} else if id := a.selectedHost(); id != "" {
			a.Connect(id, openAt{})
		}
	case actNewWindow:
		a.NewWindow()
	case actClosePane:
		if a.page == pageWorkspace {
			a.CloseFocused()
		}
	case actSplitRight:
		a.SplitFocused(layout.Right)
	case actSplitDown:
		a.SplitFocused(layout.Bottom)
	case actOpenFiles:
		a.ToggleFiles()
	case actOpenAI:
		if a.page == pageWorkspace {
			a.ToggleAI()
		}
	case actStopAI:
		a.stopShortcut()
	case actStopAllAI:
		a.StopAllAI()
	case actZoomIn:
		a.stepZoom(1)
	case actZoomOut:
		a.stepZoom(-1)
	case actZoomReset:
		a.stepZoom(0)
	case actFilesZoomIn:
		a.stepFilesZoom(1)
	case actFilesZoomOut:
		a.stepFilesZoom(-1)
	case actFilesZoomReset:
		a.stepFilesZoom(0)
	case actSendBreak:
		if cn := a.focused(); a.page == pageWorkspace && cn != nil {
			a.sendBreak(cn)
		}
	case actBroadcast:
		a.ToggleTool(layout.Broadcast)
	case actSessionLogs:
		a.ToggleTool(layout.Logs)
	case actHistory:
		a.ToggleTool(layout.History)
	case actCompletePath:
		a.askPathList()
	case actToggleHidden:
		a.toggleHiddenHere()
	case actSidebar:
		// Only the main window has the sidebar, and the settings always
		// show theirs: elsewhere it would change what cannot be seen.
		if a.winState == a.main && a.page != pageSettings {
			a.setSidebarHidden(!a.settings.SidebarHidden)
		}
	default:
		if n := tabNumber(id); n > 0 {
			a.selectTabNumber(n)
		}
	}
}
