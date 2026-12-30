package desktop

import "strings"

// isCodexImage reports whether a Windows executable name belongs to a program
// that holds the databases: the desktop app (ChatGPT.exe, formerly Codex.exe)
// or a codex engine or CLI. Windows file names are case-insensitive.
func isCodexImage(name string) bool {
	switch strings.ToLower(name) {
	case "codex.exe", "chatgpt.exe":
		return true
	}
	return false
}
