package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Licoy/sshyard/internal/ai/acp"
	"github.com/Licoy/sshyard/internal/ai/acp/detect"
	"github.com/Licoy/sshyard/internal/ai/agent"
	"github.com/Licoy/sshyard/internal/ai/policy"
	"github.com/Licoy/sshyard/internal/ai/remote"
	"github.com/Licoy/sshyard/internal/session"
	"github.com/Licoy/sshyard/internal/settings"
)

// acpRuntime owns only this pane's process, SFTP subsystem and pool reference
// Start and Close run off the UI thread; protocol callbacks never read UI state
// The ACP library binds all agent requests to the active Prompt context
type acpRuntime struct {
	mu      sync.Mutex
	session *acp.Session
	cwd     string
	cancel  context.CancelFunc
	ready   chan struct{}
	once    sync.Once
	files   *remote.Files
	runner  *remote.Runner
	release func()
	done    func()
	// gone publishes the cleanup result after the process and its remote
	// resources have been closed.
	gone     chan struct{}
	closeErr error
	draft    *acpDraft // UI thread only, until the prompt is ready to submit

	// UI thread only. Other panes can change the agent's defaults.
	config   settings.ACPConfig
	changing bool
}

type acpFailure struct {
	stage string
	cause error
}

func (e *acpFailure) Error() string { return "acp-" + e.stage }
func (e *acpFailure) Unwrap() error { return e.cause }

func (r *acpRuntime) follow() string { r.mu.Lock(); defer r.mu.Unlock(); return r.cwd }
func (r *acpRuntime) close() {
	r.mu.Lock()
	if r.cancel != nil {
		r.cancel()
	}
	r.mu.Unlock()
	r.once.Do(func() {
		go func() {
			defer r.done()
			defer close(r.gone)
			<-r.ready
			release := func() {
				if r.release != nil {
					r.release()
				}
			}
			cleaned := make(chan error, 1)
			go func() {
				var cleanup error
				if r.session != nil {
					cleanup = r.session.Close()
				}
				if r.files != nil {
					// The SFTP writer can already be closed when its SSH
					// channel closes, in which case its Close returns EOF.
					if err := r.files.Close(); err != io.EOF {
						cleanup = errors.Join(cleanup, err)
					}
				}
				cleaned <- cleanup
			}()
			select {
			case r.closeErr = <-cleaned:
			case <-time.After(acpCloseGrace):
				// A host that stopped answering keeps the SFTP session and
				// the agent's requests waiting for replies that never come;
				// letting go of the connection ends them.
				release()
				r.closeErr = <-cleaned
			}
			release()
		}()
	})
}

func (a *App) closeACP(c *conn) {
	state := c.ai
	r := state.acp
	if r == nil {
		return
	}
	r.close()
	state.acp = nil
	r.mu.Lock()
	turnOwnsClose := r.cancel != nil
	r.mu.Unlock()
	if state.running && turnOwnsClose {
		return // The active turn reports the cleanup result.
	}
	turn := state.turn
	go func() {
		<-r.gone
		if r.closeErr == nil {
			return
		}
		a.post(func() {
			if !a.closing && a.conns[c.id] == c && c.ai == state && state.acpLast == r && state.turn == turn {
				state.items = append(state.items, aiItem{kind: "err", text: "acp-close"})
			}
		})
	}()
}

// acpCloseGrace is how long closing waits for the agent and the SFTP
// session before letting go of the connection under them.
var acpCloseGrace = 3 * time.Second

// acpQuitWait bounds how long quitting waits for the agents to stop, so
// that one that never does cannot keep the app open.
var acpQuitWait = 10 * time.Second

func (a *App) waitACP() {
	done := make(chan struct{})
	go func() {
		a.acpWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(acpQuitWait):
	}
}

