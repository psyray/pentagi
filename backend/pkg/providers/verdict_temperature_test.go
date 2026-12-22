package providers

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestVerdictTemperature_Marker(t *testing.T) {
	t.Parallel()

	assert.False(t, isVerdictTemperatureZero(context.Background()))
	assert.True(t, isVerdictTemperatureZero(withVerdictTemperatureZero(context.Background())))
}
