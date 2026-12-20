package main

import (
	"errors"
	"fmt"
	"io"
	"runtime"
	"syscall"
)

// folderWorkerCommand is the subcommand the helper starts as a transient unit
// of the admin (spec docs/specs/stack-folders.md §7.2). Unlike the console
// commands of [cli] it must not run as root.
const folderWorkerCommand = "folder-worker"

// folderWorker runs the folder worker and returns the exit code. It takes no
// arguments, and out carries nothing but the worker protocol. Who may run it
// is checked by run itself ([secretfolder.RunWorker]).
//
// stackdirWorkerCommand creates the bind folders of a stack; it runs like the
// folder worker.
const stackdirWorkerCommand = "stackdir-worker"

// The text of an error of run may name files or repeat input, so only its
// system error number, if any, reaches errOut.
func folderWorker(args []string, in io.Reader, out, errOut io.Writer, run func(io.Reader, io.Writer) error) int {
	if len(args) != 0 {
		fmt.Fprintln(errOut, "dockpit-helper folder-worker: keine Argumente erlaubt")
		return 2
	}
	runtime.GOMAXPROCS(1)
	err := run(in, out)
	if err == nil {
		return 0
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		fmt.Fprintln(errOut, "dockpit-helper folder-worker: fehlgeschlagen:", errno)
	} else {
		fmt.Fprintln(errOut, "dockpit-helper folder-worker: fehlgeschlagen")
	}
	return 1
}
