package main

import (
	"testing"

	"pentagi/pkg/config"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func dependencyNames(cfg *config.Config) []string {
	var names []string
	for _, dep := range startupDependencies(cfg) {
		names = append(names, dep.Name)
	}
	return names
}

func TestStartupDependencies_DisabledWhenNothingIsConfigured(t *testing.T) {
	deps := startupDependencies(&config.Config{})
	assert.Empty(t, deps)
	require.NoError(t, waitForStartupDependencies(t.Context(), &config.Config{}))
}

func TestStartupDependencies_ListsEnabledStacksOnly(t *testing.T) {
	cfg := &config.Config{
		LangfuseBaseURL: "http://langfuse-web:3000",
		GraphitiEnabled: true,
		GraphitiURL:     "http://graphiti:8000",
		Neo4jURI:        "bolt://neo4j:7687",
	}
	assert.Equal(t, []string{"langfuse", "graphiti", "neo4j"}, dependencyNames(cfg))

	cfg = &config.Config{
		LangfuseBaseURL: "http://langfuse-web:3000",
		GraphitiEnabled: false,
		GraphitiURL:     "http://graphiti:8000",
		Neo4jURI:        "bolt://neo4j:7687",
	}
	assert.Equal(t, []string{"langfuse"}, dependencyNames(cfg))

	cfg = &config.Config{GraphitiEnabled: true, GraphitiURL: "http://graphiti:8000"}
	assert.Equal(t, []string{"graphiti"}, dependencyNames(cfg))
}

func TestNeo4jDashboardCredentials_PreferDedicatedUser(t *testing.T) {
	user, password := neo4jDashboardCredentials(&config.Config{
		Neo4jUser: "neo4j", Neo4jPassword: "admin",
		Neo4jDashboardUser: "dashboard", Neo4jDashboardPassword: "ro",
	})
	assert.Equal(t, "dashboard", user)
	assert.Equal(t, "ro", password)

	user, password = neo4jDashboardCredentials(&config.Config{
		Neo4jUser: "neo4j", Neo4jPassword: "admin",
	})
	assert.Equal(t, "neo4j", user)
	assert.Equal(t, "admin", password)
}
