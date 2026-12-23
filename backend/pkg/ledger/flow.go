// Package ledger holds the per-flow ledger shared by the meta-tool accounting,
// usage accounting, claim registry and dead-end registry, together with the
// context helpers that attach a Flow to a request context.
//
// It depends on the standard library only, so the harness packages can share
// one contract without pulling the database or provider layers in.
package ledger

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// minDeadEndTitleRunes mirrors the duplicate-failed guard: a title shorter than
// this is too common to identify a hypothesis on its own.
const minDeadEndTitleRunes = 8

// FlowConfig configures one flow's ledger. Zero values disable the meta budget
// (MetaBudgetEnabled=false) and mean unlimited caps (non-positive limits).
type FlowConfig struct {
	MetaBudgetEnabled bool
	MetaFlowLimit     int
	MetaToolLimits    map[string]int // tool name -> per-tool cap (<=0 unlimited)
	MetaFlowTools     []string       // tool names counted against the flow aggregate cap
	Now               func() time.Time
}

// MetaDecision is the outcome of one meta-tool call: whether it may run, and
// whether this very call has just reached a cap so the caller can emit a notice.
type MetaDecision struct {
	Allowed bool
	Scope   string // "flow" or a tool name (for a refusal or a reached-cap notice)
	Count   int
	Limit   int
	Reached bool // Allowed && this call has just reached the cap
}

// Usage accumulates the token and cost accounting of a flow.
type Usage struct {
	Input      int64
	Output     int64
	CacheRead  int64
	CacheWrite int64
	CostInput  float64
	CostOutput float64
}

// Claim records the first owner of a kind/value pair in the flow.
type Claim struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
	Owner string `json:"owner"`
}

// DeadEndEntry is a dead-end hypothesis to seed into a task's registry.
type DeadEndEntry struct {
	Title       string
	Description string
}

// FlowSnapshot is an immutable, JSON-friendly view of a flow's ledger. It
// carries no internal pointers and deep-copies the maps and slices.
type FlowSnapshot struct {
	MetaCounts    map[string]int `json:"meta_counts,omitempty"`
	MetaFlowCount int            `json:"meta_flow_count"`
	MetaRefusals  int            `json:"meta_refusals"`
	TokensIn      int64          `json:"tokens_in"`
	TokensOut     int64          `json:"tokens_out"`
	CacheRead     int64          `json:"cache_read"`
	CacheWrite    int64          `json:"cache_write"`
	CostInput     float64        `json:"cost_input"`
	CostOutput    float64        `json:"cost_output"`
	Claims        []Claim        `json:"claims,omitempty"`
	DeadEnds      int            `json:"dead_ends"`
}

// Flow is the per-flow ledger. All methods are safe for concurrent use and
// nil-safe.
type Flow struct {
	mu     sync.Mutex
	cfg    FlowConfig
	flow   map[string]struct{}
	counts map[string]int

	flowCount int
	refusals  int

	usage Usage

	claims map[string]Claim

	deadEnds map[int64]map[string]string // taskID -> fingerprint -> stored title
}

// NewFlow builds a Flow from cfg, copying its configuration maps/slices so
// later mutation by the caller cannot change the ledger's behaviour.
func NewFlow(cfg FlowConfig) *Flow {
	now := cfg.Now
	if now == nil {
		now = time.Now
	}

	flowTools := make(map[string]struct{}, len(cfg.MetaFlowTools))
	for _, name := range cfg.MetaFlowTools {
		flowTools[name] = struct{}{}
	}

	limits := make(map[string]int, len(cfg.MetaToolLimits))
	for name, limit := range cfg.MetaToolLimits {
		limits[name] = limit
	}

	return &Flow{
		cfg: FlowConfig{
			MetaBudgetEnabled: cfg.MetaBudgetEnabled,
			MetaFlowLimit:     cfg.MetaFlowLimit,
			MetaToolLimits:    limits,
			MetaFlowTools:     append([]string(nil), cfg.MetaFlowTools...),
			Now:               now,
		},
		flow:     flowTools,
		counts:   map[string]int{},
		claims:   map[string]Claim{},
		deadEnds: map[int64]map[string]string{},
	}
}

