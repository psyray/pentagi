package observability

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"pentagi/pkg/config"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckLangfuseReady_OK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/public/health", r.URL.Path)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cfg := &config.Config{LangfuseBaseURL: srv.URL}
	require.NoError(t, CheckLangfuseReady(context.Background(), cfg, time.Second))
}

func TestCheckLangfuseReady_NonOKStatusFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	cfg := &config.Config{LangfuseBaseURL: srv.URL}
	err := CheckLangfuseReady(context.Background(), cfg, time.Second)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "status 503")
}

func TestCheckLangfuseReady_EmptyBaseURLFails(t *testing.T) {
	require.Error(t, CheckLangfuseReady(context.Background(), &config.Config{}, time.Second))
}
