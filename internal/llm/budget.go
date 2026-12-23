package llm

import (
	"errors"
	"math"
	"strings"
	"sync"
	"unicode"
)

// ErrBudgetExceeded is returned when an operation would exceed the configured hard budget.
var ErrBudgetExceeded = errors.New("llm: budget exceeded")

// ErrUnknownModelPricing is returned by strict pricing checks when a model has no entry in
// the built-in pricing table, instead of silently falling back to default pricing.
var ErrUnknownModelPricing = errors.New("llm: unknown model pricing")

type modelPrice struct {
	name       string
	inputPerM  float64 // USD per 1M prompt tokens
	outputPerM float64 // USD per 1M completion tokens
}

// Ordered so longer/more specific names are matched before their prefixes (gpt-4o-mini before gpt-4o).
var modelPrices = []modelPrice{
	{name: "gpt-4o-mini", inputPerM: 0.15, outputPerM: 0.60},
	{name: "gpt-4o", inputPerM: 2.50, outputPerM: 10.00},
	{name: "deepseek-chat", inputPerM: 0.27, outputPerM: 1.10},
	{name: "qwen-plus", inputPerM: 0.40, outputPerM: 1.20},
	{name: "text-embedding-3-small", inputPerM: 0.02, outputPerM: 0.0},
}

// Fallback pricing for unknown/local models.
const (
	defaultInputPerM  = 0.50
	defaultOutputPerM = 1.50
)

func isKnownFreeModel(lower string) bool {
	switch lower {
	case "local", "none", "ardea-local-hash-v1":
		return true
	}
	return false
}

func lookupModelPrice(model string) (inputPerM, outputPerM float64, known bool) {
	lower := strings.ToLower(strings.TrimSpace(model))
	if isKnownFreeModel(lower) {
		return 0, 0, true
	}
	for _, p := range modelPrices {
		if strings.Contains(lower, p.name) {
			return p.inputPerM, p.outputPerM, true
		}
	}
	return 0, 0, false
}

// HasKnownPricing reports whether model has deterministic pricing (including known free
// local/hash models) in the built-in pricing table.
func HasKnownPricing(model string) bool {
	_, _, known := lookupModelPrice(model)
	return known
}

// EstimateCost returns the projected USD cost for the given model and token counts.
// Unknown models keep the historical default-price fallback; use EstimateCostStrict to
// detect unknown pricing instead of silently estimating.
func EstimateCost(model string, promptTokens, completionTokens int) float64 {
	lower := strings.ToLower(strings.TrimSpace(model))
	if isKnownFreeModel(lower) {
		return 0
	}
	if promptTokens < 0 {
		promptTokens = 0
	}
	if completionTokens < 0 {
		completionTokens = 0
	}
	input, output := defaultInputPerM, defaultOutputPerM
	if in, out, known := lookupModelPrice(model); known {
		input, output = in, out
	}
	return (float64(promptTokens)*input + float64(completionTokens)*output) / 1_000_000
}

// EstimateCostStrict returns the projected USD cost for model and returns
// ErrUnknownModelPricing when the model is absent from the pricing table. Known free
// models (local, none, ardea-local-hash-v1) remain 0 with no error.
func EstimateCostStrict(model string, promptTokens, completionTokens int) (float64, error) {
	input, output, known := lookupModelPrice(model)
	if !known {
		return 0, ErrUnknownModelPricing
	}
	if promptTokens < 0 {
		promptTokens = 0
	}
	if completionTokens < 0 {
		completionTokens = 0
	}
	return (float64(promptTokens)*input + float64(completionTokens)*output) / 1_000_000, nil
}

func isCJK(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r)
}

// EstimateTokens approximates token usage for mixed CJK/ASCII text.
// CJK runes cost ~1.5 tokens each; other non-space runes cost ~0.35 tokens each.
func EstimateTokens(text string) int {
	if text == "" {
		return 0
	}
	var tokens float64
	for _, r := range text {
		switch {
		case unicode.IsSpace(r):
			// Whitespace is already folded into surrounding token estimates.
		case isCJK(r):
			tokens += 1.5
		default:
			tokens += 0.35
		}
	}
	return int(math.Ceil(tokens))
}

