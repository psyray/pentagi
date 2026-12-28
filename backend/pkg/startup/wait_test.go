package startup

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWait_NoDependenciesIsANoOp(t *testing.T) {
	require.NoError(t, Wait(context.Background(), nil, Options{Timeout: time.Second}))
}

func TestWait_SucceedsWhenDependencyBecomesReady(t *testing.T) {
	var calls atomic.Int32
	dep := Dependency{
		Name: "late",
		Probe: func(context.Context) error {
			if calls.Add(1) < 3 {
				return errors.New("connection refused")
			}
			return nil
		},
	}

	var logs []string
	err := Wait(context.Background(), []Dependency{dep}, Options{
		Timeout:  time.Second,
		Interval: time.Millisecond,
		Logf:     func(format string, args ...any) { logs = append(logs, format) },
	})
	require.NoError(t, err)
	assert.Equal(t, int32(3), calls.Load())
	assert.NotEmpty(t, logs)
}

func TestWait_FailsWhenDependencyNeverBecomesReady(t *testing.T) {
	dep := Dependency{
		Name: "missing",
		Probe: func(context.Context) error {
			return errors.New("connection refused")
		},
	}

	err := Wait(context.Background(), []Dependency{dep}, Options{
		Timeout:  30 * time.Millisecond,
		Interval: time.Millisecond,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing")
	assert.Contains(t, err.Error(), "connection refused")
}

func TestWait_ReportsEveryMissingDependency(t *testing.T) {
	deps := []Dependency{
		{Name: "graphiti", Probe: func(context.Context) error { return errors.New("down") }},
		{Name: "langfuse", Probe: func(context.Context) error { return nil }},
		{Name: "neo4j", Probe: func(context.Context) error { return errors.New("down") }},
	}

	err := Wait(context.Background(), deps, Options{Timeout: 20 * time.Millisecond, Interval: time.Millisecond})
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "graphiti") && strings.Contains(err.Error(), "neo4j"))
	assert.NotContains(t, err.Error(), "langfuse")
}

func TestWait_HonoursContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	dep := Dependency{
		Name: "slow",
		Probe: func(context.Context) error {
			cancel()
			return errors.New("not ready")
		},
	}

	err := Wait(ctx, []Dependency{dep}, Options{Timeout: time.Second, Interval: time.Millisecond})
	require.ErrorIs(t, err, context.Canceled)
}
