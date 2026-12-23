package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"

	"pentagi/pkg/config"
	"pentagi/pkg/ledger"

	"github.com/sirupsen/logrus"
)

// Harness-initiated adviser calls (planner, mentor, completion critic, progress
// watchdog) are part of the control loop, not model-requested meta work. They
// must stay reachable after the flow meta budget is spent, otherwise the harness
// silences its own loop-breaker.
const (
	ObservationNamePlanner          = "planner"
	ObservationNameMentor           = "mentor"
	ObservationNameCompletionCritic = "completion_critic"
	ObservationNameWatchdog         = "watchdog"
)

var harnessAdviceOrigins = map[string]struct{}{
	ObservationNamePlanner:          {},
	ObservationNameMentor:           {},
	ObservationNameCompletionCritic: {},
	ObservationNameWatchdog:         {},
}

func isHarnessAdviceOrigin(obsName string) bool {
	_, ok := harnessAdviceOrigins[obsName]

	return ok
}

// metaBudget caps the tools that do not act on the target. One instance is
// created per flow by NewFlowToolsExecutor and shared by every agent executor,
// so the counters are per flow by construction: a runaway adviser cannot starve
// the target work of the flow.
//
// Two levels are enforced. The per-flow cap (MetaFlowLimit) bounds the aggregate
// of the initiating meta tools, which is what keeps meta work under a third of
// a short run. The per-tool caps keep one tool in check inside that aggregate.
//
// `advice` also covers the enricher delegation (the adviser handler dispatches
// to the enricher), so capping it caps both `advice` and `enricher_result`.
type metaBudget struct {
	mu        sync.Mutex
	limits    map[string]int
	counts    map[string]int
	flowLimit int
	flowCount int
	advice    map[string]string
}

// metaFlowTools are the tools that initiate meta work. `enricher` and
// `enricher_result` are deliberately excluded: the adviser dispatches to the
// enricher, so counting them would charge one decision twice.
var metaFlowTools = map[string]struct{}{
	AdviceToolName:            {},
	SearchInMemoryToolName:    {},
	GraphitiSearchToolName:    {},
	SearchGuideToolName:       {},
	StoreGuideToolName:        {},
	SearchEngagementsToolName: {},
}

