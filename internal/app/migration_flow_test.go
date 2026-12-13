package app

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/Licoy/sshyard/internal/assets"
	"github.com/Licoy/sshyard/internal/keychain"
	"github.com/Licoy/sshyard/internal/keys"
	"github.com/Licoy/sshyard/internal/migration"
	"github.com/Licoy/sshyard/locales"
	"github.com/egoist/mygo/ui"
)

func TestMigrationNativeFileFlow(t *testing.T) {
	a, tt := newTestApp(t)
	path := filepath.Join(t.TempDir(), "sessions.csv")
	if err := os.WriteFile(path, []byte("Name,Hostname,Protocol,Port,Username\nserver,host.example,SSH2,22,root\n"), 0600); err != nil {
		t.Fatal(err)
	}
	a.p.PickFiles = func(string, ...string) ([]string, error) { return []string{path}, nil }
	m := locales.In("en")
	a.openSettings(prefAppearance)
	tt.Frame()
	mustClick(t, tt, m.Migration())
	tt.Frame()
	if a.prefNow() != prefMigration {
		t.Fatal("navigation did not open migration")
	}
	a.p.PickFolder = func(string, string) (string, error) { return "", nil }
	tt.Scroll(800, 600, 0, 500)
	tt.Frame()
	mustClick(t, tt, m.MigrationChooseSourceFiles("mRemoteNG"))
	waitFor(t, tt, "migration preview", func() bool { return a.migration != nil && !a.migration.reading && len(a.migration.rows) == 1 })
	mustClick(t, tt, m.ImportButton("1"))
	waitFor(t, tt, "migration save", func() bool { return a.migration == nil })
	reopened, err := assets.Open(filepath.Join(a.p.DataDir, "hosts.json"))
	if err != nil || reopened.Len() != 1 {
		t.Fatalf("saved store reopen %v", err)
	}
	h := reopened.List()[0]
	if h.Name != "server" || h.Address != "host.example" || h.User != "root" || h.Auth != assets.AuthAsk {
		t.Fatalf("saved host %+v", h)
	}
}
func TestMigrationUnlockCancelPreservesDraft(t *testing.T) {
	backend := &authorizationBackend{Memory: keychain.NewMemory()}
	backend.fail.Store(true)
	a, tt := lockedTestApp(t, backend)
	e := migrationEntry("host", "host")
	e.Password = []byte("transient")
	f := migrationDraft(a, e)
	f.saveSecrets = true
	a.migration, a.migrationOpen = f, true
	tt.Frame()
	a.startMigrationSave(locales.In("en"))
	waitFor(t, tt, "migration authorization failure", func() bool { return a.unlock.modal })
	// Render the actual unlock modal alone so its Cancel has a unique target.
	unlock := ui.NewTester(func(c *ui.Context) { a.unlockModal(c, locales.In("en"), currentTokens(c)) }, 700, 500)
	unlock.Frame()
	mustClick(t, unlock, locales.In("en").Cancel())
	unlock.Frame()
	if a.migration != f || f.saving || string(f.rows[0].entry.Password) != "transient" || a.unlock.after != nil || a.store.Len() != 0 {
		t.Fatal("cancel lost draft or wrote data")
	}
	f.rows[0].saveSecret = false
	if f.needsSecrets() {
		t.Fatal("per-row opt out requests authorization")
	}
	a.closeMigration()
}

