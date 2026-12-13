package app

import (
	"os"
	"path/filepath"
)

// downloadsDir resolves the shared starting folder for downloads.
func (a *App) downloadsDir() string {
	if dir := a.settings.DownloadDir; isDownloadDir(dir) {
		return dir
	}
	var systemDir string
	if a.p.HomeDir == "" {
		systemDir = systemDownloadsDir()
	}
	return defaultDownloadsDir(a.localHome(), systemDir)
}

// termXferDownloadsDir resolves the default folder for terminal sz and tsz
// downloads: the terminal-specific override when valid, else downloadsDir.
func (a *App) termXferDownloadsDir() string {
	if dir := a.settings.TerminalTransfer.DownloadDir; isDownloadDir(dir) {
		return dir
	}
	return a.downloadsDir()
}

func defaultDownloadsDir(home, systemDir string) string {
	if isDownloadDir(systemDir) {
		return systemDir
	}
	if !filepath.IsAbs(home) {
		return ""
	}
	if dir := filepath.Join(home, "Downloads"); isDownloadDir(dir) {
		return dir
	}
	return home
}

func isDownloadDir(dir string) bool {
	if !filepath.IsAbs(dir) {
		return false
	}
	fi, err := os.Stat(dir)
	return err == nil && fi.IsDir()
}
