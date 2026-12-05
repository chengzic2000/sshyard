package app

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Licoy/sshyard/internal/ai/llm"
	"github.com/Licoy/sshyard/internal/ai/policy"
	"github.com/Licoy/sshyard/internal/cmdline"
	"github.com/Licoy/sshyard/internal/session"
	"github.com/Licoy/sshyard/internal/settings"
	"github.com/Licoy/sshyard/internal/vt"
	"github.com/egoist/mygo/ui"
)

const (
	commandHistoryLimit = 5
	commandTextLimit    = 4096
	commandEraseTimeout = 2 * time.Second
	commandEraseSettle  = 120 * time.Millisecond
	commandProbeTimeout = 3 * time.Second
)

type commandMatch struct {
	line string
	host string // empty for the current host
}

type commandMatches struct {
	items       []commandMatch
	shell       bool
	loading     bool
	unavailable bool
}

func (h *commandMatches) add(input, host string, sources ...[]string) {
	if strings.TrimSpace(input) == "" {
		return
	}
	for _, source := range sources {
		for _, line := range source {
			line = strings.TrimRight(line, " ")
			if !strings.HasPrefix(line, input) || !cmdline.Typeable(line) {
				continue
			}
			kind := historyInputKind(line)
			if kind == historyDescription {
				continue
			}
			if line == input {
				h.shell = h.shell || kind == historyShellCommand
				continue
			}
			if len(h.items) == commandHistoryLimit {
				return
			}
			if !slices.ContainsFunc(h.items, func(item commandMatch) bool { return item.line == line }) {
				h.items = append(h.items, commandMatch{line, host})
				h.shell = h.shell || kind == historyShellCommand
			}
		}
	}
}

type historyInput int

const (
	historyAmbiguous historyInput = iota
	historyDescription
	historyShellCommand
)

// History files preserve rejected input as well as commands. Shell grammar
// alone cannot distinguish a sentence from an executable and its arguments.
func historyInputKind(line string) historyInput {
	head, args, _ := strings.Cut(strings.TrimSpace(line), " ")
	pathHead := strings.TrimLeft(head, "'\"")
	if strings.HasPrefix(pathHead, "./") || strings.HasPrefix(pathHead, "../") ||
		strings.HasPrefix(pathHead, "/") || strings.HasPrefix(pathHead, "~/") ||
		strings.HasPrefix(strings.TrimSpace(args), "-") {
		return historyShellCommand
	}
	switch head {
	case "alias", "awk", "bash", "cat", "cd", "chmod", "chown", "cp", "curl", "cut",
		"docker", "echo", "env", "exec", "exit", "export", "find", "fish", "git", "grep", "head",
		"history", "ip", "journalctl", "kill", "kubectl", "ls", "make", "man", "mkdir", "mv",
		"node", "ping", "printf", "ps", "pwd", "python", "python3", "rm", "sed", "sh", "ssh",
		"sudo", "systemctl", "tail", "tar", "test", "tmux", "top", "touch", "uname", "wc", "zsh":
		return historyShellCommand
	}
	if head == "which" && len(strings.Fields(args)) == 1 {
		return historyShellCommand
	}
	switch strings.ToLower(head) {
	case "how", "what", "which", "where", "when", "why", "who", "please", "can", "could", "would":
		if args != "" {
			return historyDescription
		}
	}
	if strings.ContainsFunc(head, func(r rune) bool {
		return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
	}) {
		return historyDescription
	}
	return historyAmbiguous
}

func (s *termSuggest) showsHistory() bool {
	return s.mode == settings.CompletionAuto && s.settled() && s.atEnd &&
		s.dismissed != s.input && len(s.history.items) != 0 && s.command == nil
}

func (v *termView) acceptCommandHistory(line string) {
	s := &v.suggest
	s.refresh(v.target.Terminal())
	if !s.showsHistory() || v.fanout != nil {
		return
	}
	for _, item := range s.history.items {
		if item.line == line {
			v.typeText(line[len(s.input):])
			return
		}
	}
}

