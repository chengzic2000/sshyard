package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Licoy/sshyard/internal/sftpsvc"
	"github.com/Licoy/sshyard/locales"
)

func TestOlderConflictDecisions(t *testing.T) {
	older := sftpsvc.Stamp{Exists: true, Size: 10, ModTime: time.Unix(100, 0)}
	newer := sftpsvc.Stamp{Exists: true, Size: 10, ModTime: time.Unix(110, 0)}
	conflict := sftpsvc.Item{Exists: true, Source: older, Target: older}
	conflict.Target.Size++
	items := []sftpsvc.Item{
		{Exists: true, Source: newer, Target: older}, {Exists: true, Source: newer, Target: newer},
		conflict, {Exists: true, Source: older, Target: newer}, {Exists: true, Source: newer, Target: older},
		{Exists: true, Source: newer, Target: sftpsvc.Stamp{Exists: true}},
	}
	for _, dir := range []sftpsvc.Direction{sftpsvc.Upload, sftpsvc.Download} {
		a, cn := &App{}, &conn{fs: newFilesState(nil)}
		k := &conflictAsk{dir: dir, items: items, choice: make([]resolution, len(items)), all: true}
		a.answerConflict(cn, k, resOlder)
		if k.at != 2 || !k.smart || k.all || k.canUseOlder() || cn.fs.conflict != k {
			t.Fatalf("ambiguous time was not left for manual resolution: %+v", k)
		}
		a.answerConflict(cn, k, resOverwrite)
		if k.at != 5 || k.canUseOlder() || !slices.Equal(k.choice[:5], []resolution{resOlder, resSkip, resOverwrite, resSkip, resOlder}) {
			t.Fatalf("manual answer replaced the policy: %+v", k)
		}
		if len(cn.fs.transfers.List()) != 0 {
			t.Fatal("a partially answered batch was queued")
		}
	}
	relay := &conflictAsk{dir: sftpsvc.Relay, items: items}
	if relay.canUseOlder() {
		t.Fatal("relay offered a one-way timestamp decision")
	}
}

func TestOlderConflictManualFirstAndSingle(t *testing.T) {
	a, cn := &App{}, &conn{fs: newFilesState(nil)}
	dst := sftpsvc.Stamp{Exists: true, ModTime: time.Unix(100, 0)}
	unknown := sftpsvc.Item{Exists: true, Source: sftpsvc.Stamp{Exists: true}, Target: dst}
	newer := sftpsvc.Item{Exists: true, Source: sftpsvc.Stamp{Exists: true, ModTime: time.Unix(110, 0)}, Target: dst}
	items := []sftpsvc.Item{unknown, newer, newer, unknown}
	k := &conflictAsk{items: items, choice: make([]resolution, len(items)), all: true}
	k.startOlder()
	a.answerConflict(cn, k, resRename)
	if k.at != 3 || !slices.Equal(k.choice[:3], []resolution{resRename, resOlder, resOlder}) || k.checked(0) {
		t.Fatalf("first manual answer: %+v", k)
	}
	single := &conflictAsk{items: items[1:], choice: make([]resolution, 3)}
	a.answerConflict(cn, single, resOlder)
	if single.at != 1 || single.smart || single.choice[0] != resOlder || !single.checked(0) {
		t.Fatalf("single answer changed multiple decisions: %+v", single)
	}
}

func TestOlderConflictQueue(t *testing.T) {
	for _, dir := range []sftpsvc.Direction{sftpsvc.Upload, sftpsvc.Download} {
		t.Run(map[sftpsvc.Direction]string{sftpsvc.Upload: "upload", sftpsvc.Download: "download"}[dir], func(t *testing.T) {
			a, cn, pump := comparisonPane(t)
			fs := cn.fs
			src, dst := fs.local.dir, fs.remote.dir
			if dir == sftpsvc.Download {
				src, dst = dst, src
			}
			var paths []string
			for i, name := range []string{"older", "newer", "changed"} {
				p := filepath.Join(src, name)
				paths = append(paths, p)
				write(t, p, "from")
				write(t, filepath.Join(dst, name), "dest")
				mod := time.Now().Add(time.Hour)
				if i == 1 {
					mod = time.Now().Add(-time.Hour)
				}
				if err := os.Chtimes(p, mod, mod); err != nil {
					t.Fatal(err)
				}
			}
			a.plan(cn, nil, dir, paths, dst)
			pump.next(t)
			if fs.conflict == nil {
				t.Fatalf("missing question: %s %s", fs.remote.err, fs.local.err)
			}
			write(t, filepath.Join(dst, "changed"), "changed after planning")
			fs.conflict.all = true
			a.answerConflict(cn, fs.conflict, resOlder)
			pump.next(t)
			fs.transfers.Wait()
			trs := fs.transfers.List()
			if len(trs) != 2 || trs[0].Dir != dir || trs[1].Dir != dir || trs[0].State != sftpsvc.Done ||
				!errors.Is(trs[1].Err, sftpsvc.ErrPlanChanged) {
				t.Fatalf("older queue: %+v", trs)
			}
			if read(filepath.Join(dst, "older")) != "from" || read(filepath.Join(dst, "newer")) != "dest" ||
				read(filepath.Join(dst, "changed")) != "changed after planning" || read(filepath.Join(src, "newer")) != "from" {
				t.Fatal("wrote an unexpected file or reversed the transfer")
			}
		})
	}
}

func TestComparePlanErrors(t *testing.T) {
	m := locales.In("zh-Hans")
	if got := securityText(m, "sftp: "+sftpsvc.ErrPlanChanged.Error()); got != m.ErrPlanChanged() {
		t.Errorf("repeated prefix: %q", got)
	}
	for err, want := range map[error]string{
		sftpsvc.ErrPlanChanged: m.ErrPlanChanged(), sftpsvc.ErrPlanLoop: m.ErrPlanLoop(),
		sftpsvc.ErrPlanTooDeep: m.ErrPlanTooDeep(), sftpsvc.ErrPlanTooLarge: m.ErrPlanTooLarge(),
	} {
		if got := securityErrorText(m, fmt.Errorf("wrapped: %w", err)); got != want || securityText(m, err.Error()) != want {
			t.Errorf("%v: %q, want %q", err, got, want)
		}
	}
}
