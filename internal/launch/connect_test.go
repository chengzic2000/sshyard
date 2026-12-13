package launch

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestConnect(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want Request
	}{
		{
			"URI with escaped credentials and IPv6",
			[]string{"-psn_0_123", "ssh://sso%40corp:p%40ss%3Aword%2B+%25@[::1]:2222/", RelaunchFlag},
			Request{Host: "::1", User: "sso@corp", Port: 2222, Title: "::1", password: "p@ss:word++%"},
		},
		{
			"URI defaults",
			[]string{"ssh://host"},
			Request{Host: "host", Port: 22, Title: "host"},
		},
		{
			"explicit options override destination",
			[]string{"--user", "new", "--port", "24", "--connect=old@host:23", "--password=p=1", "--title", "Bastion login", "--identity=dir/key", RelaunchFlag, "-psn_0_123"},
			Request{Host: "host", User: "new", Port: 24, Title: "Bastion login", Identity: "dir/key", password: "p=1"},
		},
		{
			"explicit short identity and flag-shaped value",
			[]string{"--connect", "old@host:23", "-i", "private key", "--password", "-ssh"},
			Request{Host: "host", User: "old", Port: 23, Title: "host", Identity: "private key", password: "-ssh"},
		},
		{
			"PuTTY takes last positional and ignores unknown options",
			[]string{"-ssh", "first", "-l", "new", "-pw", "p=1", "-P", "24", "-agent", "-unknown=value", "-i", "login.ppk", "-psn_0_123", RelaunchFlag, "old@final:23"},
			Request{Host: "final", User: "new", Port: 24, Title: "final", Identity: "login.ppk", password: "p=1", IgnoredOptions: 2},
		},
		{
			"PuTTY login flags select syntax without -ssh",
			[]string{"-l", "user", "-pw", "--connect", "--", "[::1]:2200"},
			Request{Host: "::1", User: "user", Port: 2200, Title: "::1", password: "--connect"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok, err := Connect(tt.args)
			if !ok || err != nil {
				t.Fatalf("recognized = %v, error = %v", ok, err)
			}
			if got != tt.want {
				t.Fatalf("parsed fields differ: host=%q user=%q port=%d title=%q identity=%q ignored=%d password matches=%v",
					got.Host, got.User, got.Port, got.Title, got.Identity, got.IgnoredOptions, got.Password() == tt.want.Password())
			}
		})
	}
}

func TestConnectLeavesLocalLaunchArguments(t *testing.T) {
	wd := t.TempDir()
	for _, args := range [][]string{
		nil, {RelaunchFlag, "-psn_0_123"}, {"dir"}, {"-p", "dir"}, {"--path=dir"},
		{"--path", "ssh://directory"}, {"--", "--connect"},
	} {
		if _, ok, err := Connect(args); ok || err != nil {
			t.Fatalf("local launch %q: recognized = %v, error = %v", args, ok, err)
		}
	}
	if got, want := Dir([]string{RelaunchFlag, "-psn_0_123", "--path", "dir"}, wd), filepath.Join(wd, "dir"); got != want {
		t.Fatalf("local directory = %q, want %q", got, want)
	}
	r, _, err := Connect([]string{"--connect", "host", "-i", "login key"})
	if err != nil || r.IdentityPath(wd) != filepath.Join(wd, "login key") {
		t.Fatalf("identity path = %q, error = %v", r.IdentityPath(wd), err)
	}
}

func TestConnectRejectsInvalidInput(t *testing.T) {
	for _, args := range [][]string{
		{"ssh://host:0"}, {"ssh://host:65536"}, {"ssh://host:nope"}, {"ssh://host:"},
		{"ssh://user:private-marker%2@host"}, {"ssh://host/remote-command"},
		{"--connect=host:99999", "--port=22"}, {"--connect", "host", "--port", "-1"},
		{"--connect", "host", "--port=private-marker"}, {"-ssh", "-P", "0", "host"},
		{"--connect"}, {"--connect", "host", "--password"}, {"-ssh", "-l", "user"},
		{"--connect", "host", "--unknown=private-marker"},
	} {
		_, ok, err := Connect(args)
		if !ok || err == nil {
			t.Fatalf("malformed SSH command: recognized = %v, error = %v", ok, err)
		}
		if strings.Contains(err.Error(), "private-marker") {
			t.Fatal("parser error contains credential input")
		}
	}
	if _, _, err := Connect([]string{"--connect", "host", "--port=0"}); !errors.Is(err, errPort) {
		t.Fatalf("invalid explicit port: %v", err)
	}
}

func TestConnectRedactsPassword(t *testing.T) {
	const secret = "private-marker"
	r, _, err := Connect([]string{"-ssh", "-pw", secret, "-unknown=" + secret, "host"})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, logValue := range []string{r.String(), fmt.Sprintf("%v %+v %#v %q %d", r, r, &r, r, r), string(encoded)} {
		if strings.Contains(logValue, secret) {
			t.Fatal("log value contains the password")
		}
	}
}