func (v *termView) commandSuggestKey(key ui.Key) bool {
	s := &v.suggest
	if key == ui.KeyEscape && s.command != nil {
		s.dismissCommand()
		return true
	}
	if key != ui.KeyEscape && key != ui.KeyTab && key != ui.KeyUp && key != ui.KeyDown && key != ui.KeyEnter {
		return false
	}
	s.refresh(v.target.Terminal())
	if !s.showsHistory() {
		return false
	}
	n := len(s.history.items)
	switch key {
	case ui.KeyEscape:
		s.dismissed, s.historySel, s.ghost = s.input, 0, ""
	case ui.KeyUp:
		s.historySel--
		if s.historySel < 1 {
			s.historySel = n
		}
	case ui.KeyDown:
		s.historySel = s.historySel%n + 1
	case ui.KeyTab:
		v.acceptCommandHistory(s.history.items[min(max(1, s.historySel), n)-1].line)
	case ui.KeyEnter:
		if s.historySel == 0 {
			return false
		}
		v.acceptCommandHistory(s.history.items[min(s.historySel, n)-1].line)
	}
	return true
}

type generatedCommand struct {
	Summary string `json:"summary"`
	Command string `json:"command"`
}

var (
	errCommandReply     = errors.New("invalid generated command")
	errCommandSensitive = errors.New("sensitive command description")
)

func readGeneratedCommand(msg llm.Message) (generatedCommand, error) {
	var result generatedCommand
	if len(msg.ToolCalls) > 0 || len(msg.Content) > 3*commandTextLimit || !utf8.ValidString(msg.Content) ||
		json.Unmarshal([]byte(msg.Content), &result) != nil {
		return generatedCommand{}, errCommandReply
	}
	if !validGeneratedLine(result.Command) || !validGeneratedLine(result.Summary) || len(result.Summary) > 256 {
		return generatedCommand{}, errCommandReply
	}
	return result, nil
}

func validGeneratedLine(line string) bool {
	return len(line) <= commandTextLimit && strings.TrimSpace(line) != "" && cmdline.Typeable(line) &&
		!strings.ContainsFunc(line, func(r rune) bool {
			return unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r)
		})
}

// A suggestion belongs to one echoed line on one connection. The pointer
// also identifies the request, even if the user types the same line again.
type commandSuggestion struct {
	input         string
	connects      int
	enters        uint64
	waiting       bool
	cancel        context.CancelFunc
	result        generatedCommand
	risk          policy.Risk
	err           error
	clearBy       time.Time
	emptySince    time.Time
	emptyGen      uint64
	eraseShell    string
	probeCancel   context.CancelFunc
	replaceFailed bool
}

func (s *termSuggest) cancelCommandSuggestion() {
	if r := s.command; r != nil {
		if r.cancel != nil {
			r.cancel()
		}
		if r.probeCancel != nil {
			r.probeCancel()
		}
		s.command = nil
	}
}

func (s *termSuggest) dismissCommand() {
	if s.command != nil {
		s.dismissed = s.command.input
		s.cancelCommandSuggestion()
	}
}

// sameCommandPrompt checks the prompt captured before typing. OSC 133
// lets us reject a new prompt or a started command even if it looks the same.
func (s *termSuggest) sameCommandPrompt(t *vt.Terminal) bool {
	sig := t.PromptSignal()
	before := s.promptSignal
	if sig.OSC133Seen {
		return before.AtPrompt && sig.AtPrompt && sig.PromptSeq == before.PromptSeq &&
			sig.CmdStartSeq == before.CmdStartSeq && sig.CmdDoneSeq == before.CmdDoneSeq
	}
	return t.Modes().BracketedPaste && cmdline.LooksLikePrompt(s.prompt) &&
		sig.CwdReports == before.CwdReports
}

func (s *termSuggest) offersCommand(t *vt.Terminal) bool {
	return s.settled() && s.atEnd && s.snap.CursorVisible && s.input != s.dismissed &&
		!strings.HasPrefix(s.input, " ") && validGeneratedLine(s.input) && s.sameCommandPrompt(t) &&
		!s.history.shell && !s.history.loading &&
		!s.list.shows() && (!s.list.open || s.list.state != listReading)
}

func (a *App) commandTarget(w *winState, cn *conn) bool {
	if a.appLocked() || w == nil || w != a.focusWin || w.page != pageWorkspace ||
		a.conns[cn.id] != cn || a.settings.TerminalCompletion == settings.CompletionOff {
		return false
	}
	tab := w.ws.ActiveTab()
	return tab != nil && tab.Focused().ID == cn.id && a.canSuggest(cn) &&
		cn.tv.offset == 0 && cn.tv.preedit == ""
}

