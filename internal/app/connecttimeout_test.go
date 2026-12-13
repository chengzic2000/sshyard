package app

import (
	"testing"
	"time"

	"github.com/Licoy/sshyard/internal/assets"
	"github.com/Licoy/sshyard/internal/session"
)

// TestHostConnectTimeout: the editor saves a host's connect timeout,
// refuses one out of range, and the dial of the host and of a host
// jumping through it is given each host's own.
func TestHostConnectTimeout(t *testing.T) {
	a, _ := newTestApp(t)
	a.openEditor(nil)
	f := a.form
	f.name, f.address, f.user, f.connectTimeout = "jump", "10.0.0.1", "demo", " 60 "
	if !a.SaveForm(en) {
		t.Fatal(f.err)
	}
	j := a.store.List()[0]
	if j.ConnectTimeout != 60 {
		t.Fatalf("saved %d", j.ConnectTimeout)
	}
	a.openEditor(&j)
	if a.form.connectTimeout != "60" {
		t.Fatalf("editor shows %q", a.form.connectTimeout)
	}
	for _, bad := range []string{"0", "601", "x"} {
		a.form.connectTimeout = bad
		if a.SaveForm(en) || a.form.err != en.ConnectTimeoutInvalid("600") {
			t.Fatalf("%q saved: %q", bad, a.form.err)
		}
	}
	a.form.connectTimeout = ""
	if !a.SaveForm(en) {
		t.Fatal(a.form.err)
	}
	if j, _ = a.store.Get(j.ID); j.ConnectTimeout != 0 {
		t.Fatalf("cleared to %d", j.ConnectTimeout)
	}

	j.ConnectTimeout = 45
	if _, err := a.store.Update(j); err != nil {
		t.Fatal(err)
	}
	h, err := a.store.Add(assets.Host{Name: "web", Address: "10.0.0.2", User: "demo", Auth: assets.AuthAgent, ConnectTimeout: 120, JumpChain: []string{j.ID}})
	if err != nil {
		t.Fatal(err)
	}
	cfg := a.hostConfig(h, nil, nil)
	if cfg.Timeout != 120*time.Second || len(cfg.Jumps) != 1 || cfg.Jumps[0].Timeout != 45*time.Second {
		t.Fatalf("timeouts %v %+v", cfg.Timeout, cfg.Jumps)
	}
	tn := assets.Host{Name: "sw", Protocol: assets.ProtoTelnet, Address: "10.0.0.3", ConnectTimeout: 30}
	if cfg := a.streamSession(tn, nil, new(session.Options)); cfg.Timeout != 30*time.Second {
		t.Fatalf("telnet timeout %v", cfg.Timeout)
	}
}
