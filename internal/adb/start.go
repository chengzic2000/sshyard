package adb

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

// runStartServer starts the server with the adb tool, which returns once
// the server listens.
func runStartServer(ctx context.Context) error {
	path, err := findADB()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, path, "start-server")
	// The server outlives the tool: its output goes nowhere, so that
	// nothing waits on a pipe it holds.
	hideWindow(cmd)
	if err := cmd.Run(); err != nil {
		return errors.Join(ErrNoServer, err)
	}
	return nil
}

// findADB finds the adb tool: on the PATH, in the SDK the environment
// names, or where Android Studio and the package managers put it. An app
// started from the Finder or a desktop menu has no shell's PATH, so the
// usual folders are looked in too.
func findADB() (string, error) {
	name := "adb"
	if runtime.GOOS == "windows" {
		name = "adb.exe"
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	for _, dir := range adbDirs() {
		p := filepath.Join(dir, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p, nil
		}
	}
	return "", ErrNoADB
}

// adbDirs are the folders the adb tool is usually in.
func adbDirs() []string {
	var dirs []string
	for _, env := range []string{"ANDROID_HOME", "ANDROID_SDK_ROOT"} {
		if v := os.Getenv(env); v != "" {
			dirs = append(dirs, filepath.Join(v, "platform-tools"))
		}
	}
	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "windows":
		if v := os.Getenv("LOCALAPPDATA"); v != "" {
			dirs = append(dirs, filepath.Join(v, "Android", "Sdk", "platform-tools"))
		}
		if home != "" {
			dirs = append(dirs, filepath.Join(home, "scoop", "shims"))
		}
		if v := os.Getenv("ProgramData"); v != "" {
			dirs = append(dirs, filepath.Join(v, "chocolatey", "bin"))
		}
	case "darwin":
		if home != "" {
			dirs = append(dirs, filepath.Join(home, "Library", "Android", "sdk", "platform-tools"))
		}
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin")
	default:
		if home != "" {
			dirs = append(dirs, filepath.Join(home, "Android", "Sdk", "platform-tools"))
		}
		dirs = append(dirs, "/usr/bin", "/usr/local/bin", "/snap/bin")
	}
	return dirs
}
