package providers

import "context"

type verdictTemperatureKey struct{}

// withVerdictTemperatureZero marks a context whose model calls are verdict or
// harness decisions (planner, mentor, completion critic, watchdog, refiner)
// that must be reproducible at temperature 0.
func withVerdictTemperatureZero(ctx context.Context) context.Context {
	return context.WithValue(ctx, verdictTemperatureKey{}, true)
}

func isVerdictTemperatureZero(ctx context.Context) bool {
	marked, _ := ctx.Value(verdictTemperatureKey{}).(bool)

	return marked
}
