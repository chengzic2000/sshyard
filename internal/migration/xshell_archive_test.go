package migration

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/unicode"
)

type xshellArchiveEntry struct {
	name string
	data []byte
}

func writeXshellArchive(t *testing.T, filename string, entries []xshellArchiveEntry) string {
	t.Helper()
	var data bytes.Buffer
	z := zip.NewWriter(&data)
	for _, entry := range entries {
		w, err := z.Create(entry.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(entry.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return filename
}

func TestXshellArchiveRead(t *testing.T) {
	dir := t.TempDir()
	nested := filepath.Join(dir, "imported")
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatal(err)
	}
	text := "[SessionInfo]\nVersion=8.1\n[CONNECTION]\nProtocol=SSH\nHost=example.org\nPort=2201\n[CONNECTION:AUTHENTICATION]\nUserName=alice\nUserKey=keys/id.key\nPassword=opaque-ciphertext\nPassphrase=opaque-ciphertext"
	utf16, err := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().Bytes([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	filename := writeXshellArchive(t, filepath.Join(nested, "backup.XTS"), []xshellArchiveEntry{
		{"Xshell/", nil},
		{"Xshell/生产/数据库.XSH", utf16},
		{"Xshell/root.xsh", []byte(strings.ReplaceAll(text, "example.org", "root.example"))},
		{"Xshell/telnet.xsh", []byte("[CONNECTION]\nProtocol=TELNET\nHost=telnet.example")},
		{"Xftp/settings.xfs", []byte("not a session")},
		{"Xshell/settings.ini", []byte("not a session")},
	})
	r, err := Read(Xshell, []string{dir, filename}, Options{})
	if err != nil || len(r.Entries) != 2 {
		t.Fatalf("entries=%d error=%v", len(r.Entries), err)
	}
	e := r.Entries[0]
	if e.Name != "数据库" || e.Group != "imported/生产" || e.Address != "example.org" || e.Port != 2201 || e.User != "alice" {
		t.Fatalf("connection or group not preserved: %#v", e)
	}
	if e.KeyPath != "" || e.KeyPathHint != "keys/id.key" || len(e.Password) != 0 || len(e.Passphrase) != 0 || len(e.PrivateKey) != 0 {
		t.Fatal("archive key path became a local file or encrypted secrets were imported")
	}
	if !hasIssue(e.Issues, "encrypted-secret", "Password") || !hasIssue(e.Issues, "encrypted-secret", "Passphrase") {
		t.Fatal("encrypted secret warnings missing")
	}
	if r.Entries[1].Name != "root" || r.Entries[1].Group != "imported" || len(r.Issues) != 1 || r.Issues[0].Code != "unsupported-protocol" {
		t.Fatal("root group or non-SSH diagnostic lost")
	}
	items, err := os.ReadDir(nested)
	if err != nil || len(items) != 1 {
		t.Fatal("archive was extracted beside its source")
	}
}

func TestXshellArchiveLegacyEncoding(t *testing.T) {
	text := "[CONNECTION]\nProtocol=SSH\nHost=example.org\n[CONNECTION:AUTHENTICATION]\nUserName=运维"
	data, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	filename := writeXshellArchive(t, filepath.Join(t.TempDir(), "backup.xts"), []xshellArchiveEntry{{"Xshell/主机.xsh", data}})
	r, err := Read(Xshell, []string{filename}, Options{Encoding: GB18030})
	if err != nil || len(r.Entries) != 1 || r.Entries[0].User != "运维" || r.Encoding != GB18030 {
		t.Fatalf("legacy decoding failed: %v", err)
	}
	if r, err := Read(Xshell, []string{filename}, Options{Encoding: "invalid"}); !errors.Is(err, ErrFormat) || len(r.Entries) != 0 {
		t.Fatal("invalid encoding did not reject the archive")
	}
}

func TestXshellSessionRead(t *testing.T) {
	dir := t.TempDir()
	nested := filepath.Join(dir, "team")
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(nested, "node.xsh")
	if err := os.WriteFile(filename, []byte("[CONNECTION]\nProtocol=SSH\nHost=example.org\n[CONNECTION:AUTHENTICATION]\nUserKey=id.key"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := Read(Xshell, []string{dir, filename}, Options{})
	if err != nil || len(r.Entries) != 1 {
		t.Fatalf("standalone session import failed: %v", err)
	}
	e := r.Entries[0]
	if e.Name != "node" || e.Group != "team" || e.Port != 22 || e.KeyPath != filepath.Join(nested, "id.key") || e.KeyPathHint != "" {
		t.Fatalf("standalone session behavior changed: %#v", e)
	}
}

func TestXshellArchiveFailures(t *testing.T) {
	valid := []byte("[CONNECTION]\nProtocol=SSH\nHost=example.org")
	for _, tc := range []struct {
		name    string
		entries []xshellArchiveEntry
		want    error
	}{
		{"empty", nil, ErrNoEntries},
		{"other-files", []xshellArchiveEntry{{"Xftp/session.xfs", []byte("ignored")}}, ErrNoEntries},
		{"damaged-session", []xshellArchiveEntry{{"Xshell/valid.xsh", valid}, {"Xshell/broken.xsh", []byte("broken")}}, ErrFormat},
		{"parent-path", []xshellArchiveEntry{{"../node.xsh", valid}}, ErrFormat},
		{"absolute-path", []xshellArchiveEntry{{"/node.xsh", valid}}, ErrFormat},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filename := writeXshellArchive(t, filepath.Join(t.TempDir(), "backup.xts"), tc.entries)
			r, err := Read(Xshell, []string{filename}, Options{})
			if !errors.Is(err, tc.want) || len(r.Entries) != 0 {
				t.Fatalf("partial import or wrong error: entries=%d err=%v", len(r.Entries), err)
			}
		})
	}
	filename := filepath.Join(t.TempDir(), "broken.xts")
	if err := os.WriteFile(filename, []byte("not a ZIP"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(Xshell, []string{filename}, Options{}); !errors.Is(err, ErrFormat) {
		t.Fatalf("invalid ZIP accepted: %v", err)
	}
	// Corrupt a stored member while leaving the directory intact, so the
	// checksum failure is encountered during session reading.
	var data bytes.Buffer
	z := zip.NewWriter(&data)
	w, err := z.CreateHeader(&zip.FileHeader{Name: "Xshell/node.xsh", Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(valid); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	corrupt := data.Bytes()
	corrupt[bytes.Index(corrupt, valid)] ^= 1
	if err := os.WriteFile(filename, corrupt, 0600); err != nil {
		t.Fatal(err)
	}
	if r, err := Read(Xshell, []string{filename}, Options{}); !errors.Is(err, ErrFormat) || len(r.Entries) != 0 {
		t.Fatal("checksum failure was ignored")
	}
}

func TestXshellArchiveLimits(t *testing.T) {
	t.Run("expanded-bytes", func(t *testing.T) {
		filename := filepath.Join(t.TempDir(), "backup.xts")
		f, err := os.Create(filename)
		if err != nil {
			t.Fatal(err)
		}
		z := zip.NewWriter(f)
		w, err := z.Create("Xshell/large.xsh")
		if err != nil {
			t.Fatal(err)
		}
		chunk := bytes.Repeat([]byte(" "), 1<<20)
		for i := int64(0); i <= MaxBytes/int64(len(chunk)); i++ {
			if _, err := w.Write(chunk); err != nil {
				t.Fatal(err)
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := Read(Xshell, []string{filename}, Options{}); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("decompression size limit missed: %v", err)
		}
	})
	t.Run("file-count", func(t *testing.T) {
		entries := make([]xshellArchiveEntry, MaxFiles+1)
		for i := range entries {
			entries[i].name = "Xshell/" + strconv.Itoa(i) + ".xsh"
		}
		filename := writeXshellArchive(t, filepath.Join(t.TempDir(), "backup.xts"), entries)
		if _, err := Read(Xshell, []string{filename}, Options{}); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("archive file limit missed: %v", err)
		}
	})
	t.Run("combined-files", func(t *testing.T) {
		dir := t.TempDir()
		entries := make([]xshellArchiveEntry, MaxFiles/2+1)
		for i := range entries {
			entries[i] = xshellArchiveEntry{strconv.Itoa(i) + ".xsh", []byte("[CONNECTION]\nProtocol=SSH\nHost=example.org")}
		}
		one := writeXshellArchive(t, filepath.Join(dir, "one.xts"), entries)
		two := writeXshellArchive(t, filepath.Join(dir, "two.xts"), entries)
		if r, err := Read(Xshell, []string{one, two}, Options{}); !errors.Is(err, ErrTooLarge) || len(r.Entries) != 0 {
			t.Fatal("combined archive limit returned partial entries")
		}
	})
}