// BudgetTracker enforces a cumulative USD spending limit across concurrent requests.
// A limit <= 0 means unlimited.
//
// The same tracker can be shared by two evaluation arms: per-call actual costs,
// estimated costs, and shared overhead are tracked separately in CostBreakdown, and
// any budget exhaustion or explicit failure marks the ledger incomplete so partial
// runs are never treated as passed.
type BudgetTracker struct {
	mu               sync.Mutex
	limitUSD         float64
	spentUSD         float64 // actual arm-recorded spend
	sharedUSD        float64 // shared overhead spend (index, judge, etc.)
	estimatedUSD     float64 // projected/estimated cost reported for the run
	reservedUSD      float64
	nextID           uint64
	pending          map[uint64]float64
	order            []uint64
	strictPricing    bool
	incomplete       bool
	incompleteReason string
}

// CostBreakdown reports the ledger accounting across arms without losing the distinction
// between estimated, actual, and shared costs.
type CostBreakdown struct {
	EstimatedUSD float64
	ActualUSD    float64
	SharedUSD    float64
	Incomplete   bool
}

// NewBudgetTracker creates a tracker with a hard USD limit. limitUSD <= 0 means unlimited.
func NewBudgetTracker(limitUSD float64) *BudgetTracker {
	return &BudgetTracker{limitUSD: limitUSD}
}

// NewStrictBudgetTracker creates a tracker with strict pricing enabled: unknown model
// pricing pauses evaluation with ErrUnknownModelPricing instead of using fallback prices.
func NewStrictBudgetTracker(limitUSD float64) *BudgetTracker {
	return &BudgetTracker{limitUSD: limitUSD, strictPricing: true}
}

// SetStrictPricing enables or disables strict pricing on the tracker.
func (b *BudgetTracker) SetStrictPricing(enabled bool) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.strictPricing = enabled
}

// StrictPricing reports whether strict model pricing is enabled.
func (b *BudgetTracker) StrictPricing() bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.strictPricing
}

// EstimateCostStrict always validates pricing and returns ErrUnknownModelPricing for
// unknown models rather than falling back to default prices.
func (b *BudgetTracker) EstimateCostStrict(model string, promptTokens, completionTokens int) (float64, error) {
	return EstimateCostStrict(model, promptTokens, completionTokens)
}

// RecordEstimated records projected/estimated cost for reporting without consuming budget.
func (b *BudgetTracker) RecordEstimated(costUSD float64) {
	if b == nil {
		return
	}
	if costUSD < 0 {
		costUSD = 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.estimatedUSD += costUSD
}

// RecordShared records shared overhead cost (indexing, retries, judge, etc.) against the
// same ledger limit. It returns ErrBudgetExceeded and marks the ledger incomplete when the
// total committed spend exceeds the configured limit.
func (b *BudgetTracker) RecordShared(costUSD float64) error {
	if b == nil {
		return nil
	}
	if costUSD < 0 {
		costUSD = 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sharedUSD += costUSD
	if b.limitUSD > 0 && b.spentUSD+b.sharedUSD+b.reservedUSD > b.limitUSD+1e-12 {
		b.markIncompleteLocked("budget exceeded")
		return ErrBudgetExceeded
	}
	return nil
}

// MarkIncomplete marks the ledger incomplete with a reason so partial evaluation runs can
// never be admitted as passed.
func (b *BudgetTracker) MarkIncomplete(reason string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.markIncompleteLocked(reason)
}

func (b *BudgetTracker) markIncompleteLocked(reason string) {
	b.incomplete = true
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return
	}
	if b.incompleteReason == "" {
		b.incompleteReason = reason
		return
	}
	if !strings.Contains(b.incompleteReason, reason) {
		b.incompleteReason += "; " + reason
	}
}

// IsIncomplete reports whether budget exhaustion or another failure marked the ledger incomplete.
func (b *BudgetTracker) IsIncomplete() bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.incomplete
}

