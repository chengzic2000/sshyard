package app

import (
	"context"
	"strconv"
	"time"

	"github.com/Licoy/sshyard/internal/layout"
	"github.com/Licoy/sshyard/internal/session"
	"github.com/Licoy/sshyard/internal/vt"
	"github.com/Licoy/sshyard/locales"
	"github.com/egoist/mygo/ui"
)

const (
	// cmdProbeInitial is how long after a command starts before L3 first probes /proc.
	cmdProbeInitial = 1 * time.Second
	// cmdProbeEvery is how often L3 probes /proc while a command runs in background.
	cmdProbeEvery = 2 * time.Second
	// cmdProbeTimeout bounds a single L3 /proc shell-idle probe.
	cmdProbeTimeout = 5 * time.Second
	// cmdProbeTries is how many consecutive L3 probe failures disable L3 for this connect.
	cmdProbeTries = 3
	// cmdProbeIdleMax is how many consecutive idle L3 probes without output or
	// busy state stop tracking running, preventing infinite /proc polling.
	cmdProbeIdleMax = 2
	// cmdQuietWait is how long L4 waits with no terminal output before inspecting the prompt.
	cmdQuietWait = 1500 * time.Millisecond
)

// cmdWatch tracks running commands and background completion for one terminal pane.
type cmdWatch struct {
	initialized bool
	connects    int

	running   bool
	startedAt time.Time
	cmdGen    uint64

	done        bool
	hasExitCode bool
	exitCode    int

	// L1 (OSC 133) last observed counters.
	cmdStartSeq uint64
	cmdDoneSeq  uint64

	// Non-L1 baselines and terminal output tracking.
	userEnters       uint64
	enterGen         uint64
	lastGen          uint64
	lastGenAt        time.Time
	checkedGen       uint64
	basePasteEnable  uint64
	basePasteDisable uint64
	baseCwdReports   uint64
	wasBracketed     bool

	// Previous frame's non-L1 state, so a fast command that produces output,
	// OSC 7 or ?2004l/?2004h before the next UI frame is still observed accurately.
	prevGen          uint64
	prevCwdReports   uint64
	prevBracketed    bool
	prevPasteEnable  uint64
	prevPasteDisable uint64

	// L3 (/proc foreground process group probe) state for the current connect.
	probeGen    uint64 // equals cmdGen while a probe for that command is in flight
	probeAt     time.Time
	probeMiss   int
	probeIdle   int
	procSawBusy bool
	procFailed  bool
}

func (cw *cmdWatch) clearDone() {
	cw.done = false
	cw.hasExitCode = false
	cw.exitCode = 0
}

func (cw *cmdWatch) resetBaseline(connects int, enters uint64, sig vt.PromptSignal, modes vt.Modes, gen uint64, now time.Time) {
	*cw = cmdWatch{
		initialized:      true,
		connects:         connects,
		cmdStartSeq:      sig.CmdStartSeq,
		cmdDoneSeq:       sig.CmdDoneSeq,
		userEnters:       enters,
		enterGen:         gen,
		lastGen:          gen,
		lastGenAt:        now,
		basePasteEnable:  sig.PasteEnable,
		basePasteDisable: sig.PasteDisable,
		baseCwdReports:   sig.CwdReports,
		prevGen:          gen,
		prevCwdReports:   sig.CwdReports,
		prevBracketed:    modes.BracketedPaste,
		prevPasteEnable:  sig.PasteEnable,
		prevPasteDisable: sig.PasteDisable,
	}
}

func (cw *cmdWatch) finish(endAt time.Time, minDur time.Duration, visible, hasExitCode bool, exitCode int) {
	cw.running = false
	cw.probeGen = 0
	cw.probeIdle = 0
	cw.procSawBusy = false
	if !visible && !cw.startedAt.IsZero() && endAt.Sub(cw.startedAt) >= minDur {
		cw.done = true
		cw.hasExitCode = hasExitCode
		cw.exitCode = exitCode
		return
	}
	cw.clearDone()
}