func (a *App) cancelInactiveCommandSuggestions() {
	for _, cn := range a.conns {
		if cn.tv == nil || cn.tv.suggest.command == nil {
			continue
		}
		r := cn.tv.suggest.command
		if !a.commandTarget(a.focusWin, cn) || cn.s.Status().Connects != r.connects {
			cn.tv.suggest.cancelCommandSuggestion()
		}
	}
}

func (a *App) currentCommand(w *winState, cn *conn, r *commandSuggestion) bool {
	if !a.sameCommandTarget(w, cn, r) {
		return false
	}
	s := &cn.tv.suggest
	s.refresh(cn.s.Term)
	return s.input == r.input && s.offersCommand(cn.s.Term)
}

func (a *App) sameCommandTarget(w *winState, cn *conn, r *commandSuggestion) bool {
	s := &cn.tv.suggest
	return s.command == r && a.commandTarget(w, cn) &&
		cn.s.Status().Connects == r.connects && cn.s.Enters() == r.enters
}

func commandRequest(input, language, shell string) llm.Request {
	system := "Convert the user's description to one shell command. Return only a JSON object with two string fields, summary and command. " +
		"Write a brief summary in the language of the request or the UI locale (" + language + "). " +
		"The command must be a single line, without Markdown, control characters, or a trailing newline. " +
		"If you cannot make a suitable suggestion, return an empty command."
	if shell != "" {
		system += " Target shell: " + shell + "."
	}
	return llm.Request{Messages: []llm.Message{
		{Role: "system", Content: system},
		{Role: "user", Content: input},
	}, MaxTokens: 512}
}

func (a *App) beginCommandSuggestion(w *winState, cn *conn, language string) {
	if !a.commandTarget(w, cn) {
		return
	}
	s, t := &cn.tv.suggest, cn.s.Term
	s.refresh(t)
	if !s.offersCommand(t) || s.command != nil && (s.command.waiting || s.command.cancel != nil) {
		return
	}
	r := &commandSuggestion{input: s.input, connects: cn.s.Status().Connects, enters: cn.s.Enters()}
	s.command = r
	if policy.Redact(r.input) != r.input {
		r.err = errCommandSensitive
		return
	}
	providerID := a.defaultProvider()
	if providerID == "" {
		r.err = errAIProvider
		return
	}
	needsUnlock := !a.unlocked()
	if needsUnlock && a.unlock.busy {
		s.cancelCommandSuggestion()
		return
	}
	r.waiting = true
	a.withSecrets(func() {
		r.waiting = false
		if !a.currentCommand(w, cn, r) {
			if s.command == r {
				s.cancelCommandSuggestion()
			}
			return
		}
		if needsUnlock {
			w.focusReq = cn.id
			a.focusWindow(w)
		}
		client, err := a.providerClient(a.providerByID(providerID))
		if err != nil {
			r.err = err
			return
		}
		req := commandRequest(r.input, language, a.commandShell(cn))
		ctx, cancel := context.WithTimeout(context.Background(), client.Timeout)
		r.cancel = cancel
		go func() {
			defer cancel()
			msg, err := client.Stream(ctx, req, nil)
			var result generatedCommand
			if err == nil {
				result, err = readGeneratedCommand(msg)
			}
			a.post(func() {
				if a.currentCommand(w, cn, r) {
					r.cancel, r.result, r.err = nil, result, err
					if err == nil {
						r.risk = policy.NewEngine().Classify(policy.Action{
							Where: policy.Remote, Tool: "run_command", Command: result.Command,
						}, policy.Scope{}).Risk
					}
				} else if s.command == r {
					s.cancelCommandSuggestion()
				}
			})
		}()
	})
}

func (a *App) commandShell(cn *conn) string {
	if isLocal(cn.host.ID) {
		switch shell := filepath.Base(a.shell(cn.host.ID).Path); shell {
		case "bash", "zsh", "fish", "pwsh", "pwsh.exe", "powershell.exe", "cmd.exe":
			return shell
		}
	}
	return ""
}

