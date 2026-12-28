package main

import (
	"context"
	"time"

	"pentagi/pkg/config"
	"pentagi/pkg/graphiti"
	"pentagi/pkg/kgdashboard"
	obs "pentagi/pkg/observability"
	"pentagi/pkg/startup"

	"github.com/sirupsen/logrus"
)

const startupProbeTimeout = 5 * time.Second

// startupDependencies lists the optional stacks enabled in the configuration
// that PentAGI must be able to reach before it starts serving. Disabled stacks
// are not probed.
func startupDependencies(cfg *config.Config) []startup.Dependency {
	if cfg == nil {
		return nil
	}

	var deps []startup.Dependency

	if cfg.LangfuseBaseURL != "" {
		deps = append(deps, startup.Dependency{
			Name: "langfuse",
			Probe: func(ctx context.Context) error {
				return obs.CheckLangfuseReady(ctx, cfg, startupProbeTimeout)
			},
		})
	}

	if cfg.GraphitiEnabled && cfg.GraphitiURL != "" {
		deps = append(deps, startup.Dependency{
			Name: "graphiti",
			Probe: func(ctx context.Context) error {
				return graphiti.CheckHealth(ctx, cfg.GraphitiURL, startupProbeTimeout)
			},
		})
	}

	if cfg.GraphitiEnabled && cfg.Neo4jURI != "" {
		user, password := neo4jDashboardCredentials(cfg)
		deps = append(deps, startup.Dependency{
			Name: "neo4j",
			Probe: func(ctx context.Context) error {
				return kgdashboard.CheckConnectivity(ctx, cfg.Neo4jURI, user, password, startupProbeTimeout)
			},
		})
	}

	return deps
}

func neo4jDashboardCredentials(cfg *config.Config) (user, password string) {
	user, password = cfg.Neo4jUser, cfg.Neo4jPassword
	if cfg.Neo4jDashboardUser != "" {
		user = cfg.Neo4jDashboardUser
	}
	if cfg.Neo4jDashboardPassword != "" {
		password = cfg.Neo4jDashboardPassword
	}
	return user, password
}

// waitForStartupDependencies blocks until every enabled stack answers or the
// configured timeout expires. A zero timeout waits indefinitely until ready or
// shutdown.
func waitForStartupDependencies(ctx context.Context, cfg *config.Config) error {
	deps := startupDependencies(cfg)
	if len(deps) == 0 {
		return nil
	}

	var timeout time.Duration
	if cfg.StartupDependencyTimeoutSeconds > 0 {
		timeout = time.Duration(cfg.StartupDependencyTimeoutSeconds) * time.Second
	}
	interval := time.Duration(cfg.StartupDependencyRetrySeconds) * time.Second

	logrus.WithField("dependencies", len(deps)).
		Info("waiting for enabled startup dependencies before initializing clients")

	return startup.Wait(ctx, deps, startup.Options{
		Timeout:  timeout,
		Interval: interval,
		Logf: func(format string, args ...any) {
			logrus.Infof(format, args...)
		},
	})
}
