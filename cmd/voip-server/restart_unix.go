//go:build !windows

package main

import (
	"log/slog"
	"os"
	"syscall"
)

// restartInto replaces this process with the program at exe, with the same
// arguments and environment: the service keeps its process and needs no restart.
// It returns only if that fails.
func restartInto(exe string, log *slog.Logger) {
	if exe == "" {
		log.Error("restart after update: the program's location is unknown")
		return
	}
	err := syscall.Exec(exe, os.Args, os.Environ())
	log.Error("restart after update", "program", exe, "error", err)
}