func (cw *cmdWatch) stepOSC133(sig vt.PromptSignal, visible bool, minDur time.Duration, now time.Time) {
	startDelta := sig.CmdStartSeq - cw.cmdStartSeq
	doneDelta := sig.CmdDoneSeq - cw.cmdDoneSeq
	cw.cmdStartSeq = sig.CmdStartSeq
	cw.cmdDoneSeq = sig.CmdDoneSeq

	switch {
	case startDelta == 0 && doneDelta == 0:
		return
	case startDelta > 0 && doneDelta == 0:
		cw.cmdGen++
		cw.running = true
		cw.startedAt = now
		cw.clearDone()
	case startDelta == 0 && doneDelta > 0:
		if cw.running {
			cw.finish(now, minDur, visible, sig.HasExitCode, sig.ExitCode)
		}
	default:
		// Both CmdStartSeq and CmdDoneSeq advanced in the same frame.
		var inFlight uint64
		if cw.running {
			inFlight = 1
		}
		if inFlight+startDelta > doneDelta {
			// Earlier command(s) finished and a newly started command is still running.
			cw.cmdGen++
			cw.running = true
			cw.startedAt = now
			cw.clearDone()
			return
		}
		if !cw.running {
			cw.startedAt = now
		}
		cw.finish(now, minDur, visible, sig.HasExitCode, sig.ExitCode)
	}
}

// clearCmdWatch resets command-completion watcher state on all terminal panes.
func (a *App) clearCmdWatch() {
	for _, cn := range a.conns {
		if cn != nil && cn.kind == layout.Terminal {
			cn.cmd = cmdWatch{}
		}
	}
}

// visibleTabs returns the set of tabs currently visible across all open
// workspace windows when the app is ready and unlocked.
func (a *App) visibleTabs() map[*layout.Tab]bool {
	vis := make(map[*layout.Tab]bool, len(a.wins))
	if !a.ready() || a.lock.locked {
		return vis
	}
	for _, w := range a.wins {
		if w.gone || w.page != pageWorkspace {
			continue
		}
		if t := w.ws.ActiveTab(); t != nil {
			vis[t] = true
		}
	}
	return vis
}

// paneVisible reports whether the pane with ID id is in a currently visible tab.
func (a *App) paneVisible(id int) bool {
	if !a.ready() || a.lock.locked {
		return false
	}
	for _, w := range a.wins {
		if w.gone || w.page != pageWorkspace {
			continue
		}
		t := w.ws.ActiveTab()
		if t == nil {
			continue
		}
		for _, it := range t.Items() {
			if it.ID == id {
				return true
			}
		}
	}
	return false
}

// watchCommands advances command-completion detection for every terminal pane
// on the current frame.
func (a *App) watchCommands(c *ui.Context) {
	if !a.ready() || a.lock.locked {
		return
	}
	now := c.Now()
	if a.cmdNow != nil {
		now = a.cmdNow()
	}
	a.watchCommandsAt(now, c.After)
}

// watchCommandsAt advances command-completion detection using clock now and
// timer callback after (which may be nil in direct logic tests).
func (a *App) watchCommandsAt(now time.Time, after func(time.Duration)) {
	if !a.settings.CommandDoneNotify {
		a.clearCmdWatch()
		return
	}
	minDur := time.Duration(a.settings.CommandDoneMinSeconds) * time.Second
	vis := a.visibleTabs()
	for _, w := range a.wins {
		for _, t := range w.ws.Tabs {
			visible := vis[t]
			for _, it := range t.Items() {
				cn := a.conns[it.ID]
				if cn == nil || cn.kind != layout.Terminal || cn.s == nil || cn.s.Term == nil {
					continue
				}
				wasDone := cn.cmd.done
				a.watchPaneCommand(cn, visible, minDur, now, after)
				if cn.cmd.done != wasDone && w != a.winState {
					a.invalidateWin(w.id)
				}
			}
		}
	}
}

