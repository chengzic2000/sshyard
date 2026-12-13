package sftpsvc

import "testing"

func TestExpandWindowsDriveShorthand(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
		ok   bool
	}{
		{"c:", `C:\`, true},
		{"D:", `D:\`, true},
		{"z:", `Z:\`, true},
		{`D:\`, "", false},
		{"D:/", "", false},
		{"1:", "", false},
		{"", "", false},
		{"C:foo", "", false},
		{"/tmp", "", false},
	} {
		got, ok := ExpandWindowsDriveShorthand(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("ExpandWindowsDriveShorthand(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestDriveDisplayName(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
	}{
		{`C:\`, "C:"},
		{`D:/`, "D:"},
		{`\\server\share\`, `\\server\share`},
		{"/", "/"},
		{"", ""},
	} {
		if got := DriveDisplayName(tc.in); got != tc.want {
			t.Errorf("DriveDisplayName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestMergeDriveDetails(t *testing.T) {
	base := []Drive{
		{Root: `C:\`, Name: "C:", Kind: DriveFixed},
		{Root: `D:\`, Name: "D:", Kind: DriveRemovable},
		{Root: `E:\`, Name: "E:", Kind: DriveRemote},
	}
	cached := []Drive{
		{Root: `c:\`, Name: "C:", Label: "Windows", Kind: DriveFixed, Free: 100, Total: 500, HasSpace: true},
		// Kind changed (e.g. letter reassigned): stale detail should not carry over.
		{Root: `D:\`, Name: "D:", Label: "OldDisk", Kind: DriveFixed, Free: 50, Total: 200, HasSpace: true},
		{Root: `Z:\`, Name: "Z:", Label: "Removed", Kind: DriveRemote, Free: 10, Total: 20, HasSpace: true},
	}
	got := MergeDriveDetails(base, cached)
	if len(got) != 3 {
		t.Fatalf("len = %d, want 3", len(got))
	}
	if got[0].Label != "Windows" || !got[0].HasSpace || got[0].Free != 100 || got[0].Total != 500 {
		t.Errorf("C: = %+v", got[0])
	}
	if got[1].Label != "" || got[1].HasSpace {
		t.Errorf("D: carried over stale details across kind change: %+v", got[1])
	}
	if got[2].Root != `E:\` || got[2].Label != "" || got[2].HasSpace {
		t.Errorf("E: = %+v", got[2])
	}
}
