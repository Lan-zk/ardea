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

// EstimateCost returns the projected USD cost for the given model and token counts.
func EstimateCost(model string, promptTokens, completionTokens int) float64 {
	lower := strings.ToLower(strings.TrimSpace(model))
	switch lower {
	case "local", "none", "ardea-local-hash-v1":
		return 0
	}
	if promptTokens < 0 {
		promptTokens = 0
	}
	if completionTokens < 0 {
		completionTokens = 0
	}
	input, output := defaultInputPerM, defaultOutputPerM
	for _, p := range modelPrices {
		if strings.Contains(lower, p.name) {
			input, output = p.inputPerM, p.outputPerM
			break
		}
	}
	return (float64(promptTokens)*input + float64(completionTokens)*output) / 1_000_000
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
type BudgetTracker struct {
	mu          sync.Mutex
	limitUSD    float64
	spentUSD    float64
	reservedUSD float64
	nextID      uint64
	pending     map[uint64]float64
	order       []uint64
}

// NewBudgetTracker creates a tracker with a hard USD limit. limitUSD <= 0 means unlimited.
func NewBudgetTracker(limitUSD float64) *BudgetTracker {
	return &BudgetTracker{limitUSD: limitUSD}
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
	if b.spentUSD+b.reservedUSD+estimatedCostUSD > b.limitUSD+1e-12 {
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
	if b.limitUSD > 0 && b.spentUSD > b.limitUSD+1e-12 {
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

// Spent returns the total recorded (actual) USD spend.
func (b *BudgetTracker) Spent() float64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.spentUSD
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
	rem := b.limitUSD - b.spentUSD - b.reservedUSD
	if rem < 0 {
		return 0
	}
	return rem
}
