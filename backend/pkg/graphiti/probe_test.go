package graphiti

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckHealth_OK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/healthcheck", r.URL.Path)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	require.NoError(t, CheckHealth(context.Background(), srv.URL, time.Second))
}

func TestCheckHealth_NonOKStatusFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	err := CheckHealth(context.Background(), srv.URL, time.Second)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "status 503")
}

func TestCheckHealth_UnreachableFails(t *testing.T) {
	err := CheckHealth(context.Background(), "http://127.0.0.1:1", 200*time.Millisecond)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "graphiti health check failed")
}

func TestCheckHealth_EmptyURLFails(t *testing.T) {
	require.Error(t, CheckHealth(context.Background(), "  ", time.Second))
}
