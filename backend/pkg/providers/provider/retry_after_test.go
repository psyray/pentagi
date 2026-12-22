package provider

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestRetryAfter_UsesTheServerDelayThenFallsBack(t *testing.T) {
	t.Parallel()

	fallback := retryAfterDelay(errors.New("status code: 429"), 2)
	assert.Equal(t, TooManyRequestsRetryDelay+2*time.Second, fallback)

	fromText := retryAfterDelay(errors.New("API returned unexpected status code: 429: Retry-After: 7"), 0)
	assert.Equal(t, 7*time.Second, fromText)

	headerDelay, ok := parseRetryAfterHeader("3")
	assert.True(t, ok)
	assert.Equal(t, 3*time.Second, headerDelay)

	capped := retryAfterDelay(errors.New("rate limit exceeded; retry-after: 9999"), 0)
	assert.Equal(t, maxRetryAfterDelay, capped)

	dateDelay, ok := parseRetryAfterHeader(time.Now().Add(5 * time.Second).UTC().Format(http.TimeFormat))
	assert.True(t, ok)
	assert.Positive(t, dateDelay)

	_, ok = parseRetryAfterHeader("not-a-delay")
	assert.False(t, ok)
}
