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

func TestClient_GetQueueSize_ReadsTheCounters(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthcheck":
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/queue-size":
			_, _ = w.Write([]byte(`{"queue_size":3,"processing_count":1,"dropped_total":2,"active_groups":2,"queue_by_group":{"flow-1":2,"flow-2":1},"dropped_by_group":{"flow-1":2}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	client, err := NewClient(server.URL, 5*time.Second, true)
	require.NoError(t, err)

	q, err := client.GetQueueSize(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 3, q.QueueSize)
	assert.Equal(t, 1, q.ProcessingCount)
	assert.Equal(t, 2, q.DroppedTotal)
	assert.Equal(t, 2, q.ActiveGroups)
	assert.Equal(t, map[string]int{"flow-1": 2, "flow-2": 1}, q.QueueByGroup)
	assert.Equal(t, map[string]int{"flow-1": 2}, q.DroppedByGroup)
}

func TestClient_GetQueueSize_DisabledClientErrors(t *testing.T) {
	t.Parallel()

	client, err := NewClient("", 0, false)
	require.NoError(t, err)

	_, err = client.GetQueueSize(context.Background())
	assert.ErrorContains(t, err, "graphiti is not enabled")
}

func TestClient_GetQueueSize_StatusErrorAndCancel(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthcheck" {
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	client, err := NewClient(server.URL, 5*time.Second, true)
	require.NoError(t, err)

	_, err = client.GetQueueSize(context.Background())
	assert.ErrorContains(t, err, "status 500")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = client.GetQueueSize(ctx)
	assert.ErrorIs(t, err, context.Canceled)
}