// MetaFlowToolNames returns the meta tools counted against the flow aggregate
// cap, in sorted order. It is the single source of truth a provider uses to
// configure ledger.FlowConfig.MetaFlowTools.
func MetaFlowToolNames() []string {
	names := make([]string, 0, len(metaFlowTools))
	for name := range metaFlowTools {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// metaLimit describes the cap that refused a call.
type metaLimit struct {
	scope string
	count int
	limit int
}

// metaLimitFromDecision converts a shared ledger decision into the local
// metaLimit so refusal and notice messages share one formatting path.
func metaLimitFromDecision(decision ledger.MetaDecision) metaLimit {
	return metaLimit{scope: decision.Scope, count: decision.Count, limit: decision.Limit}
}

// metaNotice renders the pre-cap warning for a limit that has just been
// reached. The flow notice wins when both levels hit their cap at once,
// matching ledger.Flow.ConsumeMeta.
func metaNotice(limit metaLimit) string {
	if limit.scope == "" || limit.limit <= 0 {
		return ""
	}
	if limit.scope == "flow" {
		return fmt.Sprintf("\n\n[meta budget notice: flow allowance spent (%d/%d), next meta call will be refused]",
			limit.count, limit.limit)
	}
	return fmt.Sprintf("\n\n[meta budget notice: %s allowance spent (%d/%d), next call will be refused]",
		limit.scope, limit.count, limit.limit)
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
		counts:    map[string]int{},
		flowLimit: cfg.MetaFlowLimit,
		advice:    map[string]string{},
	}
}

// overLimit counts one call and reports the first exhausted cap, if any. The
// caps are checked against the projected counters BEFORE consuming anything: a
// call refused by a per-tool cap must not consume the flow allowance, and a call
// refused by the flow cap must not consume a per-tool allowance. Otherwise a
// saturated tool (e.g. search_guide) starves unrelated meta tools by draining
// the aggregate budget on its own refusals.
// The flow cap is reported first: once the aggregate is spent, no meta tool runs
// anymore. A missing or non-positive limit means unlimited at that level.
func (b *metaBudget) overLimit(name string) (metaLimit, bool) {
	if b == nil {
		return metaLimit{}, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	_, tracked := metaFlowTools[name]
	if tracked && b.flowLimit > 0 && b.flowCount >= b.flowLimit {
		return metaLimit{scope: "flow", count: b.flowCount + 1, limit: b.flowLimit}, true
	}

	limit, ok := b.limits[name]
	if ok && limit > 0 && b.counts[name] >= limit {
		return metaLimit{scope: name, count: b.counts[name] + 1, limit: limit}, true
	}

	if tracked {
		b.flowCount++
		if b.flowLimit > 0 && b.flowCount >= b.flowLimit {
			logrus.WithFields(logrus.Fields{
				"tool":       name,
				"flow_count": b.flowCount,
				"flow_limit": b.flowLimit,
			}).Warn("meta flow budget reached, next meta call will be refused")
		}
	}
	if ok && limit > 0 {
		b.counts[name]++
		if b.counts[name] >= limit {
			logrus.WithFields(logrus.Fields{
				"tool":  name,
				"count": b.counts[name],
				"limit": limit,
			}).Warn("meta tool budget reached, next call will be refused")
		}
	}

	return metaLimit{}, false
}

// budgetNotice returns a short warning when a call just reached a cap, so the
// model is told before the next refusal instead of discovering it mid-task.
// The caller appends it to the successful tool result.
func (b *metaBudget) budgetNotice(name string) string {
	if b == nil {
		return ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	if _, tracked := metaFlowTools[name]; tracked && b.flowLimit > 0 && b.flowCount >= b.flowLimit {
		return fmt.Sprintf("\n\n[meta budget notice: flow allowance spent (%d/%d), next meta call will be refused]",
			b.flowCount, b.flowLimit)
	}
	if limit, ok := b.limits[name]; ok && limit > 0 && b.counts[name] >= limit {
		return fmt.Sprintf("\n\n[meta budget notice: %s allowance spent (%d/%d), next call will be refused]",
			name, b.counts[name], limit)
	}

	return ""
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
func (b *metaBudget) wrap(name, obsName string, args json.RawMessage, next ExecutorHandler) ExecutorHandler {
	if b == nil || next == nil {
		return next
	}
	if name == AdviceToolName && isHarnessAdviceOrigin(obsName) {
		logrus.WithField("observation", obsName).Debug("harness adviser call bypasses the meta budget")

		return next
	}
	if _, tracked := metaFlowTools[name]; !tracked {
		if _, capped := b.limits[name]; !capped {
			return next
		}
	}
	exhausted := func(limit metaLimit) string {
		if limit.scope == "flow" {
			return fmt.Sprintf("Meta budget exhausted for the flow (%d/%d meta calls). Act on the target: "+
				"run a command, read a file, test a credential, and reuse the advice, memory and guides you already have.",
				limit.count, limit.limit)
		}
		return fmt.Sprintf("Meta budget exhausted for %s (%d/%d calls). Act on the target instead of "+
			"expanding the meta analysis.", limit.scope, limit.count, limit.limit)
	}
	if name == AdviceToolName {
		key := adviceKey(args)
		return func(ctx context.Context, called string, callArgs json.RawMessage) (string, error) {
			if cached, ok := b.cachedAdvice(key); ok {
				return cached + "\n\n[advice reused: identical technical payload, no new call]", nil
			}
			if flow := ledger.FlowFromContext(ctx); flow != nil && flow.MetaEnabled() {
				decision := flow.ConsumeMeta(name)
				if !decision.Allowed {
					return exhausted(metaLimitFromDecision(decision)), nil
				}
				result, err := next(ctx, called, callArgs)
				if err == nil {
					b.rememberAdvice(key, result)
					if decision.Reached {
						result += metaNotice(metaLimitFromDecision(decision))
					}
				}
				return result, err
			}
			if limit, over := b.overLimit(name); over {
				return exhausted(limit), nil
			}
			result, err := next(ctx, called, callArgs)
			if err == nil {
				b.rememberAdvice(key, result)
				result += b.budgetNotice(name)
			}
			return result, err
		}
	}
	return func(ctx context.Context, called string, callArgs json.RawMessage) (string, error) {
		if flow := ledger.FlowFromContext(ctx); flow != nil && flow.MetaEnabled() {
			decision := flow.ConsumeMeta(name)
			if !decision.Allowed {
				return exhausted(metaLimitFromDecision(decision)), nil
			}
			result, err := next(ctx, called, callArgs)
			if err == nil && decision.Reached {
				result += metaNotice(metaLimitFromDecision(decision))
			}
			return result, err
		}
		if limit, over := b.overLimit(name); over {
			return exhausted(limit), nil
		}
		result, err := next(ctx, called, callArgs)
		if err == nil {
			result += b.budgetNotice(name)
		}
		return result, err
	}
}
