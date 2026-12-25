// daemon.go - Background process handling

package main

import (
	"fmt"
	"os"
	"os/exec"
	"time"
)

// daemonStartupTimeout is how long to wait for the child to claim the PID
// file. It reads every account's login first, which takes a moment for each.
const daemonStartupTimeout = 5 * time.Second

// daemonize starts the process in background if not already daemonized
func daemonize() {
	// Check if we're already the background process
	if os.Getenv("CLAUDE_MONITOR_DAEMON") == "1" {
		// We're the daemon child, continue normally
		return
	}

	executable, err := os.Executable()
	if err != nil {
		fatalf("Failed to get executable path: %v", err)
	}
	// Its output goes nowhere: the child logs to a file of its own.
	cmd := exec.Command(executable)
	cmd.Env = append(os.Environ(), "CLAUDE_MONITOR_DAEMON=1")
	if err := cmd.Start(); err != nil {
		fatalf("Failed to start background process: %v", err)
	}

	fmt.Printf("Claude Monitor Lite started in background (PID: %d)\n", cmd.Process.Pid)
	fmt.Println("Click the menu bar icon to view usage.")
	fmt.Println("Quit via the menu bar to stop.")

	// Until the child has its PID file, the next command would take the monitor
	// for stopped: an add followed at once by a remove would change the config
	// and leave this child showing the old one.
	for deadline := time.Now().Add(daemonStartupTimeout); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if isRunning() {
			os.Exit(0)
		}
	}
	fatalf("❌ The monitor did not start; see %s", monitorFile(".log"))
}
