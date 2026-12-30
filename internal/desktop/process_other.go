//go:build !windows

package desktop

import (
	"fmt"
	"os"
	"os/exec"
)

// runningCodexProcesses lists the processes that hold the databases open.
//
// ps reports the executable path without arguments, which matters twice: a
// bundle path containing spaces (/Applications/Chat GPT.app/…) is still matched
// correctly, and a shell or editor that merely mentions the engine path in its
// arguments is not matched at all. -ww keeps ps from truncating long paths.
// Our own ancestors are included on purpose — a Codex session running
// codex-sync must not hide the very engine holding the databases — so only our
// own PID is dropped. No match is not an error.
func runningCodexProcesses() ([]string, error) {
	out, err := exec.Command("ps", "-axww", "-o", "pid=,comm=").Output()
	if err != nil {
		return nil, fmt.Errorf("ps: %w", err)
	}
	return parseProcessLines(string(out), os.Getpid()), nil
}
