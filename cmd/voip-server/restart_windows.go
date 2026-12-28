//go:build windows

package main

import "log/slog"

// restartInto cannot replace a process on Windows: the caller exits with an error
// so that the service manager starts the new program.
func restartInto(exe string, log *slog.Logger) {
	log.Info("restart after update: exiting for the service manager to start the new program", "program", exe)
}