func encryptServerBoxAge(t *testing.T, password string, plain []byte) []byte {
	t.Helper()
	rec, err := age.NewScryptRecipient(password)
	if err != nil {
		t.Fatal(err)
	}
	rec.SetWorkFactor(1)
	var out bytes.Buffer
	w, err := age.Encrypt(&out, rec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(plain); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func assertNoMigrationDiskWrites(t *testing.T, dataDir string) {
	t.Helper()
	for _, name := range []string{"hosts.json", "secrets.enc"} {
		if _, err := os.Stat(filepath.Join(dataDir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s created before save: %v", name, err)
		}
	}
}

func TestMigrationServerBoxPlainFileFlow(t *testing.T) {
	backend := &authorizationBackend{Memory: keychain.NewMemory()}
	backend.fail.Store(true)
	a, tt := lockedTestApp(t, backend)
	plain := []byte(`{"version":1,"spis":{"s1":{"name":"sb-plain","tags":["cloud"],"ssh":{"ip":"10.0.0.5","port":22,"user":"root"}}},"keys":{}}`)
	plainPath := filepath.Join(t.TempDir(), "plain.json")
	if err := os.WriteFile(plainPath, plain, 0600); err != nil {
		t.Fatal(err)
	}
	var pickerTitle string
	a.p.PickFile = func(title string, _ ...string) (string, error) {
		pickerTitle = title
		return plainPath, nil
	}
	a.p.PickFiles = func(string, ...string) ([]string, error) {
		t.Fatal("ServerBox used multi-file picker")
		return nil, nil
	}
	a.p.PickFolder = func(string, string) (string, error) {
		t.Fatal("ServerBox used folder picker")
		return "", nil
	}
	m := locales.In("en")
	a.readMigration(m, migration.ServerBox, true)
	waitFor(t, tt, "ServerBox plain preview", func() bool {
		return a.migration != nil && !a.migration.reading && len(a.migration.rows) == 1
	})
	f := a.migration
	if pickerTitle != m.MigrationChooseServerBoxBackup() {
		t.Fatalf("picker title = %q, want %q", pickerTitle, m.MigrationChooseServerBoxBackup())
	}
	if f.needsPassword || f.err != "" || f.saveSecrets || f.needsSecrets() {
		t.Fatalf("unexpected plain preview state: needsPassword=%v err=%q saveSecrets=%v", f.needsPassword, f.err, f.saveSecrets)
	}
	r := f.rows[0]
	if r.name != "sb-plain" || r.group != "cloud" || r.entry.Address != "10.0.0.5" || r.entry.User != "root" || r.entry.Port != 22 {
		t.Fatalf("unexpected parsed entry: %+v", r.entry)
	}
	if backend.calls.Load() != 0 || a.store.Len() != 0 {
		t.Fatalf("plain preview touched credentials or store: calls=%d hosts=%d", backend.calls.Load(), a.store.Len())
	}
	assertNoMigrationDiskWrites(t, a.p.DataDir)
	a.closeMigration()

	// Picker errors surface as read errors without opening password mode.
	a.p.PickFile = func(string, ...string) (string, error) { return "", errors.New("picker failed") }
	a.readMigration(m, migration.ServerBox, false)
	waitFor(t, tt, "ServerBox picker error", func() bool { return a.migration != nil && !a.migration.reading })
	if a.migration.needsPassword || a.migration.err != m.MigrationReadError() {
		t.Fatalf("picker error state: needsPassword=%v err=%q", a.migration.needsPassword, a.migration.err)
	}
	a.closeMigration()

	// v5 sync backups and KDF-limit backups report dedicated errors without entering password mode.
	syncID, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	var syncBuf bytes.Buffer
	syncW, err := age.Encrypt(&syncBuf, syncID.Recipient())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := syncW.Write([]byte(`{"spis":{}}`)); err != nil {
		t.Fatal(err)
	}
	if err := syncW.Close(); err != nil {
		t.Fatal(err)
	}
	syncPath := filepath.Join(t.TempDir(), "sync.age")
	if err := os.WriteFile(syncPath, syncBuf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	a.p.PickFile = func(string, ...string) (string, error) { return syncPath, nil }
	a.readMigration(m, migration.ServerBox, false)
	waitFor(t, tt, "ServerBox sync error", func() bool { return a.migration != nil && !a.migration.reading })
	if a.migration.needsPassword || a.migration.err != m.MigrationSyncBackup() {
		t.Fatalf("sync backup state: needsPassword=%v err=%q", a.migration.needsPassword, a.migration.err)
	}
	a.closeMigration()

	lkflHeader := append([]byte("LKFL_ENC_V02"), make([]byte, 4+32+12+16)...)
	binary.BigEndian.PutUint32(lkflHeader[len("LKFL_ENC_V02"):], 2_000_001)
	kdfPath := filepath.Join(t.TempDir(), "kdf.json")
	if err := os.WriteFile(kdfPath, base64.StdEncoding.AppendEncode(nil, lkflHeader), 0600); err != nil {
		t.Fatal(err)
	}
	a.p.PickFile = func(string, ...string) (string, error) { return kdfPath, nil }
	a.readMigration(m, migration.ServerBox, false)
	waitFor(t, tt, "ServerBox KDF limit error", func() bool { return a.migration != nil && !a.migration.reading })
	if a.migration.needsPassword || a.migration.err != m.MigrationKDFLimit() {
		t.Fatalf("KDF limit state: needsPassword=%v err=%q", a.migration.needsPassword, a.migration.err)
	}
	a.closeMigration()
	if backend.calls.Load() != 0 || a.store.Len() != 0 {
		t.Fatalf("errors touched credentials or store: calls=%d hosts=%d", backend.calls.Load(), a.store.Len())
	}
	assertNoMigrationDiskWrites(t, a.p.DataDir)
}

func TestMigrationServerBoxPasswordFlow(t *testing.T) {
	backend := &authorizationBackend{Memory: keychain.NewMemory()}
	backend.fail.Store(true)
	a, tt := lockedTestApp(t, backend)

	const verbatimPassword = "  bak pass\t "
	plain := []byte(`{"version":45,"spis":{"s1":{"name":"sb-host","tags":["cloud"],"ssh":{"ip":"10.0.0.5","port":22,"user":"root","pwd":"sb-secret"}}},"keys":{}}`)
	encPath := filepath.Join(t.TempDir(), "serverbox.age")
	if err := os.WriteFile(encPath, encryptServerBoxAge(t, verbatimPassword, plain), 0600); err != nil {
		t.Fatal(err)
	}
	clear(plain)

	a.p.PickFile = func(string, ...string) (string, error) { return encPath, nil }
	m := locales.In("en")
	a.readMigration(m, migration.ServerBox, false)
	waitFor(t, tt, "ServerBox password prompt", func() bool {
		return a.migration != nil && !a.migration.reading && a.migration.needsPassword
	})
	f := a.migration
	if f.err != "" || f.passwordInput != "" {
		t.Fatalf("initial password prompt had error or input: %q", f.err)
	}

	// Empty password stays local without spawning a background read.
	prevAttempt := f.passwordAttempt
	f.passwordInput = ""
	a.submitMigrationPassword(m)
	if f.reading || !f.needsPassword || f.err != m.MigrationPasswordRequired() || f.passwordAttempt <= prevAttempt || a.serverBoxReading.Load() {
		t.Fatalf("empty password did not stay in prompt cleanly: reading=%v needs=%v err=%q", f.reading, f.needsPassword, f.err)
	}

	// Wrong password and whitespace-trimmed password keep the prompt, clear input, and increment attempt.
	for _, attempt := range []string{"wrong", "bak pass"} {
		prevAttempt = f.passwordAttempt
		f.passwordInput = attempt
		a.submitMigrationPassword(m)
		if f.passwordInput != "" {
			t.Fatal("submitted password remained on form")
		}
		waitFor(t, tt, "ServerBox wrong password", func() bool {
			return a.migration == f && !f.reading && f.err == m.MigrationWrongPassword()
		})
		if !f.needsPassword || f.passwordInput != "" || f.passwordAttempt <= prevAttempt {
			t.Fatalf("wrong password did not reset prompt state: needs=%v attempt=%d", f.needsPassword, f.passwordAttempt)
		}
	}

	// Exact verbatim password (including leading/trailing whitespace) unlocks preview.
	f.passwordInput = verbatimPassword
	a.submitMigrationPassword(m)
	if f.passwordInput != "" {
		t.Fatal("submitted password remained on form")
	}
	waitFor(t, tt, "ServerBox decrypted preview", func() bool {
		return a.migration != nil && !a.migration.reading && !a.migration.needsPassword && len(a.migration.rows) == 1
	})
	preview := a.migration
	if preview.err != "" || preview.passwordInput != "" || preview.saveSecrets || preview.needsSecrets() {
		t.Fatalf("unexpected decrypted preview state: err=%q saveSecrets=%v", preview.err, preview.saveSecrets)
	}
	if preview.rows[0].name != "sb-host" || preview.rows[0].group != "cloud" || len(preview.rows[0].entry.Password) == 0 {
		t.Fatalf("decrypted row missing metadata or transient secret: %+v", preview.rows[0].entry.Name)
	}
	a.closeMigration()

	// A non-password failure after decrypting leaves the password state.
	corruptPath := filepath.Join(t.TempDir(), "corrupt.age")
	if err := os.WriteFile(corruptPath, encryptServerBoxAge(t, verbatimPassword, []byte("{bad-json")), 0600); err != nil {
		t.Fatal(err)
	}
	a.p.PickFile = func(string, ...string) (string, error) { return corruptPath, nil }
	a.readMigration(m, migration.ServerBox, false)
	waitFor(t, tt, "corrupt backup password prompt", func() bool {
		return a.migration != nil && !a.migration.reading && a.migration.needsPassword
	})
	a.migration.passwordInput = verbatimPassword
	a.submitMigrationPassword(m)
	waitFor(t, tt, "corrupt backup format error", func() bool {
		return a.migration != nil && !a.migration.reading && a.migration.err != ""
	})
	if a.migration.needsPassword || a.migration.err != m.MigrationFormatError() || len(a.migration.rows) != 0 {
		t.Fatalf("non-password error stayed in password prompt: needs=%v err=%q rows=%d", a.migration.needsPassword, a.migration.err, len(a.migration.rows))
	}
	a.closeMigration()

	if backend.calls.Load() != 0 || a.unlocked() || a.store.Len() != 0 {
		t.Fatalf("password flow requested unlock or wrote store: calls=%d unlocked=%v hosts=%d", backend.calls.Load(), a.unlocked(), a.store.Len())
	}
	assertNoMigrationDiskWrites(t, a.p.DataDir)
}

func TestMigrationServerBoxCancelDiscardsLateRead(t *testing.T) {
	backend := &authorizationBackend{Memory: keychain.NewMemory()}
	backend.fail.Store(true)
	pump := newDispatchPump()
	dir := t.TempDir()
	a, err := New(Platform{
		DataDir:  dir,
		Secrets:  backend,
		HomeDir:  dir,
		CacheDir: filepath.Join(dir, "cache"),
		Post:     pump.post,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	a.Start()
	pump.next(t) // drain startIndependent post

	m := locales.In("en")
	origRead := migrationRead
	t.Cleanup(func() { migrationRead = origRead })

	var readCalls atomic.Int32
	migrationRead = func(source migration.Source, paths []string, opts migration.Options) (migration.Result, error) {
		readCalls.Add(1)
		return migration.Result{}, nil
	}

	// Native picker cancellation closes the sheet without calling migrationRead.
	a.p.PickFile = func(string, ...string) (string, error) { return "", nil }
	a.readMigration(m, migration.ServerBox, false)
	pumpServerBoxRead(t, a, pump)
	if a.migration != nil || a.migrationOpen || a.serverBoxReading.Load() || readCalls.Load() != 0 {
		t.Fatalf("picker cancel left state behind: open=%v busy=%v reads=%d", a.migrationOpen, a.serverBoxReading.Load(), readCalls.Load())
	}

	// Closing while the native picker is open rejects new starts until it finishes.
	pickEntered := make(chan struct{})
	pickRelease := make(chan struct{})
	var pickCalls atomic.Int32
	a.p.PickFile = func(string, ...string) (string, error) {
		if pickCalls.Add(1) == 1 {
			close(pickEntered)
			<-pickRelease
		}
		return "/tmp/ignored.json", nil
	}
	a.readMigration(m, migration.ServerBox, false)
	select {
	case <-pickEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("picker did not start")
	}
	a.closeMigration()
	for range 3 {
		a.readMigration(m, migration.ServerBox, false)
	}
	if pickCalls.Load() != 1 || a.migration != nil || a.migrationOpen {
		t.Fatalf("busy picker allowed duplicate starts: calls=%d open=%v", pickCalls.Load(), a.migrationOpen)
	}
	close(pickRelease)
	pumpServerBoxRead(t, a, pump)
	if a.serverBoxReading.Load() || a.migration != nil || a.migrationOpen {
		t.Fatalf("late picker result reopened migration: busy=%v open=%v", a.serverBoxReading.Load(), a.migrationOpen)
	}

	// Closing while migrationRead is running discards late results and clears their secrets.
	readCalls.Store(0)
	var activeReads, maxActive atomic.Int32
	readEntered := make(chan struct{})
	readRelease := make(chan struct{})
	latePassword := []byte("late-password")
	lateKey := []byte("late-private-key")
	a.p.PickFile = func(string, ...string) (string, error) { return "/tmp/serverbox.age", nil }
	migrationRead = func(source migration.Source, paths []string, opts migration.Options) (migration.Result, error) {
		cur := activeReads.Add(1)
		for {
			prev := maxActive.Load()
			if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
				break
			}
		}
		defer activeReads.Add(-1)
		readCalls.Add(1)
		close(readEntered)
		<-readRelease
		return migration.Result{Entries: []migration.Entry{{
			ID:         "s1",
			Name:       "late-host",
			Address:    "late.example",
			User:       "root",
			Port:       22,
			Password:   latePassword,
			PrivateKey: lateKey,
		}}}, nil
	}
	a.readMigration(m, migration.ServerBox, false)
	select {
	case <-readEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("migrationRead did not start")
	}
	a.closeMigration()
	for range 4 {
		a.readMigration(m, migration.ServerBox, false)
	}
	if readCalls.Load() != 1 || maxActive.Load() != 1 || a.migration != nil || a.migrationOpen {
		t.Fatalf("busy read allowed concurrent start: calls=%d maxActive=%d", readCalls.Load(), maxActive.Load())
	}
	close(readRelease)
	pumpServerBoxRead(t, a, pump)
	if a.serverBoxReading.Load() || a.migration != nil || a.migrationOpen {
		t.Fatalf("late read reopened migration: busy=%v open=%v", a.serverBoxReading.Load(), a.migrationOpen)
	}
	if !bytes.Equal(latePassword, make([]byte, len(latePassword))) || !bytes.Equal(lateKey, make([]byte, len(lateKey))) {
		t.Fatal("late discarded result retained secrets")
	}

	// Closing while password decryption is running blocks duplicate submits and discards late secrets.
	kdfEntered := make(chan struct{})
	kdfRelease := make(chan struct{})
	lateKDFSecret := []byte("late-kdf-secret")
	var phase atomic.Int32
	migrationRead = func(source migration.Source, paths []string, opts migration.Options) (migration.Result, error) {
		cur := activeReads.Add(1)
		for {
			prev := maxActive.Load()
			if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
				break
			}
		}
		defer activeReads.Add(-1)
		switch phase.Add(1) {
		case 1:
			return migration.Result{}, migration.ErrNeedPassword
		case 2:
			close(kdfEntered)
			<-kdfRelease
			return migration.Result{Entries: []migration.Entry{{
				ID:       "s2",
				Name:     "late-kdf",
				Address:  "kdf.example",
				User:     "root",
				Port:     22,
				Password: lateKDFSecret,
			}}}, nil
		default:
			return migration.Result{Entries: []migration.Entry{{
				ID:      "s3",
				Name:    "fresh-host",
				Address: "fresh.example",
				User:    "root",
				Port:    22,
			}}}, nil
		}
	}
	a.readMigration(m, migration.ServerBox, false)
	pumpServerBoxRead(t, a, pump)
	if a.migration == nil || !a.migration.needsPassword {
		t.Fatal("password state did not open")
	}
	a.migration.passwordInput = "pw"
	a.submitMigrationPassword(m)
	select {
	case <-kdfEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("password decryption did not start")
	}
	// Duplicate submits while busy do not enqueue work, and Escape/Cancel closes immediately.
	a.migration.passwordInput = "pw2"
	a.submitMigrationPassword(m)
	a.closeMigration()
	for range 3 {
		a.readMigration(m, migration.ServerBox, false)
		a.submitMigrationPassword(m)
	}
	if phase.Load() != 2 || maxActive.Load() != 1 || a.migration != nil || a.migrationOpen {
		t.Fatalf("busy decryption allowed concurrent starts: phase=%d maxActive=%d", phase.Load(), maxActive.Load())
	}
	close(kdfRelease)
	pumpServerBoxRead(t, a, pump)
	if a.serverBoxReading.Load() || a.migration != nil || a.migrationOpen {
		t.Fatalf("late KDF callback reopened migration: busy=%v open=%v", a.serverBoxReading.Load(), a.migrationOpen)
	}
	if !bytes.Equal(lateKDFSecret, make([]byte, len(lateKDFSecret))) {
		t.Fatal("late KDF callback retained secret")
	}

	// After the busy flag clears, a fresh ServerBox form can open cleanly.
	a.readMigration(m, migration.ServerBox, false)
	pumpServerBoxRead(t, a, pump)
	if a.migration == nil || !a.migrationOpen || len(a.migration.rows) != 1 || a.migration.rows[0].name != "fresh-host" {
		t.Fatalf("new ServerBox form failed after late callback: %+v", a.migration)
	}
	a.closeMigration()
	if backend.calls.Load() != 0 || a.store.Len() != 0 {
		t.Fatalf("cancelled flows touched credentials or store: calls=%d hosts=%d", backend.calls.Load(), a.store.Len())
	}
}

func TestMigrationServerBoxKeyPathHintAndRelocation(t *testing.T) {
	backend := &authorizationBackend{Memory: keychain.NewMemory()}
	backend.fail.Store(true)
	a, tt := lockedTestApp(t, backend)

	sharedKey, err := keys.Generate("sb-shared", nil)
	if err != nil {
		t.Fatal(err)
	}
	nonexistentHint := filepath.Join(t.TempDir(), "missing", "id_ed25519")
	const pw = "relocate-pass"
	payload := fmt.Sprintf(`{
  "version": 45,
  "spis": {
    "a-hint": {"name": "hint-host", "tags": ["prod", "extra"], "ssh": {"ip": "10.0.0.1", "port": 22, "user": "ops", "identityFiles": [%q], "jumpIds": ["c-shared-a"]}},
    "b-missing": {"name": "missing-host", "ssh": {"ip": "10.0.0.2", "port": 22, "user": "ops", "keyIds": ["missing-id"], "jumpIds": ["c-shared-a"]}},
    "c-shared-a": {"name": "shared-a", "tags": ["prod", "extra"], "ssh": {"ip": "10.0.0.3", "port": 22, "user": "ops", "keyIds": ["k1"]}},
    "d-shared-b": {"name": "shared-b", "ssh": {"ip": "10.0.0.4", "port": 22, "user": "ops", "keyIds": ["k1"]}}
  },
  "keys": {
    "k1": {"id": "k1", "name": "shared-key", "private_key": %q}
  }
}`, nonexistentHint, string(sharedKey.PEM))
	encPath := filepath.Join(t.TempDir(), "relocate.age")
	if err := os.WriteFile(encPath, encryptServerBoxAge(t, pw, []byte(payload)), 0600); err != nil {
		t.Fatal(err)
	}

	m := locales.In("en")
	a.p.PickFile = func(string, ...string) (string, error) { return encPath, nil }
	a.readMigration(m, migration.ServerBox, false)
	waitFor(t, tt, "ServerBox relocation password prompt", func() bool {
		return a.migration != nil && !a.migration.reading && a.migration.needsPassword
	})
	a.migration.passwordInput = pw
	a.submitMigrationPassword(m)
	waitFor(t, tt, "ServerBox relocation preview", func() bool {
		return a.migration != nil && !a.migration.reading && len(a.migration.rows) == 4
	})

	f := a.migration
	rHint, rMissing, rSharedA, rSharedB := f.rows[0], f.rows[1], f.rows[2], f.rows[3]
	if rHint.entry.KeyPathHint != nonexistentHint || rHint.entry.KeyPath != "" {
		t.Fatalf("KeyPathHint polluted KeyPath: hint=%q path=%q", rHint.entry.KeyPathHint, rHint.entry.KeyPath)
	}
	if !rMissing.hasMissingCredential() || rMissing.entry.KeyPath != "" {
		t.Fatalf("missing-credential diagnostic missing: %+v", rMissing.entry.Issues)
	}
	if len(rSharedA.entry.PrivateKey) == 0 || len(rSharedB.entry.PrivateKey) == 0 {
		t.Fatal("shared private key missing on preview rows")
	}

	// Tip-only or missing-credential rows never trigger file reads or secret store unlock.
	f.saveSecrets = true
	rSharedA.saveSecret = false
	rSharedB.saveSecret = false
	if f.needsSecrets() {
		t.Fatal("KeyPathHint or missing-credential requested secret unlock without local key selection")
	}

	// Opting out of row credentials lets a hint-only host save without touching the hint path or credentials.
	rMissing.selected = false
	rSharedB.selected = false
	rHint.saveSecret = false
	a.startMigrationSave(m)
	waitFor(t, tt, "metadata save without relocated key", func() bool { return a.migration == nil })
	if backend.calls.Load() != 0 || a.store.Len() != 2 {
		t.Fatalf("unexpected credential calls=%d or host count=%d", backend.calls.Load(), a.store.Len())
	}
	for _, h := range a.store.List() {
		if h.Auth != assets.AuthAsk {
			t.Fatalf("metadata-only import saved non-Ask auth: %+v", h)
		}
	}

	// Re-open preview cleanly (new TestApp store) to verify relocation and shared-slice lifecycle.
	a2, tt2 := newTestApp(t)
	a2.p.PickFile = func(string, ...string) (string, error) { return encPath, nil }
	a2.readMigration(m, migration.ServerBox, false)
	waitFor(t, tt2, "second password prompt", func() bool {
		return a2.migration != nil && !a2.migration.reading && a2.migration.needsPassword
	})
	a2.migration.passwordInput = pw
	a2.submitMigrationPassword(m)
	waitFor(t, tt2, "second preview", func() bool {
		return a2.migration != nil && !a2.migration.reading && len(a2.migration.rows) == 4
	})
	f2 := a2.migration
	f2.saveSecrets = true
	rHint, rMissing, rSharedA, rSharedB = f2.rows[0], f2.rows[1], f2.rows[2], f2.rows[3]

	sharedSlice := rSharedA.entry.PrivateKey
	origShared := slices.Clone(sharedSlice)
	oldPassSlice := []byte("old-passphrase")
	rSharedA.entry.Passphrase = oldPassSlice
	rSharedA.pass = "typed-pass"

	// Cancel and error preserve the row as-is.
	a2.p.PickFile = func(string, ...string) (string, error) { return "", nil }
	a2.pickMigrationKey(m, f2, func(path string) { f2.relocateRowKey(rSharedA, path) })
	tt2.Frame()
	if rSharedA.entry.KeyPath != "" || !bytes.Equal(rSharedA.entry.PrivateKey, origShared) || rSharedA.entry.ManagedKeyID != "k1" || rSharedA.pass != "typed-pass" || string(rSharedA.entry.Passphrase) != "old-passphrase" {
		t.Fatal("cancelled relocation altered row state")
	}

	a2.p.PickFile = func(string, ...string) (string, error) { return "", errors.New("dialog failed") }
	a2.pickMigrationKey(m, f2, func(path string) { f2.relocateRowKey(rMissing, path) })
	waitFor(t, tt2, "relocation error", func() bool { return f2.err == m.MigrationKeyError() })
	if !rMissing.hasMissingCredential() || rMissing.entry.KeyPath != "" {
		t.Fatal("failed relocation cleared missing-credential diagnostic")
	}

	// Relocating hint row clears KeyPathHint while preserving Jumps and other diagnostics.
	localHintKey := filepath.Join(t.TempDir(), "local_hint")
	a2.p.PickFile = func(string, ...string) (string, error) { return localHintKey, nil }
	a2.pickMigrationKey(m, f2, func(path string) {
		if f2.err == m.MigrationKeyError() {
			f2.err = ""
		}
		f2.relocateRowKey(rHint, path)
	})
	waitFor(t, tt2, "hint relocated", func() bool { return rHint.entry.KeyPath == localHintKey })
	if rHint.entry.KeyPathHint != "" || len(rHint.entry.Jumps) != 1 || !slices.ContainsFunc(rHint.entry.Issues, func(i migration.Issue) bool { return i.Code == "unsupported-field" && i.Field == "tags" }) || f2.err != "" {
		t.Fatalf("hint relocation corrupted row state: hint=%q jumps=%v issues=%v err=%q", rHint.entry.KeyPathHint, rHint.entry.Jumps, rHint.entry.Issues, f2.err)
	}

	// Relocating missing-credential row removes only missing-credential and preserves Jumps.
	localMissingKey := filepath.Join(t.TempDir(), "local_missing")
	a2.p.PickFile = func(string, ...string) (string, error) { return localMissingKey, nil }
	a2.pickMigrationKey(m, f2, func(path string) { f2.relocateRowKey(rMissing, path) })
	waitFor(t, tt2, "missing relocated", func() bool { return rMissing.entry.KeyPath == localMissingKey })
	if rMissing.hasMissingCredential() || len(rMissing.entry.Jumps) != 1 {
		t.Fatalf("missing-credential relocation failed: issues=%v jumps=%v", rMissing.entry.Issues, rMissing.entry.Jumps)
	}

	// Relocating one row sharing a source key detaches its slice without clearing bytes for the sibling row.
	localSharedA := filepath.Join(t.TempDir(), "local_shared_a")
	a2.p.PickFile = func(string, ...string) (string, error) { return localSharedA, nil }
	a2.pickMigrationKey(m, f2, func(path string) { f2.relocateRowKey(rSharedA, path) })
	waitFor(t, tt2, "shared-a relocated", func() bool { return rSharedA.entry.KeyPath == localSharedA })
	if rSharedA.entry.PrivateKey != nil || rSharedA.entry.ManagedKeyID != "" || rSharedA.entry.KeyName != "" || rSharedA.entry.KeyPathHint != "" || rSharedA.pass != "" || rSharedA.entry.Passphrase != nil {
		t.Fatal("shared-a relocation retained old source key fields or passphrase")
	}
	if !bytes.Equal(oldPassSlice, make([]byte, len(oldPassSlice))) {
		t.Fatal("old passphrase slice was not wiped on relocation")
	}
	if !slices.ContainsFunc(rSharedA.entry.Issues, func(i migration.Issue) bool { return i.Code == "unsupported-field" && i.Field == "tags" }) {
		t.Fatal("shared-a relocation dropped unrelated diagnostic")
	}
	if rSharedB.entry.ManagedKeyID != "k1" || rSharedB.entry.KeyName != "shared-key" || !bytes.Equal(rSharedB.entry.PrivateKey, origShared) || !bytes.Equal(sharedSlice, origShared) {
		t.Fatal("sibling row sharing the source private key was modified or cleared")
	}

	// Relocating the sibling row too detaches the last reference, and destroying the draft zeroes the shared bytes.
	localSharedB := filepath.Join(t.TempDir(), "local_shared_b")
	a2.p.PickFile = func(string, ...string) (string, error) { return localSharedB, nil }
	a2.pickMigrationKey(m, f2, func(path string) { f2.relocateRowKey(rSharedB, path) })
	waitFor(t, tt2, "shared-b relocated", func() bool { return rSharedB.entry.KeyPath == localSharedB })
	if !bytes.Equal(sharedSlice, origShared) {
		t.Fatal("shared key bytes were cleared before batch destruction")
	}
	a2.closeMigration()
	if !bytes.Equal(sharedSlice, make([]byte, len(sharedSlice))) {
		t.Fatal("shared key bytes were not zeroed when the migration draft closed")
	}
}

// pumpServerBoxRead runs UI callbacks until the ServerBox read finishes; other
// startup work may post callbacks before it.
func pumpServerBoxRead(t *testing.T, a *App, pump *dispatchPump) {
	t.Helper()
	for a.serverBoxReading.Load() {
		pump.next(t)
	}
}
