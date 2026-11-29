package helperapi

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

// ShutdownGrace is how long the helper waits for running requests after
// SIGTERM. It covers a whole checked start, so a container between Docker
// start and mount check is still checked or stopped (Elena E-5).
const ShutdownGrace = dockeredit.CheckedStartBudget + 5*time.Second

// StopBudget is the whole time from SIGTERM to the process exit: request
// shutdown (at most ShutdownGrace) and the wait for a stack job to record
// its interruption (stack spec §11.8). It stays below TimeoutStopSec=70s of
// packaging/dockpit-helper.service, so systemd never kills the helper
// while the journal is written.
const StopBudget = 66 * time.Second

// StopDeadline is the exit deadline for a SIGTERM received at sigterm.
func StopDeadline(sigterm time.Time) time.Time { return sigterm.Add(StopBudget) }

// Serve runs hs on ln until ctx ends, then shuts it down and returns only
// after every request finished or grace expired. Unlike http.Server.Serve
// it never returns while handlers still run, so the caller may tear down
// what they use (pull jobs, E-2). A Serve error other than
// http.ErrServerClosed is returned at once.
func Serve(ctx context.Context, hs *http.Server, ln net.Listener, grace time.Duration) error {
	shutdownDone := make(chan error, 1)
	stop := context.AfterFunc(ctx, func() {
		sctx, cancel := context.WithTimeout(context.Background(), grace)
		defer cancel()
		shutdownDone <- hs.Shutdown(sctx) // open connections are cut after grace
	})
	if err := hs.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		stop()
		return err
	}
	// Serve returns as soon as Shutdown starts; wait until it finished.
	return <-shutdownDone
}