// IncompleteReason returns the recorded reason(s) the ledger was marked incomplete.
func (b *BudgetTracker) IncompleteReason() string {
	if b == nil {
		return ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.incompleteReason
}

// Breakdown returns a snapshot of estimated, actual, shared, and incomplete state.
func (b *BudgetTracker) Breakdown() CostBreakdown {
	if b == nil {
		return CostBreakdown{}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return CostBreakdown{
		EstimatedUSD: b.estimatedUSD,
		ActualUSD:    b.spentUSD,
		SharedUSD:    b.sharedUSD,
		Incomplete:   b.incomplete,
	}
}

func (b *BudgetTracker) committedLocked() float64 {
	return b.spentUSD + b.sharedUSD
}

// Reserve atomically reserves estimatedCostUSD and returns a unique reservation ID.
func (b *BudgetTracker) Reserve(estimatedCostUSD float64) (uint64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if estimatedCostUSD < 0 {
		estimatedCostUSD = 0
	}
	if b.limitUSD <= 0 {
		return 0, nil
	}
	if b.committedLocked()+b.reservedUSD+estimatedCostUSD > b.limitUSD+1e-12 {
		b.markIncompleteLocked("budget exceeded")
		return 0, ErrBudgetExceeded
	}
	if b.pending == nil {
		b.pending = make(map[uint64]float64)
	}
	b.nextID++
	id := b.nextID
	b.pending[id] = estimatedCostUSD
	b.order = append(b.order, id)
	b.reservedUSD += estimatedCostUSD
	return id, nil
}

// ReserveOrFail atomically reserves estimatedCostUSD against the remaining budget.
// It returns ErrBudgetExceeded without mutating state when the reservation would exceed the limit.
func (b *BudgetTracker) ReserveOrFail(estimatedCostUSD float64) error {
	_, err := b.Reserve(estimatedCostUSD)
	return err
}

// RecordReservation commits actual costUSD and releases the specific reservation id.
func (b *BudgetTracker) RecordReservation(id uint64, costUSD float64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if costUSD < 0 {
		costUSD = 0
	}
	b.spentUSD += costUSD
	if id != 0 {
		if est, ok := b.pending[id]; ok {
			delete(b.pending, id)
			b.reservedUSD -= est
			if b.reservedUSD < 0 {
				b.reservedUSD = 0
			}
			for i, oid := range b.order {
				if oid == id {
					b.order = append(b.order[:i], b.order[i+1:]...)
					break
				}
			}
		}
	} else {
		for len(b.order) > 0 {
			oid := b.order[0]
			b.order = b.order[1:]
			if est, ok := b.pending[oid]; ok {
				delete(b.pending, oid)
				b.reservedUSD -= est
				if b.reservedUSD < 0 {
					b.reservedUSD = 0
				}
				break
			}
		}
	}
	if b.limitUSD > 0 && b.committedLocked() > b.limitUSD+1e-12 {
		b.markIncompleteLocked("budget exceeded")
		return ErrBudgetExceeded
	}
	return nil
}

// Record commits the actual cost of a completed call, releasing the oldest pending reservation.
// It returns ErrBudgetExceeded when the recorded spend exceeds the configured limit.
func (b *BudgetTracker) Record(costUSD float64) error {
	return b.RecordReservation(0, costUSD)
}

// ReleaseReservation cancels a specific reservation that never reached RecordReservation.
func (b *BudgetTracker) ReleaseReservation(id uint64) {
	if id == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if est, ok := b.pending[id]; ok {
		delete(b.pending, id)
		b.reservedUSD -= est
		if b.reservedUSD < 0 {
			b.reservedUSD = 0
		}
		for i, oid := range b.order {
			if oid == id {
				b.order = append(b.order[:i], b.order[i+1:]...)
				break
			}
		}
	}
}

func (b *BudgetTracker) release(estimatedCostUSD float64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limitUSD <= 0 {
		return
	}
	for i, oid := range b.order {
		if b.pending[oid] == estimatedCostUSD {
			delete(b.pending, oid)
			b.order = append(b.order[:i], b.order[i+1:]...)
			break
		}
	}
	b.reservedUSD -= estimatedCostUSD
	if b.reservedUSD < 0 {
		b.reservedUSD = 0
	}
}

// Spent returns the total recorded actual USD spend, including shared overhead.
func (b *BudgetTracker) Spent() float64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.committedLocked()
}

// LimitUSD returns the configured limit, or 0 when unlimited.
func (b *BudgetTracker) LimitUSD() float64 {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.limitUSD
}

// Remaining returns the USD budget still available (excluding pending reservations).
// Unlimited trackers return +Inf.
func (b *BudgetTracker) Remaining() float64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limitUSD <= 0 {
		return math.Inf(1)
	}
	rem := b.limitUSD - b.committedLocked() - b.reservedUSD
	if rem < 0 {
		return 0
	}
	return rem
}
