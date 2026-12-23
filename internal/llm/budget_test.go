package llm

import (
	"errors"
	"math"
	"strings"
	"testing"
)

func almostEqual(a, b float64) bool {
	return math.Abs(a-b) < 1e-9
}

func TestHasKnownPricing(t *testing.T) {
	for _, model := range []string{"gpt-4o-mini", "gpt-4o", "deepseek-chat", "qwen-plus", "text-embedding-3-small", "local", "none", "ardea-local-hash-v1", "GPT-4O-MINI"} {
		if !HasKnownPricing(model) {
			t.Errorf("expected known pricing for %q", model)
		}
	}
	for _, model := range []string{"", "unknown-model-x", "custom/deepseek-flash"} {
		if HasKnownPricing(model) {
			t.Errorf("expected unknown pricing for %q", model)
		}
	}
}

func TestEstimateCostBackwardCompatibilityAndStrict(t *testing.T) {
	// Backward-compatible EstimateCost keeps the historical default-price fallback.
	got := EstimateCost("unknown-model-x", 1_000_000, 1_000_000)
	if !almostEqual(got, defaultInputPerM+defaultOutputPerM) {
		t.Fatalf("legacy fallback estimate = %v, want %v", got, defaultInputPerM+defaultOutputPerM)
	}

	gotKnown := EstimateCost("gpt-4o-mini", 1_000_000, 500_000)
	if !almostEqual(gotKnown, 0.15+0.5*0.60) {
		t.Fatalf("gpt-4o-mini estimate = %v", gotKnown)
	}

	if _, err := EstimateCostStrict("unknown-model-x", 100, 100); !errors.Is(err, ErrUnknownModelPricing) {
		t.Fatalf("strict unknown pricing err = %v, want ErrUnknownModelPricing", err)
	}
	for _, free := range []string{"local", "none", "ardea-local-hash-v1"} {
		cost, err := EstimateCostStrict(free, 12345, 6789)
		if err != nil || cost != 0 {
			t.Fatalf("free model %q: cost=%v err=%v", free, cost, err)
		}
	}
	cost, err := EstimateCostStrict("deepseek-chat", 1_000_000, 2_000_000)
	if err != nil {
		t.Fatalf("strict known pricing err = %v", err)
	}
	if !almostEqual(cost, 0.27+2*1.10) {
		t.Fatalf("deepseek-chat strict cost = %v", cost)
	}
	// Negative token counts clamp to zero.
	cost, err = EstimateCostStrict("deepseek-chat", -10, -10)
	if err != nil || cost != 0 {
		t.Fatalf("negative token strict cost=%v err=%v", cost, err)
	}
}

func TestBudgetTrackerStrictPricingToggle(t *testing.T) {
	tr := NewBudgetTracker(1.0)
	if tr.StrictPricing() {
		t.Fatal("default tracker must not enable strict pricing")
	}
	if _, err := tr.EstimateCostStrict("unknown-model-x", 10, 10); !errors.Is(err, ErrUnknownModelPricing) {
		t.Fatalf("tracker strict estimate err = %v", err)
	}
	tr.SetStrictPricing(true)
	if !tr.StrictPricing() {
		t.Fatal("SetStrictPricing(true) did not enable strict pricing")
	}
	tr.SetStrictPricing(false)
	if tr.StrictPricing() {
		t.Fatal("SetStrictPricing(false) did not disable strict pricing")
	}

	strict := NewStrictBudgetTracker(2.0)
	if !strict.StrictPricing() || strict.LimitUSD() != 2.0 {
		t.Fatalf("NewStrictBudgetTracker strict=%v limit=%v", strict.StrictPricing(), strict.LimitUSD())
	}
	// Nil trackers are safe no-ops.
	var nilTracker *BudgetTracker
	nilTracker.SetStrictPricing(true)
	if nilTracker.StrictPricing() || nilTracker.IsIncomplete() || nilTracker.IncompleteReason() != "" {
		t.Fatal("nil tracker accessors should return zero values")
	}
	if nilTracker.RecordShared(1) != nil || !almostEqual(nilTracker.Breakdown().SharedUSD, 0) {
		t.Fatal("nil tracker shared operations should be safe no-ops")
	}
}