func (r *acpRuntime) start(ctx context.Context, a *App, cfg session.Config, key, agent string, options acp.Config) error {
	locateACP(ctx, agent, &options)
	if err := ctx.Err(); err != nil {
		return err
	}
	client, release, err := a.pool.Acquire(ctx, key, cfg)
	if err != nil {
		if cancelledSSHHandshake(ctx, err) {
			return ctx.Err()
		}
		return &acpFailure{"host", err}
	}
	r.release = release
	r.files, err = remote.OpenFilesContext(ctx, client)
	if err != nil {
		return &acpFailure{"files", err}
	}
	home, err := r.files.ResolvePath(ctx, ".")
	if err != nil {
		return &acpFailure{"files", err}
	}
	r.runner = remote.New(client, remote.Options{})
	options.Files = r.files
	options.Exec = r.runner
	options.RemoteHome = home
	options.CwdFollow = r.follow
	s, err := acp.Start(ctx, options)
	r.session = s
	if err != nil {
		var auth *acp.AuthRequiredError
		if errors.As(err, &auth) || errors.Is(err, acp.ErrUnsupportedAuth) {
			return &acpFailure{"auth", err}
		}
		if errors.Is(err, acp.ErrProtocolVersion) {
			return &acpFailure{"protocol", err}
		}
		var executable *exec.Error
		var path *os.PathError
		if errors.As(err, &executable) || errors.As(err, &path) {
			return &acpFailure{"start", err}
		}
		return &acpFailure{"protocol", err}
	}
	return ctx.Err()
}

