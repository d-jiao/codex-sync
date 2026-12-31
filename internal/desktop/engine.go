package desktop

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// macApp is the ChatGPT desktop app on macOS.
const macApp = "/Applications/ChatGPT.app"

// macEngines are the places inside the app where releases have kept the engine,
// newest first. The app's engine is preferred over a `codex` on PATH because
// the databases must be written by the same engine version the app runs, and
// because an older engine silently skips sessions written by a newer one.
var macEngines = []string{
	"Contents/Resources/codex-cli/bin/codex",
	"Contents/Resources/codex",
}

// EngineEnv names the environment variable that overrides the engine binary.
const EngineEnv = "CODEX_BIN"

// ResolveEngine picks the engine binary: the explicit flag value, then $CODEX_BIN,
// then the ChatGPT app's bundled engine when installed, else `codex` on PATH.
// It fails when the app is installed but its engine is not where any known
// release keeps it: falling back to another engine then would look like success
// while leaving sessions out.
func ResolveEngine(flag string) (string, error) {
	env := os.Getenv(EngineEnv)
	if flag != "" || env != "" {
		return resolveEngine(flag, env, ""), nil
	}
	if runtime.GOOS == "darwin" {
		app, err := macAppEngine(macApp)
		return resolveEngine("", "", app), err
	}
	return resolveEngine("", "", appEngine()), nil
}

// macAppEngine finds the engine inside the app bundle. It returns "" when the
// app is not installed.
func macAppEngine(app string) (string, error) {
	for _, rel := range macEngines {
		p := filepath.Join(app, rel)
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	if _, err := os.Stat(app); err != nil {
		return "", nil
	}
	return "", fmt.Errorf("cannot find the engine inside %s; this version of the app may keep it elsewhere. "+
		"Pass its path with --codex-bin, or update codex-sync", app)
}

// appEngine returns the path of the Windows app's engine, or "" when unknown.
func appEngine() string {
	if runtime.GOOS != "windows" {
		return ""
	}
	// The app itself honors this override.
	if p := os.Getenv("CODEX_CLI_PATH"); p != "" {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return windowsAppEngine(os.Getenv("LOCALAPPDATA"))
}

// windowsAppEngine finds the engine of the Microsoft Store app. The copy inside
// the package cannot be started from outside it, so the app copies it to
// %LOCALAPPDATA%\OpenAI\Codex\bin, directly or in a directory per build. The
// newest one is what the app last ran.
func windowsAppEngine(localAppData string) string {
	if localAppData == "" {
		return ""
	}
	bin := filepath.Join(localAppData, "OpenAI", "Codex", "bin")
	candidates := []string{filepath.Join(bin, "codex.exe")}
	entries, _ := os.ReadDir(bin)
	for _, e := range entries {
		// .staging-* holds a copy in progress.
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			candidates = append(candidates, filepath.Join(bin, e.Name(), "codex.exe"))
		}
	}
	var newest string
	var at time.Time
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() && (newest == "" || info.ModTime().After(at)) {
			newest, at = c, info.ModTime()
		}
	}
	return newest
}

func resolveEngine(flag, env, app string) string {
	switch {
	case flag != "":
		return flag
	case env != "":
		return env
	}
	if _, err := os.Stat(app); err == nil {
		return app
	}
	return "codex"
}