func TestBudgetTrackerBreakdownDistinguishesCosts(t *testing.T) {
	tr := NewBudgetTracker(10.0)
	tr.RecordEstimated(0.25)
	tr.RecordEstimated(0.10)

	id, err := tr.Reserve(0.30)
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	if math.Abs(tr.Remaining()-(10.0-0.30)) > 1e-9 {
		t.Fatalf("Remaining with reservation = %v", tr.Remaining())
	}
	if err := tr.RecordReservation(id, 0.20); err != nil {
		t.Fatalf("RecordReservation: %v", err)
	}
	if err := tr.RecordShared(0.05); err != nil {
		t.Fatalf("RecordShared: %v", err)
	}

	bd := tr.Breakdown()
	if !almostEqual(bd.EstimatedUSD, 0.35) {
		t.Errorf("EstimatedUSD = %v, want 0.35", bd.EstimatedUSD)
	}
	if !almostEqual(bd.ActualUSD, 0.20) {
		t.Errorf("ActualUSD = %v, want 0.20", bd.ActualUSD)
	}
	if !almostEqual(bd.SharedUSD, 0.05) {
		t.Errorf("SharedUSD = %v, want 0.05", bd.SharedUSD)
	}
	if bd.Incomplete || tr.IsIncomplete() {
		t.Errorf("ledger should remain complete, reason=%q", tr.IncompleteReason())
	}
	if !almostEqual(tr.Spent(), 0.25) {
		t.Errorf("Spent() should include shared overhead: got %v", tr.Spent())
	}
}

func TestBudgetTrackerExhaustionAndIncomplete(t *testing.T) {
	tr := NewStrictBudgetTracker(0.50)
	if err := tr.RecordShared(0.30); err != nil {
		t.Fatalf("first shared charge: %v", err)
	}
	if err := tr.Record(0.15); err != nil {
		t.Fatalf("arm record: %v", err)
	}
	// Exceeding the shared ledger limit returns ErrBudgetExceeded and marks incomplete.
	if err := tr.RecordShared(0.10); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("over-limit shared err = %v, want ErrBudgetExceeded", err)
	}
	if !tr.IsIncomplete() {
		t.Fatal("budget exhaustion must mark ledger incomplete")
	}
	if !strings.Contains(tr.IncompleteReason(), "budget exceeded") {
		t.Fatalf("incomplete reason = %q", tr.IncompleteReason())
	}
	if !tr.Breakdown().Incomplete {
		t.Fatal("Breakdown().Incomplete should be true")
	}

	tr2 := NewBudgetTracker(0.10)
	if _, err := tr2.Reserve(0.20); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("reserve over limit err = %v", err)
	}
	if !tr2.IsIncomplete() {
		t.Fatal("reserve over limit must mark ledger incomplete")
	}
	if math.Abs(tr2.Remaining()-0.10) > 1e-9 {
		t.Fatalf("Remaining = %v, want 0.10 (failed reserve must not consume)", tr2.Remaining())
	}
}

func TestBudgetTrackerLegacyAPIAndIncompleteReason(t *testing.T) {
	tr := NewBudgetTracker(1.0)
	id, err := tr.Reserve(0.20)
	if err != nil || id == 0 {
		t.Fatalf("Reserve id=%d err=%v", id, err)
	}
	tr.ReleaseReservation(id)
	if math.Abs(tr.Remaining()-1.0) > 1e-9 {
		t.Fatalf("Remaining after release = %v", tr.Remaining())
	}
	if err := tr.Record(0.40); err != nil {
		t.Fatalf("Record: %v", err)
	}
	if !almostEqual(tr.Spent(), 0.40) || tr.LimitUSD() != 1.0 {
		t.Fatalf("Spent=%v Limit=%v", tr.Spent(), tr.LimitUSD())
	}
	tr.MarkIncomplete("first")
	tr.MarkIncomplete("second")
	tr.MarkIncomplete("first")
	reason := tr.IncompleteReason()
	if reason != "first; second" {
		t.Fatalf("IncompleteReason = %q, want deduped joined reasons", reason)
	}

	unlimited := NewBudgetTracker(0)
	if math.IsInf(unlimited.Remaining(), 1) == false {
		t.Fatal("unlimited tracker should return +Inf remaining")
	}
	if id, err := unlimited.Reserve(1000); err != nil || id != 0 {
		t.Fatalf("unlimited reserve id=%d err=%v", id, err)
	}
}
