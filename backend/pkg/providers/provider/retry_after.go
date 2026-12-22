package provider

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
)

const maxRetryAfterDelay = 5 * time.Minute

var retryAfterErrorRe = regexp.MustCompile(`(?i)retry[-_ ]after[^0-9]{0,12}(\d+)`)

// retryAfterDelay returns how long to wait before retrying a 429. A server
// supplied Retry-After (header on an AWS response error or plain text in the
// error message) wins over the local linear backoff, capped at 5 minutes.
func retryAfterDelay(err error, attempt int) time.Duration {
	fallback := TooManyRequestsRetryDelay + time.Duration(attempt)*time.Second
	delay, ok := parseRetryAfter(err)
	if !ok {
		return fallback
	}
	if delay > maxRetryAfterDelay {
		delay = maxRetryAfterDelay
	}

	return delay
}

func parseRetryAfter(err error) (time.Duration, bool) {
	if err == nil {
		return 0, false
	}

	var respErr *awshttp.ResponseError
	if errors.As(err, &respErr) && respErr.Response != nil {
		if delay, ok := parseRetryAfterHeader(respErr.Response.Header.Get("Retry-After")); ok {
			return delay, true
		}
	}

	if match := retryAfterErrorRe.FindStringSubmatch(err.Error()); match != nil {
		if seconds, convErr := strconv.Atoi(match[1]); convErr == nil && seconds > 0 {
			return time.Duration(seconds) * time.Second, true
		}
	}

	return 0, false
}

func parseRetryAfterHeader(value string) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	if seconds, err := strconv.Atoi(value); err == nil {
		if seconds <= 0 {
			return 0, false
		}

		return time.Duration(seconds) * time.Second, true
	}
	if when, err := http.ParseTime(value); err == nil {
		delay := time.Until(when)
		if delay <= 0 {
			return 0, false
		}

		return delay, true
	}

	return 0, false
}