// A supported line editor can erase with Ctrl+U, but may have customized
// bindings. Wait for an empty echo at the same prompt before inserting a
// bracketed paste. Without OSC 133, shell identifies the local or probed editor.
func (s *termSuggest) canReplaceCommand(t *vt.Terminal, shell string) bool {
	m := t.Modes()
	if !s.sameCommandPrompt(t) || !m.BracketedPaste || m.AltScreen || m.Mouse != vt.MouseOff {
		return false
	}
	return t.PromptSignal().OSC133Seen || shell == "bash" || shell == "zsh" || shell == "fish"
}

func (s *termSuggest) replaceableCommandLine(t *vt.Terminal) bool {
	m := t.Modes()
	_, after, ok := s.snap.CursorText()
	return ok && s.snap.CursorVisible && s.settled() && s.sameCommandPrompt(t) &&
		m.BracketedPaste && !m.AltScreen && m.Mouse == vt.MouseOff && after == ""
}

func (a *App) replaceCommand(w *winState, cn *conn, r *commandSuggestion, now time.Time) {
	if !a.sameCommandTarget(w, cn, r) || r.probeCancel != nil || !r.clearBy.IsZero() {
		return
	}
	v, t := cn.tv, cn.s.Term
	s := &v.suggest
	s.refresh(t)
	if !s.replacementDraft(r, t) {
		r.replaceFailed = true
		return
	}
	shell := a.commandShell(cn)
	if s.canReplaceCommand(t, shell) {
		v.eraseCommandInput(r, now, shell)
		return
	}
	if isLocal(cn.host.ID) {
		r.replaceFailed = true
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandProbeTimeout)
	r.probeCancel = cancel
	go func(sess *session.Session) {
		defer cancel()
		shell, err := sess.ProbeShellEditor(ctx)
		a.post(func() {
			if !a.sameCommandTarget(w, cn, r) {
				return
			}
			r.probeCancel = nil
			s.refresh(t)
			if err != nil || v.focusSeen < 0 || !v.eraseCommandInput(r, time.Now(), shell) {
				r.replaceFailed = true
			}
		})
	}(cn.s)
}

func (s *termSuggest) replacementDraft(r *commandSuggestion, t *vt.Terminal) bool {
	return s.replaceableCommandLine(t) && (s.input == r.input ||
		r.replaceFailed && strings.HasPrefix(r.input, s.input))
}

func (v *termView) eraseCommandInput(r *commandSuggestion, now time.Time, shell string) bool {
	s, t := &v.suggest, v.target.Terminal()
	if s.command != r || !s.replacementDraft(r, t) || !s.canReplaceCommand(t, shell) || !validGeneratedLine(r.result.Command) {
		r.replaceFailed = true
		return false
	}
	r.clearBy, r.eraseShell, r.replaceFailed = now.Add(commandEraseTimeout), shell, false
	r.emptySince = time.Time{}
	if s.input == "" {
		return true
	}
	s.sentGen = t.Generation()
	if v.send([]byte{0x15}) != nil {
		r.clearBy, r.replaceFailed = time.Time{}, true
		return false
	}
	return true
}

func (v *termView) insertAfterErase(r *commandSuggestion, now time.Time, shell string) bool {
	s, t := &v.suggest, v.target.Terminal()
	if s.command != r || r.clearBy.IsZero() {
		return false
	}
	if !now.Before(r.clearBy) || !s.canReplaceCommand(t, shell) || !validGeneratedLine(r.result.Command) {
		r.clearBy, r.replaceFailed = time.Time{}, true
		return false
	}
	gen := t.Generation()
	t.SnapshotInto(&s.snap, 0)
	before, after, ok := s.snap.CursorText()
	if !ok || !s.snap.CursorVisible || before != s.prompt || after != "" ||
		!s.canReplaceCommand(t, shell) || t.Generation() != gen {
		r.emptySince = time.Time{}
		return false
	}
	// A Bash binding may erase the display and redraw the old input in
	// a later packet. Require a quiet interval at the empty prompt.
	if r.emptySince.IsZero() || r.emptyGen != gen {
		r.emptySince, r.emptyGen = now, gen
		return false
	}
	if now.Sub(r.emptySince) < commandEraseSettle {
		return false
	}
	command := r.result.Command
	if v.send(pasteBytes(command, s.snap.Modes)) != nil {
		s.line, s.known, s.sentGen = "", true, gen
		r.clearBy, r.replaceFailed = time.Time{}, true
		return false
	}
	s.line, s.known, s.sentGen = command, true, gen
	s.dismissed = command
	s.cancelCommandSuggestion()
	return true
}
