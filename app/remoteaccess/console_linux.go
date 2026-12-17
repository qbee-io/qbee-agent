//go:build linux

package remoteaccess

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"

	"go.qbee.io/agent/app/inventory"
	"go.qbee.io/agent/app/utils"
)

// getDefaultShell returns the default shell for the system.
func getDefaultShell() string {
	var shell string

	_ = utils.ForLinesInFile("/etc/shells", func(line string) error {
		if strings.HasPrefix(line, "#") || line == "" {
			return nil
		}

		if shell != "" {
			return nil
		}

		shell = line

		return nil
	})

	if shell != "" {
		return shell
	}

	// if shell is still not determined, use /bin/sh.
	return "/bin/sh"
}

// getCurrentUserShell returns the current user's shell.
func getCurrentUserShell() string {
	// Try to get the shell from the SHELL environment variable if set.
	shell := os.Getenv("SHELL")
	if shell != "" {
		return shell
	}

	// if not set, try to get the shell from the passwd file for the current user.
	currentUID := os.Getuid()

	_ = utils.ForLinesInFile(inventory.PasswdFilePath, func(line string) error {
		fields := strings.Split(line, ":")

		// check if the line has enough fields to be a valid passwd entry
		if len(fields) < 7 {
			return nil
		}

		uid, err := strconv.Atoi(fields[2])
		if err != nil {
			return nil
		}

		if uid == currentUID {
			shell = fields[6]
		}

		return nil
	})

	if shell != "" {
		return shell
	}

	return getDefaultShell()
}

// NewConsole creates a new console.
// It returns a Console object and an error if any.
// If err == nil, the caller is responsible for closing the Console.
func NewConsole(ctx context.Context, command string, cmdArgs []string, rows, cols uint16) (*Console, error) {
	consoleID, err := newSessionID()
	if err != nil {
		return nil, fmt.Errorf("failed to generate console ID: %w", err)
	}

	console := &Console{
		id:  consoleID,
		cmd: exec.CommandContext(ctx, command, cmdArgs...),
	}

	console.cmd.Env = append(os.Environ(), "TERM=xterm-256color")
	console.cmd.SysProcAttr = &syscall.SysProcAttr{
		Pdeathsig: syscall.SIGHUP,
	}

	winSize := &pty.Winsize{Rows: rows, Cols: cols}

	if console.pty, err = pty.StartWithSize(console.cmd, winSize); err != nil {
		console.Close()
		return nil, fmt.Errorf("failed to start command: %v", err)
	}

	if err = unix.SetNonblock(int(console.pty.Fd()), true); err != nil {
		console.Close()
		return nil, fmt.Errorf("failed to set PTY to non-blocking mode: %v", err)
	}

	return console, nil
}