func (a *App) watchPaneCommand(cn *conn, visible bool, minDur time.Duration, now time.Time, after func(time.Duration)) {
	cw := &cn.cmd
	st := cn.s.Status()
	if st.State != session.Connected {
		*cw = cmdWatch{}
		return
	}
	sig := cn.s.Term.PromptSignal()
	modes := cn.s.Term.Modes()
	gen := cn.s.Term.Generation()
	enters := cn.s.UserEnters()

	if !cw.initialized || cw.connects != st.Connects ||
		sig.CmdStartSeq < cw.cmdStartSeq || sig.CmdDoneSeq < cw.cmdDoneSeq {
		cw.resetBaseline(st.Connects, enters, sig, modes, gen, now)
		return
	}

	if visible {
		cw.clearDone()
	}

	defer func() {
		cw.prevGen = gen
		cw.prevCwdReports = sig.CwdReports
		cw.prevBracketed = modes.BracketedPaste
		cw.prevPasteEnable = sig.PasteEnable
		cw.prevPasteDisable = sig.PasteDisable
	}()

	// L1 (OSC 133): exclusively driven by CmdStartSeq and CmdDoneSeq.
	if sig.OSC133Seen {
		cw.userEnters = enters
		cw.probeGen = 0
		cw.stepOSC133(sig, visible, minDur, now)
		return
	}

	// Non-L1 start trigger: user-initiated Enter/newline outside alt-screen / mouse apps.
	if enters > cw.userEnters {
		cw.userEnters = enters
		if !modes.AltScreen && modes.Mouse == vt.MouseOff {
			// Handle same-frame L2A completion: either a running interactive
			// command (e.g. sudo password Enter) exited back to the prompt
			// preserving its original startedAt, or a fast command ran
			// ?2004l -> ?2004h before the next UI frame.
			if sig.PasteSeen && modes.BracketedPaste {
				if cw.running && sig.PasteEnable > cw.basePasteEnable && (cw.wasBracketed || sig.PasteDisable > cw.basePasteDisable) {
					cw.finish(now, minDur, visible, false, 0)
					return
				}
				if !cw.running && cw.prevBracketed && sig.PasteDisable > cw.prevPasteDisable && sig.PasteEnable > cw.prevPasteEnable {
					cw.cmdGen++
					cw.running = true
					cw.startedAt = now
					cw.finish(now, minDur, visible, false, 0)
					return
				}
			}
			// Handle same-frame L2B completion on OSC-7-only shells.
			if !sig.PasteSeen && sig.CwdReports > 0 {
				if cw.running && sig.CwdReports > cw.baseCwdReports {
					cw.finish(now, minDur, visible, false, 0)
					return
				}
				if !cw.running && cw.prevCwdReports > 0 && sig.CwdReports > cw.prevCwdReports {
					cw.cmdGen++
					cw.running = true
					cw.startedAt = now
					cw.finish(now, minDur, visible, false, 0)
					return
				}
			}
			wasBracketed := modes.BracketedPaste ||
				(cw.prevBracketed && sig.PasteDisable > cw.prevPasteDisable) ||
				(cw.running && (cw.wasBracketed || sig.PasteDisable > cw.basePasteDisable))
			cw.cmdGen++
			cw.running = true
			cw.startedAt = now
			cw.enterGen = cw.prevGen
			cw.lastGen = gen
			cw.lastGenAt = now
			cw.checkedGen = 0
			cw.basePasteEnable = sig.PasteEnable
			cw.basePasteDisable = sig.PasteDisable
			cw.baseCwdReports = sig.CwdReports
			cw.wasBracketed = wasBracketed
			cw.probeGen = 0
			cw.probeAt = time.Time{}
			cw.probeIdle = 0
			cw.procSawBusy = false
			cw.clearDone()
		}
	}

	if !cw.running {
		return
	}

	if gen != cw.lastGen {
		cw.lastGen = gen
		cw.lastGenAt = now
	}

	// L2A (Bracketed Paste edge) and L2B (OSC 7 CwdReports).
	if sig.PasteSeen || sig.CwdReports > 0 {
		if !modes.AltScreen {
			if sig.PasteSeen && sig.PasteEnable > cw.basePasteEnable && (cw.wasBracketed || sig.PasteDisable > cw.basePasteDisable) {
				cw.finish(now, minDur, visible, false, 0)
				return
			}
			if sig.CwdReports > 0 && sig.CwdReports > cw.baseCwdReports {
				cw.finish(now, minDur, visible, false, 0)
				return
			}
		}
		return
	}

	// L3 (SSH /proc foreground process group probe).
	if a.canProbeCmd(cn) && !cw.procFailed {
		if visible {
			// Clear running once the shell returns quietly to a prompt while visible,
			// scheduling one wake so switching away via tray/menu later won't false-trigger.
			if !modes.AltScreen && modes.Mouse == vt.MouseOff && gen > cw.enterGen && cw.checkedGen != cw.lastGen {
				if quietWait := cmdQuietWait - now.Sub(cw.lastGenAt); quietWait > 0 {
					if after != nil {
						after(quietWait)
					}
				} else {
					cw.checkedGen = cw.lastGen
					if session.AtPrompt(cn.s.Term) {
						cw.running = false
						cw.procSawBusy = false
						cw.probeIdle = 0
					}
				}
			}
			return
		}
		if modes.AltScreen {
			cw.procSawBusy = true
			return
		}
		if cw.probeGen == cw.cmdGen {
			return
		}
		var wait time.Duration
		if cw.probeAt.IsZero() {
			wait = cmdProbeInitial - now.Sub(cw.startedAt)
		} else {
			wait = cmdProbeEvery - now.Sub(cw.probeAt)
		}
		if wait > 0 {
			if after != nil {
				after(wait)
			}
			return
		}
		a.startCmdProbe(cn, cw.connects, cw.cmdGen, now)
		return
	}

	// L4 (Quiet + Prompt heuristic fallback).
	if modes.AltScreen || modes.Mouse != vt.MouseOff || gen <= cw.enterGen {
		return
	}
	if cw.checkedGen == cw.lastGen {
		return
	}
	quietWait := cmdQuietWait - now.Sub(cw.lastGenAt)
	if quietWait > 0 {
		if after != nil {
			after(quietWait)
		}
		return
	}
	cw.checkedGen = cw.lastGen
	if session.AtPrompt(cn.s.Term) {
		if visible {
			cw.running = false
		} else {
			cw.finish(cw.lastGenAt, minDur, visible, false, 0)
		}
	}
}

