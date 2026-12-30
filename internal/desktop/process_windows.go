package desktop

import (
	"errors"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// runningCodexProcesses lists the processes that hold the databases open, as
// "PID name". As on macOS, only our own PID is left out.
func runningCodexProcesses() ([]string, error) {
	return processesMatching(isCodexImage)
}

func processesMatching(match func(name string) bool) ([]string, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("list processes: %w", err)
	}
	defer func() { _ = windows.CloseHandle(snapshot) }()

	var procs []string
	entry := windows.ProcessEntry32{}
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		name := windows.UTF16ToString(entry.ExeFile[:])
		if int(entry.ProcessID) != os.Getpid() && match(name) {
			procs = append(procs, fmt.Sprintf("%d %s", entry.ProcessID, name))
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, fmt.Errorf("list processes: %w", err)
	}
	return procs, nil
}
