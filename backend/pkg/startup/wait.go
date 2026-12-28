// Package startup implements the boot-time dependency gate.
//
// PentAGI initialises its Graphiti, Langfuse and Neo4j clients once at startup.
// At a host reboot those services come up after PentAGI, so the clients used
// to fail and stay disabled for the whole process lifetime (incidents
// 2026-11-27, 2026-12-28). The gate waits for every enabled dependency to pass
// its probe before the server starts, and fails startup if it never does.
package startup

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Dependency is one service PentAGI must reach before it starts.
type Dependency struct {
	Name  string
	Probe func(context.Context) error
}

// Options configures the wait loop.
type Options struct {
	// Timeout bounds the whole wait. Zero waits indefinitely until ready or
	// until ctx is cancelled.
	Timeout time.Duration
	// Interval is the delay between two probe rounds. Zero defaults to 3 s.
	Interval time.Duration
	// Logf receives progress lines. Nil disables logging.
	Logf func(format string, args ...any)
}

// Wait probes deps until all of them succeed, the timeout expires or ctx is
// cancelled. A nil slice is a no-op.
func Wait(ctx context.Context, deps []Dependency, opts Options) error {
	if len(deps) == 0 {
		return nil
	}

	interval := opts.Interval
	if interval <= 0 {
		interval = 3 * time.Second
	}

	waitCtx := ctx
	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		waitCtx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	for attempt := 1; ; attempt++ {
		var failures []string
		for _, dep := range deps {
			if err := dep.Probe(waitCtx); err != nil {
				failures = append(failures, fmt.Sprintf("%s (%v)", dep.Name, err))
			}
		}
		if len(failures) == 0 {
			if attempt > 1 && opts.Logf != nil {
				opts.Logf("startup dependencies ready after %d attempt(s)", attempt)
			}
			return nil
		}

		if waitCtx.Err() != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("startup dependencies not ready after %s: %s",
				opts.Timeout, strings.Join(failures, "; "))
		}

		if opts.Logf != nil {
			opts.Logf("waiting for startup dependencies (attempt %d): %s",
				attempt, strings.Join(failures, "; "))
		}

		timer := time.NewTimer(interval)
		select {
		case <-waitCtx.Done():
			timer.Stop()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("startup dependencies not ready after %s: %s",
				opts.Timeout, strings.Join(failures, "; "))
		case <-timer.C:
		}
	}
}
