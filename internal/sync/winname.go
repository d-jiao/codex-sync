package sync

import (
	"fmt"
	"strings"
)

// windowsReservedNames are device names Windows resolves in any directory, with
// or without an extension.
var windowsReservedNames = map[string]bool{
	"con": true, "prn": true, "aux": true, "nul": true, "conin$": true, "conout$": true,
	"com1": true, "com2": true, "com3": true, "com4": true, "com5": true, "com6": true, "com7": true, "com8": true, "com9": true,
	"lpt1": true, "lpt2": true, "lpt3": true, "lpt4": true, "lpt5": true, "lpt6": true, "lpt7": true, "lpt8": true, "lpt9": true,
}

// checkWindowsName rejects a slash-separated relative path that is legal on
// macOS or Linux but that Windows would store under another name or somewhere
// else entirely: "a:b" is an alternate data stream of a, "a\b" is a file in
// directory a, a trailing dot or space is dropped, and NUL is a device.
func checkWindowsName(rel string) error {
	for _, part := range strings.Split(rel, "/") {
		if part == "" || part == "." || part == ".." {
			continue // safeLocalPath handles these
		}
		base, _, _ := strings.Cut(part, ".")
		reserved := windowsReservedNames[strings.ToLower(strings.TrimRight(base, " "))]
		invalid := strings.IndexFunc(part, func(r rune) bool { return r < 0x20 || strings.ContainsRune(`<>:"\|?*`, r) }) >= 0
		if reserved || invalid || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return fmt.Errorf("%q is not a valid file name on Windows; rename it on the other device or skip it here with 'codex-sync paths exclude'", rel)
		}
	}
	return nil
}