// MetaEnabled reports whether the meta budget is enforced for this flow.
func (f *Flow) MetaEnabled() bool {
	if f == nil {
		return false
	}
	return f.cfg.MetaBudgetEnabled
}

// ConsumeMeta mirrors tools.metaBudget.overLimit and budgetNotice in one step:
// it refuses a call whose projected count already exceeds a cap without
// consuming any counter, and otherwise increments the counters this tool is
// charged to. A missing or non-positive limit means unlimited at that level.
// The flow cap is checked first: once the aggregate is spent, no meta tool runs.
func (f *Flow) ConsumeMeta(tool string) MetaDecision {
	if f == nil || !f.cfg.MetaBudgetEnabled {
		return MetaDecision{Allowed: true}
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	_, tracked := f.flow[tool]

	if tracked && f.cfg.MetaFlowLimit > 0 && f.flowCount >= f.cfg.MetaFlowLimit {
		f.refusals++
		return MetaDecision{
			Allowed: false,
			Scope:   "flow",
			Count:   f.flowCount + 1,
			Limit:   f.cfg.MetaFlowLimit,
		}
	}

	limit, capped := f.cfg.MetaToolLimits[tool]
	if capped && limit > 0 && f.counts[tool] >= limit {
		f.refusals++
		return MetaDecision{
			Allowed: false,
			Scope:   tool,
			Count:   f.counts[tool] + 1,
			Limit:   limit,
		}
	}

	if tracked {
		f.flowCount++
	}
	if capped && limit > 0 {
		f.counts[tool]++
	}

	// A notice is emitted only for a cap this call just reached, and the flow
	// cap wins when both levels reach their cap at once.
	if tracked && f.cfg.MetaFlowLimit > 0 && f.flowCount >= f.cfg.MetaFlowLimit {
		return MetaDecision{
			Allowed: true,
			Scope:   "flow",
			Count:   f.flowCount,
			Limit:   f.cfg.MetaFlowLimit,
			Reached: true,
		}
	}
	if capped && limit > 0 && f.counts[tool] >= limit {
		return MetaDecision{
			Allowed: true,
			Scope:   tool,
			Count:   f.counts[tool],
			Limit:   limit,
			Reached: true,
		}
	}

	return MetaDecision{Allowed: true}
}

// RecordUsage accumulates usage counters under the flow lock.
func (f *Flow) RecordUsage(u Usage) {
	if f == nil {
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	f.usage.Input += u.Input
	f.usage.Output += u.Output
	f.usage.CacheRead += u.CacheRead
	f.usage.CacheWrite += u.CacheWrite
	f.usage.CostInput += u.CostInput
	f.usage.CostOutput += u.CostOutput
}

// Claim records the first owner of a kind/value pair. It is idempotent: the
// first caller wins and later callers get the stored claim back unchanged.
func (f *Flow) Claim(kind, value, owner string) Claim {
	if f == nil {
		return Claim{Kind: kind, Value: value, Owner: owner}
	}

	key := kind + "\x00" + value

	f.mu.Lock()
	defer f.mu.Unlock()

	if existing, ok := f.claims[key]; ok {
		return existing
	}

	claim := Claim{Kind: kind, Value: value, Owner: owner}
	f.claims[key] = claim
	return claim
}

// Claims returns a copy of every stored claim, sorted by kind then value.
func (f *Flow) Claims() []Claim {
	if f == nil {
		return nil
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if len(f.claims) == 0 {
		return nil
	}

	out := make([]Claim, 0, len(f.claims))
	for _, claim := range f.claims {
		out = append(out, claim)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Value < out[j].Value
	})
	return out
}

// SeedDeadEnds adds every usable entry to the task's dead-end registry.
func (f *Flow) SeedDeadEnds(taskID int64, entries []DeadEndEntry) {
	if f == nil || len(entries) == 0 {
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	for _, entry := range entries {
		f.rememberLocked(taskID, entry.Title, entry.Description)
	}
}

// RememberDeadEnd adds one entry to the task's dead-end registry.
func (f *Flow) RememberDeadEnd(taskID int64, title, description string) {
	if f == nil {
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	f.rememberLocked(taskID, title, description)
}

// rememberLocked records one entry. Caller holds f.mu. Titles shorter than the
// minimum rune count are ignored, matching the duplicate-failed guard. The
// first spelling stored for a fingerprint wins.
func (f *Flow) rememberLocked(taskID int64, title, description string) {
	if utf8.RuneCountInString(strings.TrimSpace(title)) < minDeadEndTitleRunes {
		return
	}

	if f.deadEnds[taskID] == nil {
		f.deadEnds[taskID] = map[string]string{}
	}

	fingerprint := deadEndFingerprint(title, description)
	if _, exists := f.deadEnds[taskID][fingerprint]; exists {
		return
	}
	f.deadEnds[taskID][fingerprint] = title
}

// FindDeadEnd reports whether the task already recorded the same normalized
// hypothesis, returning the stored title for the refusal message.
func (f *Flow) FindDeadEnd(taskID int64, title, description string) (string, bool) {
	if f == nil {
		return "", false
	}
	if utf8.RuneCountInString(strings.TrimSpace(title)) < minDeadEndTitleRunes {
		return "", false
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	entries := f.deadEnds[taskID]
	if entries == nil {
		return "", false
	}

	existing, ok := entries[deadEndFingerprint(title, description)]
	return existing, ok
}

// DeadEndCount returns the total number of unique dead-end entries across tasks.
func (f *Flow) DeadEndCount() int {
	if f == nil {
		return 0
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	return f.deadEndTotalLocked()
}

// Snapshot returns an immutable copy of the ledger suitable for JSON.
func (f *Flow) Snapshot() FlowSnapshot {
	if f == nil {
		return FlowSnapshot{}
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	snapshot := FlowSnapshot{
		MetaFlowCount: f.flowCount,
		MetaRefusals:  f.refusals,
		TokensIn:      f.usage.Input,
		TokensOut:     f.usage.Output,
		CacheRead:     f.usage.CacheRead,
		CacheWrite:    f.usage.CacheWrite,
		CostInput:     f.usage.CostInput,
		CostOutput:    f.usage.CostOutput,
		DeadEnds:      f.deadEndTotalLocked(),
	}

	if len(f.counts) > 0 {
		snapshot.MetaCounts = make(map[string]int, len(f.counts))
		for name, count := range f.counts {
			snapshot.MetaCounts[name] = count
		}
	}

	if len(f.claims) > 0 {
		snapshot.Claims = make([]Claim, 0, len(f.claims))
		for _, claim := range f.claims {
			snapshot.Claims = append(snapshot.Claims, claim)
		}
		sort.Slice(snapshot.Claims, func(i, j int) bool {
			if snapshot.Claims[i].Kind != snapshot.Claims[j].Kind {
				return snapshot.Claims[i].Kind < snapshot.Claims[j].Kind
			}
			return snapshot.Claims[i].Value < snapshot.Claims[j].Value
		})
	}

	return snapshot
}

func (f *Flow) deadEndTotalLocked() int {
	total := 0
	for _, entries := range f.deadEnds {
		total += len(entries)
	}
	return total
}

// deadEndFingerprint lowercases, trims and collapses whitespace so two spellings
// of the same hypothesis compare equal, matching the duplicate-failed guard.
func deadEndFingerprint(title, description string) string {
	return normalizeDeadEndText(title) + "\n" + normalizeDeadEndText(description)
}

func normalizeDeadEndText(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

type flowContextKey struct{}

// WithFlow attaches flow to ctx under an unexported key. A nil flow leaves ctx
// unchanged.
func WithFlow(ctx context.Context, flow *Flow) context.Context {
	if ctx == nil || flow == nil {
		return ctx
	}
	return context.WithValue(ctx, flowContextKey{}, flow)
}

// FlowFromContext returns the Flow attached to ctx, or nil when none is set or
// ctx is nil.
func FlowFromContext(ctx context.Context) *Flow {
	if ctx == nil {
		return nil
	}
	flow, _ := ctx.Value(flowContextKey{}).(*Flow)
	return flow
}
