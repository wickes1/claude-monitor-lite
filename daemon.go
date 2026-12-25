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

	// Get the executable path
	executable, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to get executable path: %v\n", err)
		os.Exit(1)
	}

	// Start a new process in background
	cmd := exec.Command(executable)
	cmd.Env = append(os.Environ(), "CLAUDE_MONITOR_DAEMON=1")

	// Detach from terminal (don't inherit stdin/stdout/stderr)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil

	// Start the background process
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "Failed to start background process: %v\n", err)
		os.Exit(1)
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
	fmt.Fprintf(os.Stderr, "❌ The monitor did not start; see %s\n", monitorFile(".log"))
	os.Exit(1)
}