// locateACP gives the agent the login shell's search path, proxy and its
// own variables, which an app started from the desktop lacks; finds a
// detected agent again when its executable moved; and looks a bare
// command up on that search path.
func locateACP(ctx context.Context, agent string, options *acp.Config) {
	sh := detect.LoginShell(ctx, false)
	options.Env = detect.Vars(agent, sh, os.Environ())
	if agent != "" {
		if _, err := os.Stat(options.Command); err != nil {
			if found, ok := detect.Find(ctx, agent); ok {
				options.Command, options.Args = found.Command, found.Args
			}
		}
	}
	if !filepath.IsAbs(options.Command) && !strings.ContainsAny(options.Command, `/\`) {
		if bin := detect.LookPath(sh.Path, options.Command); bin != "" {
			options.Command = bin
		}
	}
}

func (a *App) sendACP(c *conn, text string, files []*aiAttach) {
	state := c.ai
	acpCfg, ok := a.settings.ACP(c.ai.agent)
	if !ok || strings.TrimSpace(acpCfg.Command) == "" {
		c.ai.items = append(c.ai.items, aiItem{kind: "err", text: "acp-start"})
		return
	}
	a.refreshMode(c)
	if err := state.acp.checkAttachments(files); err != nil {
		state.items = append(state.items, aiItem{kind: "err", text: aiErrText(err)})
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := c.ai.acp
	fresh := r == nil
	// A new process loads the session that carried the conversation on,
	// once the last one has let go of its sandbox; if it cannot, it is
	// told the conversation again, once.
	var resume acp.Resume
	var prev *acpRuntime
	earlier := ""
	backend := c.ai.agent
	if fresh {
		if c.ai.acpSID != "" && c.ai.acpAgent == backend {
			resume = acp.Resume{ID: c.ai.acpSID, Cwd: c.ai.acpCwd}
		}
		prev = c.ai.acpLast
		earlier = acpTranscript(c.ai.items, replayMax)
		a.acpWG.Add(1)
		r = &acpRuntime{ready: make(chan struct{}), done: a.acpWG.Done, gone: make(chan struct{})}
		r.config = acpCfg
		r.config.Options = maps.Clone(acpCfg.Options)
		c.ai.acpLast = r
		c.ai.acp = r
		c.ai.acpOpts = nil
	}
	r.mu.Lock()
	r.cwd = a.aiMeta(c).Cwd
	r.cancel = cancel
	r.mu.Unlock()
	var gate policy.Gate
	if fresh {
		gate = a.aiGate(c)
	}
	agentID := acpCfg.Agent
	options := acp.Config{Command: acpCfg.Command, Args: append([]string(nil), acpCfg.Args...), Type: detect.Type(agentID), Gate: gate, Redact: a.settings.AIRedact, Resume: resume, ModelOptionID: acpCfg.ModelOptionID}
	prefer := r.config.Options
	id := c.id
	c.ai.turn++
	turn := c.ai.turn
	options.BeforePrompt = a.beforeACPPrompt(c, r)
	options.OnUpdate = func(update acp.Update) {
		a.post(func() {
			current := a.conns[id]
			if current == c && current.ai == state && state.acp == r {
				a.onACPUpdate(current, update)
			}
		})
	}
	host := c.host
	cfg := a.hostConfig(host, c, func(context.Context) (session.Credentials, error) { return a.credentials(c, host) })
	key := a.poolKey(host)
	meta := a.aiMeta(c)
	resources := []acp.Resource{{URI: "sshyard://host", Text: fmt.Sprintf("Host: %s\nAddress: %s\nUser: %s\nWorking directory: %s", meta.Name, meta.Address, meta.User, meta.Cwd)}}
	if terminal := a.aiTerminal(c); terminal != "" {
		resources = append(resources, acp.Resource{URI: "sshyard://terminal", Text: agent.WrapUntrusted("terminal", terminal)})
	}
	for i, f := range files {
		uri := "sshyard://attachment/" + strconv.Itoa(i+1) + "/" + url.PathEscape(f.name)
		if f.text() {
			resources = append(resources, acp.Resource{URI: uri, Text: agent.WrapUntrusted("file "+f.name, string(f.data))})
		} else {
			resources = append(resources, acp.Resource{URI: uri, MIME: f.mime, Data: f.data})
		}
	}
	r.takeDraft(state, text)
	c.ai.running = true
	c.ai.paused = false
	c.ai.cancel = cancel
	c.ai.dirty = false
	a.aiRecent[host.ID] = id
	go func() {
		defer cancel()
		stopClose := context.AfterFunc(ctx, r.close)
		var err error
		if fresh {
			if prev != nil {
				select {
				case <-prev.gone:
				case <-ctx.Done():
					err = ctx.Err()
				}
			}
			if err == nil {
				err = r.start(ctx, a, cfg, key, agentID, options)
			}
			if err == nil && earlier != "" && !r.session.Resumed() {
				resources = append([]acp.Resource{{URI: "sshyard://conversation", Text: earlier}}, resources...)
			}
			if err == nil {
				setup, stop := context.WithTimeout(ctx, acpOptionTimeout)
				err = acpOptionError(r.session.Prefer(setup, prefer))
				stop()
				opts := r.session.Options()
				a.post(func() {
					if current := a.conns[id]; current == c && current.ai == state && state.acp == r {
						a.setACPOptions(current, opts)
					}
				})
			}
			// Let cancelled setup requests finish before Close tears
			// down their connection and turns cancellation into EOF.
			close(r.ready)
		}
		if err == nil && !fresh {
			err = acpOptionError(r.session.ConfirmModel())
		}
		if err == nil {
			r.runner.BeginTurn()
			var reason string
			reason, err = r.session.Prompt(ctx, text, resources)
			if errors.Is(err, acp.ErrModel) {
				err = acpOptionError(err)
			}
			if err == nil && reason != "end_turn" {
				err = &acpFailure{"incomplete", errors.New("agent did not finish the turn")}
			}
			if err != nil && ctx.Err() == nil {
				err = acpPromptFailure(err)
			}
		}
		r.mu.Lock()
		closing := !stopClose() || err != nil
		if !closing {
			r.cancel = nil
		}
		r.mu.Unlock()
		// A successful Prompt has finished even when cancellation arrived
		// just after it returned. Keep its reply, but finish any cleanup
		// already started before handing over the conversation.
		if err != nil && ctx.Err() != nil {
			if onlyAICancellation(err) {
				err = ctx.Err()
			} else {
				err = &acpFailure{"close", err}
			}
		}
		sid, sandbox := "", ""
		if r.session != nil {
			sid, sandbox = r.session.ID(), r.session.Sandbox()
		}
		if closing {
			r.close()
			<-r.gone
			if r.closeErr != nil {
				err = &acpFailure{"close", errors.Join(err, r.closeErr)}
			}
		}
		a.post(func() {
			current := a.conns[id]
			if current != c || current.ai != state || state.turn != turn {
				return
			}
			if closing && current.ai.acp == r {
				current.ai.acp = nil
			}
			if r.draft != nil {
				r.restoreDraft(state)
				if onlyAICancellation(err) {
					// There is no submitted turn to mark interrupted.
					state.interrupting = false
				}
			} else if sid != "" {
				current.ai.acpSID, current.ai.acpAgent, current.ai.acpCwd = sid, backend, sandbox
			}
			a.onAIDone(id, err)
		})
	}()
}

func (a *App) onACPUpdate(c *conn, u acp.Update) {
	switch u.Kind {
	case "message":
		a.onAIEvent(c.id, agent.Event{Kind: agent.EventText, Text: u.Text})
	case "thought":
		a.onAIEvent(c.id, agent.Event{Kind: agent.EventThinking, Text: u.Text})
	case "plan":
		for _, line := range u.Plan {
			a.onAIEvent(c.id, agent.Event{Kind: agent.EventThinking, Text: line.Content + "\n"})
		}
	case "tool":
		if u.Tool == nil {
			return
		}
		v := u.Tool
		card := agent.ToolCard{ID: v.ID, Name: v.Title, Category: v.Kind, Command: v.Command, Dir: v.Dir, Output: v.Output, Phase: "open", Exit: -1, Where: string(policy.Remote)}
		if v.Local() {
			card.Where = string(policy.Local)
		}
		if v.Status == "completed" || v.Status == "failed" {
			card.Phase = "done"
			if v.Status == "completed" {
				card.Exit = 0
			} else {
				card.Exit = 1
			}
		}
		if len(v.Paths) > 0 {
			card.Path = v.Paths[0]
		}
		card.Diff = v.Diff
		// Tool updates omit unchanged fields; keep the earlier execution details.
		for _, item := range c.ai.items[c.ai.turnStart:] {
			if item.kind == "tool" && item.tool.ID == card.ID {
				if card.Name == "" {
					card.Name = item.tool.Name
				}
				if card.Path == "" {
					card.Path = item.tool.Path
				}
				if card.Command == "" {
					card.Command = item.tool.Command
				}
				if card.Dir == "" {
					card.Dir = item.tool.Dir
				}
				if card.Output == "" {
					card.Output = item.tool.Output
				}
				if v.Status == "" {
					card.Phase, card.Exit = item.tool.Phase, item.tool.Exit
				}
				if card.Diff == "" {
					card.Diff = item.tool.Diff
				}
				if v.Kind == "" {
					card.Category, card.Where = item.tool.Category, item.tool.Where
				}
			}
		}
		a.onAIEvent(c.id, agent.Event{Kind: agent.EventTool, Tool: &card})
	case "config":
		if !c.ai.acpChanging() {
			a.setACPOptions(c, u.Options)
		}
	case "warning":
		c.ai.items = append(c.ai.items, aiItem{kind: "err", text: "acp-warning"})
	case "notice":
		c.ai.items = append(c.ai.items, aiItem{kind: "err", text: u.Text})
	case "error":
		if !c.ai.running {
			a.StopAI(c.id)
			c.ai.items = append(c.ai.items, aiItem{kind: "err", text: "acp-session"})
		}
	}
}

func (a *App) setAIAgent(c *conn, backend string) {
	if c.ai.agent == backend || c.ai.interrupting {
		return
	}
	a.invalidateAI(c)
	if r := c.ai.acpLast; r != nil && r.draft != nil {
		r.restoreDraft(c.ai)
	}
	c.ai.turn++
	c.ai.running = false
	c.ai.cancel = nil
	c.ai.agent = backend
	c.ai.sess = nil
	c.ai.box = nil
	c.ai.tools = nil
	c.ai.paused = false
	a.saveLayout()
}

// Cancelling an in-flight SSH handshake closes the socket. dialHop wraps
// that read with a timeout and, before the greeting, ErrNoBanner. Accept
// this combination only before acquiring the connection.
func cancelledSSHHandshake(ctx context.Context, err error) bool {
	return ctx.Err() == context.Canceled && errors.Is(err, context.DeadlineExceeded) &&
		errors.Is(err, net.ErrClosed) && onlyCancelCauses(err, true)
}

// A cancellation can also carry a failed remote cleanup; keep that failure visible
func onlyAICancellation(err error) bool {
	return onlyCancelCauses(err, false)
}

func onlyCancelCauses(err error, handshake bool) bool {
	if many, ok := err.(interface{ Unwrap() []error }); ok {
		for _, cause := range many.Unwrap() {
			if !onlyCancelCauses(cause, handshake) {
				return false
			}
		}
		return true
	}
	if cause := errors.Unwrap(err); cause != nil {
		return onlyCancelCauses(cause, handshake)
	}
	if handshake && (err == session.ErrNoBanner || err == net.ErrClosed) {
		return true
	}
	// A cancelled network dial reports a leaf matching context.Canceled
	// through Is. Joined cleanup failures must still pass individually.
	return errors.Is(err, context.Canceled) || err == context.DeadlineExceeded
}
