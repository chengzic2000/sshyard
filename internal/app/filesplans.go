package app

import (
	"path"

	"github.com/Licoy/sshyard/internal/settings"
	"github.com/Licoy/sshyard/internal/sftpsvc"
)

func (fs *filesState) clearPlanSkips(ask *conflictAsk) {
	if ask.compared != nil {
		return
	}
	if ask.dir == sftpsvc.Upload {
		fs.uploadSkipped = nil
	} else {
		fs.skipped = nil
	}
}

// A mixed comparison plan and a one-way plan share the same destination
// policy. An approval for one directory does not extend to its children.
func (a *App) checkUnsafeDst(cn *conn, ask *conflictAsk, dirs []string) {
	fs := cn.fs
	policy := a.settings.EffectiveUnsafeUploadDir()
	switch {
	case ask.dir == sftpsvc.Download:
	case policy == settings.UnsafeUploadAllow:
		ask.allowAllUnsafe = true
	case len(dirs) > 0 && policy == settings.UnsafeUploadDeny:
		fs.clearPlanSkips(ask)
		a.filesErr(cn, true, sftpsvc.ErrUnsafeDestination)
		return
	case len(dirs) > 0:
		var need []string
		ask.allowUnsafeDirs = map[string]bool{}
		for _, d := range dirs {
			if fs.trustedUnsafeDirs[d] {
				ask.allowUnsafeDirs[d] = true
			} else {
				need = append(need, d)
			}
		}
		if len(need) > 0 {
			fs.unsafeDst, fs.unsafeDstOpen = &unsafeDstAsk{ask: ask, dirs: need}, true
			return
		}
	}
	a.finishPlan(cn, ask)
}

func (k *conflictAsk) allowsUnsafe(dst string) bool {
	return k.allowAllUnsafe || k.allowUnsafeDirs[path.Dir(dst)]
}

func (a *App) finishPlan(cn *conn, ask *conflictAsk) {
	if ask.compared != nil {
		a.enqueueCompared(cn, ask)
		return
	}
	a.resolveConflicts(cn, ask)
}

// olderChoice compares source to destination, independent of which one is
// local. An ambiguous pair still needs an explicit answer.
func (k *conflictAsk) olderChoice() (resolution, bool) {
	if k.dir == sftpsvc.Relay {
		return 0, false
	}
	it := k.items[k.at]
	switch sftpsvc.CompareStamps(it.Source, it.Target) {
	case sftpsvc.DiffLeftNewer:
		return resOlder, true
	case sftpsvc.DiffSame, sftpsvc.DiffRightNewer:
		return resSkip, true
	}
	return 0, false
}

func (k *conflictAsk) canUseOlder() bool {
	_, ok := k.olderChoice()
	return ok
}

// When the first pair itself is ambiguous the user may still request the
// smart policy for later files without answering the current question.
func (k *conflictAsk) startOlder() {
	k.smart, k.all = true, false
}

func (a *App) answerConflict(cn *conn, ask *conflictAsk, r resolution) {
	if r == resOlder {
		choice, ok := ask.olderChoice()
		if !ok {
			return
		}
		r = choice
		if ask.all {
			ask.startOlder()
		}
	}
	ask.choice[ask.at], ask.last = r, r
	ask.at++
	a.resolveConflicts(cn, ask)
}

// The smart policy outlives each manual answer. In particular a manual
// Replace must not become Replace All for the rest of the batch.
func (a *App) resolveConflicts(cn *conn, ask *conflictAsk) {
	for ; ask.at < len(ask.items); ask.at++ {
		it := ask.items[ask.at]
		if it.IsDir || !it.Exists {
			continue
		}
		if ask.smart {
			if choice, ok := ask.olderChoice(); ok {
				ask.choice[ask.at] = choice
				continue
			}
		} else if ask.all {
			ask.choice[ask.at] = ask.last
			continue
		}
		cn.fs.conflict, cn.fs.conflictOpen = ask, true
		return
	}
	cn.fs.conflict, cn.fs.conflictOpen = nil, false
	a.enqueue(cn, ask)
}

// A smart batch also protects a previously missing destination that may
// have appeared since planning. Keep Both deliberately uses another path.
func (k *conflictAsk) checked(i int) bool {
	if k.choice[i] == resOlder {
		return true
	}
	it := k.items[i]
	return k.smart && k.choice[i] == resOverwrite &&
		sftpsvc.CompareStamps(it.Source, it.Target) != sftpsvc.DiffBlocked
}
