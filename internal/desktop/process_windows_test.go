package desktop

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"
)

func TestProcessesMatchingFindsARunningProcess(t *testing.T) {
	cmd := exec.Command("ping", "-n", "30", "127.0.0.1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()

	procs, err := processesMatching(func(name string) bool { return strings.EqualFold(name, "ping.exe") })
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.ToLower(strings.Join(procs, "\n")); !strings.Contains(got, fmt.Sprintf("%d ping.exe", cmd.Process.Pid)) {
		t.Errorf("PID %d not listed: %q", cmd.Process.Pid, got)
	}
}
