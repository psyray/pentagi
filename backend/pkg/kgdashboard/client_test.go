package kgdashboard

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCheckConnectivity_EmptyURIFails(t *testing.T) {
	require.Error(t, CheckConnectivity(context.Background(), "", "neo4j", "pwd", time.Second))
}

func TestCheckConnectivity_UnreachableFails(t *testing.T) {
	err := CheckConnectivity(context.Background(), "bolt://127.0.0.1:1", "neo4j", "pwd", 200*time.Millisecond)
	require.Error(t, err)
}
