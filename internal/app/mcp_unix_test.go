//go:build !windows

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Licoy/sshyard/internal/ai/audit"
	"github.com/Licoy/sshyard/internal/ai/remote"
	"github.com/Licoy/sshyard/internal/session"
	"github.com/Licoy/sshyard/internal/sshtest"
	"golang.org/x/crypto/ssh"
)

// mcpClient calls the endpoint as an agent would.
type mcpClient struct {
	t     *testing.T
	url   string
	token string
	id    int
}

func (c *mcpClient) post(method string, params any) (int, map[string]any) {
	c.t.Helper()
	c.id++
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": c.id, "method": method, "params": params})
	req, _ := http.NewRequest(http.MethodPost, c.url, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return resp.StatusCode, out
}

// call runs a tool and returns its text and whether it failed.
func (c *mcpClient) call(name string, args map[string]any) (string, bool) {
	c.t.Helper()
	code, out := c.post("tools/call", map[string]any{"name": name, "arguments": args})
	res, ok := out["result"].(map[string]any)
	if code != http.StatusOK || !ok {
		c.t.Fatalf("%s: %d %v", name, code, out)
	}
	text := res["content"].([]any)[0].(map[string]any)["text"].(string)
	return text, res["isError"] == true
}

func startMCPClient(t *testing.T, a *App) *mcpClient {
	t.Helper()
	s := a.Settings()
	s.MCPPort = freePort(t)
	if err := a.ApplySettings(s); err != nil {
		t.Fatal(err)
	}
	if err := a.setMCP(true); err != nil || a.mcp.srv == nil {
		t.Fatalf("start: %v %v", err, a.mcp.err)
	}
	return &mcpClient{t: t, url: a.mcp.srv.URL(), token: a.mcp.token}
}

// sshd passes the exec request to the login shell. Even without fish
// installed, verify neither tool asks that shell to parse the script.
func mcpLoginShell(t *testing.T) func(ssh.Channel, string) int {
	t.Helper()
	fish, err := exec.LookPath("fish")
	if err != nil && !errors.Is(err, exec.ErrNotFound) {
		t.Fatal(err)
	}
	home := t.TempDir()
	return func(ch ssh.Channel, line string) int {
		if line != "sh -s" {
			t.Errorf("login shell received %q, want sh -s", line)
		}
		cmd := exec.Command("/bin/bash", "-c", line)
		if fish != "" {
			cmd = exec.Command(fish, "--no-config", "-c", line)
		}
		cmd.Env = append(os.Environ(), "HOME="+home)
		return shellTrack(ch, cmd, nil)
	}
}

func TestMCPConnectAndRun(t *testing.T) {
	a, tt, srv, h := bashHost(t)
	srv.Exec = mcpLoginShell(t)
	h.Group = "prod"
	if _, err := a.Store().Update(h); err != nil {
		t.Fatal(err)
	}
	asked := addHost(t, a, srv, "asked", "")
	untrusted, err := sshtest.Start("127.0.0.1:0", "demo", "secret")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(untrusted.Close)
	stranger := addHost(t, a, untrusted, "stranger", "secret")

	c := startMCPClient(t, a)
	var seen strings.Builder

	if code, _ := (&mcpClient{t: t, url: c.url, token: "wrong"}).post("tools/list", nil); code != http.StatusUnauthorized {
		t.Fatalf("wrong token: %d", code)
	}
	code, out := c.post("tools/list", nil)
	if code != http.StatusOK {
		t.Fatalf("tools/list %d", code)
	}
	var names []string
	for _, tl := range out["result"].(map[string]any)["tools"].([]any) {
		names = append(names, tl.(map[string]any)["name"].(string))
	}
	if strings.Join(names, ",") != "list_groups,list_hosts,connect,run_command,list_sessions,disconnect" {
		t.Fatalf("tools %v", names)
	}

	text, _ := c.call("list_groups", nil)
	seen.WriteString(text)
	if !strings.Contains(text, `"name": "prod"`) || !strings.Contains(text, `"ungrouped_hosts": 2`) {
		t.Fatalf("groups %s", text)
	}
	text, _ = c.call("list_hosts", map[string]any{"group": "prod"})
	seen.WriteString(text)
	var hosts struct{ Hosts []mcpHostInfo }
	if err := json.Unmarshal([]byte(text), &hosts); err != nil || len(hosts.Hosts) != 1 || hosts.Hosts[0].ID != h.ID || hosts.Hosts[0].Address != "127.0.0.1" {
		t.Fatalf("hosts %s", text)
	}

	if text, failed := c.call("connect", map[string]any{"host_id": asked.ID}); !failed || !strings.Contains(text, "refused") {
		t.Fatalf("a host asking for a password: %v %s", failed, text)
	}
	if text, failed := c.call("connect", map[string]any{"host_id": stranger.ID}); !failed || !strings.Contains(text, "not trusted") {
		t.Fatalf("unknown host key: %v %s", failed, text)
	}
	text, failed := c.call("connect", map[string]any{"host_id": h.ID})
	seen.WriteString(text)
	var sess struct {
		SessionID string `json:"session_id"`
	}
	if failed || json.Unmarshal([]byte(text), &sess) != nil || sess.SessionID == "" {
		t.Fatalf("connect %v %s", failed, text)
	}
	tt.SetSize(1100, 2600)
	a.openSettings(prefAgents)
	tt.Frame()
	if !tt.HasText("Agent connections") || tt.HasText("No agent has an SSH connection open.") || !tt.HasText("Disconnect Agent Connection") {
		t.Fatalf("session row: %q", tt.Texts())
	}

	text, failed = c.call("run_command", map[string]any{"session_id": sess.SessionID, "command": "echo hello; echo oops >&2; exit 3"})
	seen.WriteString(text)
	var ran struct {
		ExitCode int    `json:"exit_code"`
		Output   string `json:"output"`
	}
	if failed || json.Unmarshal([]byte(text), &ran) != nil || ran.ExitCode != 3 || (ran.Output != "hello\noops\n" && ran.Output != "oops\nhello\n") {
		t.Fatalf("run %v %q", failed, text)
	}
	if text, failed := c.call("run_command", map[string]any{"session_id": "nope", "command": "true"}); !failed || !strings.Contains(text, "connect first") {
		t.Fatalf("unknown session %v %s", failed, text)
	}
	text, _ = c.call("list_sessions", nil)
	seen.WriteString(text)
	if !strings.Contains(text, sess.SessionID) || len(a.mcpSessionList()) != 1 {
		t.Fatalf("sessions %s", text)
	}
	if strings.Contains(seen.String(), "secret") || strings.Contains(seen.String(), "demo") {
		t.Fatalf("a secret or user reached the agent: %s", seen.String())
	}

	recs, err := audit.New(a.p.DataDir).Read(audit.Filter{Host: h.ID})
	if err != nil || len(recs) != 2 || recs[0].Verdict != "started" || recs[1].Agent != "mcp" || recs[1].Command != "echo hello; echo oops >&2; exit 3" ||
		recs[1].ExitCode == nil || *recs[1].ExitCode != 3 || recs[1].OutputBytes != int64(len(ran.Output)) {
		t.Fatalf("audit %+v %v", recs, err)
	}

	// The open API calls the same tools, on the same sessions.
	api := func(method, path, body string) (int, map[string]any) {
		t.Helper()
		req, _ := http.NewRequest(method, a.mcp.srv.Base()+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+c.token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	if code, out := api(http.MethodPost, "/api/v1/run_command", `{"session_id":"`+sess.SessionID+`","command":"printf '%s' 'via-api $HOME; (hello) \"ok\"'"}`); code != http.StatusOK ||
		out["result"].(map[string]any)["exit_code"] != float64(0) || out["result"].(map[string]any)["output"] != `via-api $HOME; (hello) "ok"` {
		t.Fatalf("api run %d %v", code, out)
	}
	if code, out := api(http.MethodPost, "/api/v1/connect", `{"host_id":"`+asked.ID+`"}`); code != http.StatusBadRequest || !strings.Contains(out["error"].(string), "refused") {
		t.Fatalf("api refusal %d %v", code, out)
	}
	if code, out := api(http.MethodGet, "/api/v1", ""); code != http.StatusOK || len(out["tools"].([]any)) != 6 {
		t.Fatalf("api tools %d %v", code, out)
	}
	req, _ := http.NewRequest(http.MethodGet, a.mcp.srv.Base()+"/skill", nil)
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	skill, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(skill) != a.mcp.skill || !strings.Contains(string(skill), a.mcp.srv.Base()+"/api/v1") || !strings.Contains(string(skill), c.token) {
		t.Fatalf("skill %q", skill)
	}

	if text, failed := c.call("disconnect", map[string]any{"session_id": sess.SessionID}); failed || len(a.mcpSessionList()) != 0 {
		t.Fatalf("disconnect %v %s", failed, text)
	}

	// A new token cuts off the old one and drops the connections.
	if _, failed := c.call("connect", map[string]any{"host_id": h.ID}); failed {
		t.Fatal("reconnect")
	}
	old := c.token
	if err := a.newMCPToken(); err != nil {
		t.Fatal(err)
	}
	if a.mcp.token == old || len(a.mcpSessionList()) != 0 {
		t.Fatal("new token kept the old one or its sessions")
	}
	c.url = a.mcp.srv.URL()
	if code, _ := c.post("tools/list", nil); code != http.StatusUnauthorized {
		t.Fatalf("old token: %d", code)
	}

	if err := a.setMCP(false); err != nil || a.mcp.srv != nil {
		t.Fatalf("stop: %v", err)
	}
	if _, err := http.Get(c.url); err == nil {
		t.Fatal("still listening")
	}
}

func TestMCPRunUnconfirmedStart(t *testing.T) {
	a, _, srv, h := bashHost(t)
	const diagnostic = "fish: syntax error"
	var attempts atomic.Int32
	srv.Exec = func(ch ssh.Channel, _ string) int {
		attempts.Add(1)
		if _, err := io.Copy(io.Discard, ch); err != nil {
			t.Error(err)
		}
		if _, err := io.WriteString(ch.Stderr(), diagnostic); err != nil {
			t.Error(err)
		}
		return 0 // The login shell rejected the script but reported success.
	}
	c := startMCPClient(t, a)
	defer func() { a.stopMCP(); a.waitMCP() }()
	id := connectMCPTest(t, a, h)
	text, failed := c.call("run_command", map[string]any{"session_id": id, "command": "echo hello"})
	if !failed || !strings.Contains(text, remote.ErrStartUnconfirmed.Error()) || !strings.Contains(text, diagnostic) || attempts.Load() != 1 {
		t.Fatalf("run failed=%v attempts=%d result=%q", failed, attempts.Load(), text)
	}
	recs, err := audit.New(a.p.DataDir).Read(audit.Filter{Host: h.ID})
	if err != nil || len(recs) != 2 || recs[0].Verdict != "started" || recs[1].Verdict != "failed" ||
		recs[1].ExitCode == nil || *recs[1].ExitCode != 1 || recs[1].OutputBytes != int64(len(diagnostic)) {
		t.Fatalf("audit %+v %v", recs, err)
	}
}

func TestMCPAllowlistEndToEnd(t *testing.T) {
	a, _, srv, allowedHost := bashHost(t)
	allowedHost.Group = "Work/Staging"
	if _, err := a.Store().Update(allowedHost); err != nil {
		t.Fatal(err)
	}
	if err := a.Store().AddGroup("HiddenEmpty"); err != nil {
		t.Fatal(err)
	}

	// Disallowed host with a live UI pooled connection to prove MCP cannot reuse it.
	secretHost := addHost(t, a, srv, "secret-box", "secret")
	secretHost.Group = "Work/Secret"
	secretHost, err := a.Store().Update(secretHost)
	if err != nil {
		t.Fatal(err)
	}
	_, releaseSecretPool, err := a.pool.Acquire(context.Background(), a.poolKey(secretHost), a.hostConfig(secretHost, nil, func(context.Context) (session.Credentials, error) {
		return a.mcpCredentials(secretHost)
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer releaseSecretPool()

	// Jump chain: non-whitelisted bastion -> whitelisted target host.
	bastionSrv, err := sshtest.Start("127.0.0.1:0", "demo", "secret")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bastionSrv.Close)
	bastionSrv.DirectTCPIP = true
	bastionSrv.Exec = bashExec
	bastion := addHost(t, a, bastionSrv, "bastion", "secret")
	bastion.Group = "Infra/Bastions"
	bastion, err = a.Store().Update(bastion)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.known.Add(bastion.Addr(), bastionSrv.HostKey.PublicKey()); err != nil {
		t.Fatal(err)
	}

	targetSrv, err := sshtest.Start("127.0.0.1:0", "demo", "secret")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(targetSrv.Close)
	targetSrv.Exec = bashExec
	behindBastion := addHost(t, a, targetSrv, "behind-bastion", "secret")
	behindBastion.Group = "Work/Staging"
	behindBastion.JumpChain = []string{bastion.ID}
	behindBastion, err = a.Store().Update(behindBastion)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.known.Add(behindBastion.Addr(), targetSrv.HostKey.PublicKey()); err != nil {
		t.Fatal(err)
	}

	s := a.Settings()
	s.MCPPort = freePort(t)
	s.MCPAllowlist = true
	s.MCPAllowedHosts = []string{allowedHost.ID, behindBastion.ID}
	if err := a.ApplySettings(s); err != nil {
		t.Fatal(err)
	}
	if err := a.setMCP(true); err != nil || a.mcp.srv == nil {
		t.Fatalf("start: %v %v", err, a.mcp.err)
	}
	t.Cleanup(func() { a.stopMCP(); a.waitMCP() })

	c := &mcpClient{t: t, url: a.mcp.srv.URL(), token: a.mcp.token}
	api := func(path, body string) (int, map[string]any) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, a.mcp.srv.Base()+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+c.token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	// Verify list_groups and list_hosts over both /mcp and /api/v1.
	text, failed := c.call("list_groups", nil)
	if failed || !strings.Contains(text, `"Work/Staging"`) || strings.Contains(text, "Work/Secret") || strings.Contains(text, "HiddenEmpty") || strings.Contains(text, "Infra") {
		t.Fatalf("mcp list_groups = %v %s", failed, text)
	}
	if code, out := api("/api/v1/list_groups", `{}`); code != http.StatusOK {
		t.Fatalf("api list_groups = %d %v", code, out)
	} else if b, _ := json.Marshal(out); strings.Contains(string(b), "Work/Secret") || strings.Contains(string(b), "HiddenEmpty") || strings.Contains(string(b), "Infra") {
		t.Fatalf("api list_groups leaked hidden group: %s", b)
	}

	text, failed = c.call("list_hosts", nil)
	var listed struct{ Hosts []mcpHostInfo }
	if failed || json.Unmarshal([]byte(text), &listed) != nil || len(listed.Hosts) != 2 {
		t.Fatalf("mcp list_hosts = %v %s", failed, text)
	}
	if code, out := api("/api/v1/list_hosts", `{}`); code != http.StatusOK || len(out["result"].(map[string]any)["hosts"].([]any)) != 2 {
		t.Fatalf("api list_hosts = %d %v", code, out)
	}

	// Disallowed hosts (including pooled secretHost and non-whitelisted bastion) are rejected with anti-oracle error on both /mcp and /api/v1.
	for _, id := range []string{secretHost.ID, bastion.ID, "missing-id"} {
		want := fmt.Sprintf("no host %q; see list_hosts", id)
		if text, failed := c.call("connect", map[string]any{"host_id": id}); !failed || text != want {
			t.Fatalf("mcp connect(%q) = %v %q, want %q", id, failed, text, want)
		}
		if code, out := api("/api/v1/connect", fmt.Sprintf(`{"host_id":%q}`, id)); code != http.StatusBadRequest || out["error"] != want {
			t.Fatalf("api connect(%q) = %d %v, want %q", id, code, out, want)
		}
	}

	// Connect to allowedHost and behindBastion (ProxyJump through non-whitelisted bastion works).
	connect := func(hostID string) string {
		t.Helper()
		text, failed := c.call("connect", map[string]any{"host_id": hostID})
		var sess struct {
			SessionID string `json:"session_id"`
		}
		if failed || json.Unmarshal([]byte(text), &sess) != nil || sess.SessionID == "" {
			t.Fatalf("connect(%q) = %v %s", hostID, failed, text)
		}
		return sess.SessionID
	}
	sAllowed := connect(allowedHost.ID)
	sJump := connect(behindBastion.ID)

	if text, failed := c.call("run_command", map[string]any{"session_id": sJump, "command": "echo via-jump"}); failed || !strings.Contains(text, "via-jump") {
		t.Fatalf("jump run_command = %v %s", failed, text)
	}
	if code, out := api("/api/v1/run_command", fmt.Sprintf(`{"session_id":%q,"command":"echo via-api-jump"}`, sJump)); code != http.StatusOK || !strings.Contains(out["result"].(map[string]any)["output"].(string), "via-api-jump") {
		t.Fatalf("api jump run_command = %d %v", code, out)
	}

	// Live allowlist update: revoking behindBastion evicts sJump and cancels its in-flight command
	// without restarting the listener or interrupting sAllowed.
	srvBefore := a.mcp.srv
	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	escaped := filepath.Join(dir, "escaped")
	runDone := make(chan struct {
		text   string
		failed bool
	}, 1)
	go func() {
		text, failed := c.call("run_command", map[string]any{
			"session_id": sJump,
			"command":    fmt.Sprintf("touch %q; sleep 1; touch %q", started, escaped),
		})
		runDone <- struct {
			text   string
			failed bool
		}{text, failed}
	}()
	waitMCPFile(t, started)

	s = a.Settings()
	s.MCPAllowedHosts = []string{allowedHost.ID}
	if err := a.ApplySettings(s); err != nil {
		t.Fatal(err)
	}
	if a.mcp.srv != srvBefore {
		t.Fatal("allowlist update restarted MCP listener")
	}
	select {
	case res := <-runDone:
		if !res.failed {
			t.Fatalf("revoked command unexpectedly succeeded: %s", res.text)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("revoked command was not cancelled")
	}
	time.Sleep(1100 * time.Millisecond)
	if _, err := os.Stat(escaped); !os.IsNotExist(err) {
		t.Fatalf("cancelled revoked command survived: %v", err)
	}

	// sJump is gone; sAllowed still runs over both /mcp and /api/v1.
	text, failed = c.call("list_sessions", nil)
	if failed || !strings.Contains(text, sAllowed) || strings.Contains(text, sJump) {
		t.Fatalf("list_sessions after revoke = %v %s", failed, text)
	}
	if code, out := api("/api/v1/run_command", fmt.Sprintf(`{"session_id":%q,"command":"true"}`, sJump)); code != http.StatusBadRequest || !strings.Contains(out["error"].(string), "connect first") {
		t.Fatalf("revoked session still runnable via API: %d %v", code, out)
	}
	if text, failed := c.call("run_command", map[string]any{"session_id": sAllowed, "command": "echo still-alive"}); failed || !strings.Contains(text, "still-alive") {
		t.Fatalf("still-allowed session failed: %v %s", failed, text)
	}

	// DeleteHost drops active MCP session and prunes MCPAllowedHosts without turning allowlist off.
	if err := a.DeleteHost(allowedHost.ID); err != nil {
		t.Fatal(err)
	}
	if len(a.mcpSessionList()) != 0 {
		t.Fatalf("deleted host session survived: %v", a.mcpSessionList())
	}
	if text, failed := c.call("run_command", map[string]any{"session_id": sAllowed, "command": "true"}); !failed || !strings.Contains(text, "connect first") {
		t.Fatalf("deleted host session still runnable: %v %s", failed, text)
	}
	if !a.Settings().MCPAllowlist || !slices.Equal(a.Settings().MCPAllowedHosts, nil) {
		t.Fatalf("DeleteHost settings = allowlist=%v hosts=%v", a.Settings().MCPAllowlist, a.Settings().MCPAllowedHosts)
	}
}
