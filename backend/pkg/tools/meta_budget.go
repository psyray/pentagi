package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"pentagi/pkg/config"
)

// metaBudget caps the tools that do not act on the target. Each agent executor
// owns one instance, so a runaway adviser cannot starve the target work of
// another agent. The counters are per flow/agent by construction: the executor
// is rebuilt when the flow or the agent changes.
//
// `advice` also covers the enricher delegation (the adviser handler dispatches
// to the enricher), so capping it caps both `advice` and `enricher_result`.
type metaBudget struct {
	mu     sync.Mutex
	limits map[string]int
	counts map[string]int
	advice map[string]string
}

func newMetaBudget(cfg *config.Config) *metaBudget {
	if cfg == nil || !cfg.MetaBudgetEnabled {
		return nil
	}
	return &metaBudget{
		limits: map[string]int{
			AdviceToolName:         cfg.MetaAdviceLimit,
			SearchInMemoryToolName: cfg.MetaMemoryLimit,
			GraphitiSearchToolName: cfg.MetaGraphitiLimit,
			SearchGuideToolName:    cfg.MetaGuideLimit,
		},
		counts: map[string]int{},
		advice: map[string]string{},
	}
}

// overLimit counts one call and reports whether it exceeds the configured cap.
// A missing or non-positive limit means unlimited.
func (b *metaBudget) overLimit(name string) (bool, int, int) {
	if b == nil {
		return false, 0, 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	limit, ok := b.limits[name]
	if !ok || limit <= 0 {
		return false, 0, 0
	}
	b.counts[name]++
	return b.counts[name] > limit, b.counts[name], limit
}

// adviceKey hashes the technical payload of an advice call. The engagement-log
// message is deliberately excluded: two calls with the same question but a
// different narration are the same question.
func adviceKey(args json.RawMessage) string {
	var payload struct {
		Question string `json:"question"`
		Code     string `json:"code"`
		Output   string `json:"output"`
	}
	if err := json.Unmarshal(args, &payload); err != nil {
		return ""
	}
	raw := strings.Join([]string{
		strings.Join(strings.Fields(payload.Question), " "),
		strings.Join(strings.Fields(payload.Code), " "),
		strings.Join(strings.Fields(payload.Output), " "),
	}, "\x00")
	if strings.Trim(raw, "\x00 ") == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func (b *metaBudget) cachedAdvice(key string) (string, bool) {
	if b == nil || key == "" {
		return "", false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	value, ok := b.advice[key]
	return value, ok
}

func (b *metaBudget) rememberAdvice(key, result string) {
	if b == nil || key == "" || result == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.advice[key] = result
}

// wrap decorates a handler with the budget and the advice cache. The returned
// handler reports an exhausted budget as a normal result (never as an error):
// the model must be able to read the message and act on the target.
func (b *metaBudget) wrap(name string, args json.RawMessage, next ExecutorHandler) ExecutorHandler {
	if b == nil || next == nil {
		return next
	}
	if name == AdviceToolName {
		key := adviceKey(args)
		return func(ctx context.Context, called string, callArgs json.RawMessage) (string, error) {
			if cached, ok := b.cachedAdvice(key); ok {
				return cached + "\n\n[advice reused: identical technical payload, no new call]", nil
			}
			if over, count, limit := b.overLimit(name); over {
				return fmt.Sprintf("Meta budget exhausted for %s (%d/%d calls). Act on the target: "+
					"run a command, read a file, test a credential, and reuse the advice you already have.",
					name, count, limit), nil
			}
			result, err := next(ctx, called, callArgs)
			if err == nil {
				b.rememberAdvice(key, result)
			}
			return result, err
		}
	}
	return func(ctx context.Context, called string, callArgs json.RawMessage) (string, error) {
		if over, count, limit := b.overLimit(name); over {
			return fmt.Sprintf("Meta budget exhausted for %s (%d/%d calls). Act on the target "+
				"instead of expanding the meta analysis.", name, count, limit), nil
		}
		return next(ctx, called, callArgs)
	}
}