func (a *App) canProbeCmd(cn *conn) bool {
	return a.cmdProbe != nil || cn.s.Client() != nil
}

func (a *App) probeCmdIdle(ctx context.Context, cn *conn) (bool, error) {
	if a.cmdProbe != nil {
		return a.cmdProbe(ctx, cn)
	}
	return cn.s.ProbeShellIdle(ctx)
}

func (a *App) cmdProbeDoneAt(launchNow, wallStart time.Time) time.Time {
	if a.cmdNow != nil {
		return a.cmdNow()
	}
	if d := time.Since(wallStart); d > 0 {
		return launchNow.Add(d)
	}
	return launchNow
}

func (a *App) startCmdProbe(cn *conn, connects int, cmdGen uint64, launchNow time.Time) {
	cn.cmd.probeGen = cmdGen
	wallStart := time.Now()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), cmdProbeTimeout)
		idle, err := a.probeCmdIdle(ctx, cn)
		cancel()
		doneAt := a.cmdProbeDoneAt(launchNow, wallStart)
		a.post(func() {
			a.finishCmdProbe(cn, connects, cmdGen, idle, err, doneAt)
		})
	}()
}

func (a *App) finishCmdProbe(cn *conn, connects int, cmdGen uint64, idle bool, err error, doneAt time.Time) {
	if !a.settings.CommandDoneNotify || a.conns[cn.id] != cn || cn.s == nil || cn.s.Term == nil {
		return
	}
	cw := &cn.cmd
	st := cn.s.Status()
	if st.State != session.Connected || st.Connects != connects || cw.connects != connects ||
		!cw.running || cw.cmdGen != cmdGen || cw.probeGen != cmdGen {
		return
	}
	cw.probeGen = 0
	cw.probeAt = doneAt

	sig := cn.s.Term.PromptSignal()
	if sig.OSC133Seen || sig.PasteSeen || sig.CwdReports > 0 {
		return
	}

	visible := a.paneVisible(cn.id)
	if visible {
		cw.clearDone()
		return
	}

	if err != nil {
		cw.probeIdle = 0
		if cw.probeMiss++; cw.probeMiss >= cmdProbeTries {
			cw.procFailed = true
		}
		return
	}
	cw.probeMiss = 0
	if !idle {
		cw.probeIdle = 0
		cw.procSawBusy = true
		return
	}

	minDur := time.Duration(a.settings.CommandDoneMinSeconds) * time.Second
	gen := cn.s.Term.Generation()
	elapsed := doneAt.Sub(cw.startedAt)
	switch {
	case cw.procSawBusy:
		cw.finish(doneAt, minDur, visible, false, 0)
	case gen > cw.enterGen && elapsed >= time.Second:
		cw.finish(doneAt, minDur, visible, false, 0)
	default:
		// Stop after consecutive idle probes with no output/busy signal so a
		// no-output Enter never polls /proc indefinitely.
		if cw.probeIdle++; cw.probeIdle >= cmdProbeIdleMax {
			cw.running = false
			cw.probeIdle = 0
		}
	}
}

// paneCommandDone reports whether terminal pane cn is connected and has an
// unread finished command.
func (a *App) paneCommandDone(cn *conn) bool {
	if !a.settings.CommandDoneNotify || cn == nil || cn.kind != layout.Terminal || cn.s == nil {
		return false
	}
	return cn.cmd.done && cn.s.Status().State == session.Connected
}

// tabCommandDone reports whether any connected terminal pane in tab t has an
// unread finished command.
func (a *App) tabCommandDone(t *layout.Tab) bool {
	if t == nil || !a.settings.CommandDoneNotify {
		return false
	}
	for _, p := range t.Panes() {
		if a.paneCommandDone(a.conns[p.Item.ID]) {
			return true
		}
	}
	return false
}

// paneCommandDoneText formats the command-completion status text for pane cn,
// including a non-zero exit code when known from OSC 133.
func (a *App) paneCommandDoneText(m locales.Messages, cn *conn) string {
	if cn != nil && cn.cmd.hasExitCode && cn.cmd.exitCode != 0 {
		return m.TabCommandDoneExit(strconv.Itoa(cn.cmd.exitCode))
	}
	return m.TabCommandDone()
}
