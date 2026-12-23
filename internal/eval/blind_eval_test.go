package eval

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/llm"
)

func pairedCase(id, group, work, target string, basePass, candPass bool) PairedEvalResult {
	return PairedEvalResult{
		CaseID:      id,
		GroupID:     group,
		WorkID:      work,
		TargetGroup: target,
		Baseline:    BlindEvalArmOutput{CaseID: id, Passed: basePass},
		Candidate:   BlindEvalArmOutput{CaseID: id, Passed: candPass},
	}
}

func TestNetChangePPFormulaAndNoOverallNetPositiveBypass(t *testing.T) {
	// Target group "A": total 4 paired, rescued 2, regressed 1 => (2-1)/4*100 = +25pp.
	results := []PairedEvalResult{
		pairedCase("a1", "a1", "w1", "A", false, true),
		pairedCase("a2", "a2", "w1", "A", false, true),
		pairedCase("a3", "a3", "w2", "A", true, false),
		pairedCase("a4", "a4", "w2", "A", true, true),
	}
	rep := EvaluatePairedAdmission(results, "A", 10, 1)
	if rep.TotalPairedInTargetGroup != 4 || rep.Rescued != 2 || rep.Regressed != 1 {
		t.Fatalf("counts = total %d rescued %d regressed %d", rep.TotalPairedInTargetGroup, rep.Rescued, rep.Regressed)
	}
	if math.Abs(rep.NetChangePP-25.0) > 1e-9 {
		t.Fatalf("NetChangePP = %v, want 25", rep.NetChangePP)
	}
	if rep.Wins != 2 || rep.Losses != 1 || rep.Ties != 1 {
		t.Fatalf("W/L/T = %d/%d/%d", rep.Wins, rep.Losses, rep.Ties)
	}

	// Overall net strongly positive in another group must NOT rescue a target group that is net zero/negative.
	mixed := []PairedEvalResult{
		pairedCase("t1", "t1", "tw1", "target", false, true),
		pairedCase("t2", "t2", "tw2", "target", true, false),
	}
	for i := 0; i < 10; i++ {
		mixed = append(mixed, pairedCase("other"+string(rune('a'+i)), "og", "ow", "other", false, true))
	}
	rep2 := EvaluatePairedAdmission(mixed, "target", 10, 1)
	if rep2.NetChangePP != 0 {
		t.Fatalf("target NetChangePP = %v, want 0 (other group must not leak in)", rep2.NetChangePP)
	}
	if rep2.TotalPairedInTargetGroup != 2 || rep2.Rescued != 1 || rep2.Regressed != 1 {
		t.Fatalf("target counts wrong: %+v", rep2)
	}
	if rep2.Approved || rep2.ApprovedForDefault || rep2.MeetsCandidateThreshold {
		t.Fatalf("overall-positive bypass leaked into approval: %+v", rep2)
	}

	// Negative target group with huge gains elsewhere must also be rejected.
	neg := []PairedEvalResult{
		pairedCase("n1", "n1", "nw1", "target", true, false),
		pairedCase("n2", "n2", "nw2", "target", true, false),
	}
	for i := 0; i < 10; i++ {
		neg = append(neg, pairedCase("og"+string(rune('a'+i)), "og", "ow", "other", false, true))
	}
	rep3 := EvaluatePairedAdmission(neg, "target", 10, 1)
	if rep3.NetChangePP != -100 {
		t.Fatalf("target NetChangePP = %v, want -100", rep3.NetChangePP)
	}
	if rep3.Approved {
		t.Fatalf("negative target group approved: %+v", rep3)
	}
}

func TestEvaluatePairedAdmissionThresholdAndClusters(t *testing.T) {
	// 5 work clusters, each with 2 cases; one rescued per cluster => 5/10 = +50pp, lower bound > 0.
	var results []PairedEvalResult
	for _, w := range []string{"w1", "w2", "w3", "w4", "w5"} {
		results = append(results,
			pairedCase(w+"-q1", w+"-g1", w, "target", false, true),
			pairedCase(w+"-q2", w+"-g2", w, "target", true, true),
		)
	}
	rep := EvaluatePairedAdmission(results, "target", 10, 3)
	if rep.ClusterCount != 5 {
		t.Fatalf("ClusterCount = %d, want 5", rep.ClusterCount)
	}
	if math.Abs(rep.NetChangePP-50) > 1e-9 || !rep.MeetsCandidateThreshold {
		t.Fatalf("NetChangePP=%v meets=%v", rep.NetChangePP, rep.MeetsCandidateThreshold)
	}
	if rep.ClusterLowerBound <= 0 || rep.ClusterUpperBound < rep.ClusterLowerBound {
		t.Fatalf("CI bounds = [%v, %v], want positive ordered bounds", rep.ClusterLowerBound, rep.ClusterUpperBound)
	}
	if !rep.Approved || !rep.ApprovedForDefault {
		t.Fatalf("expected approval: %+v", rep)
	}

	// Insufficient clusters blocks approval.
	repFew := EvaluatePairedAdmission(results, "target", 10, 6)
	if !repFew.InsufficientClusters || !repFew.InsufficientEvidence || repFew.Approved {
		t.Fatalf("minClusterCount=6 should block approval: %+v", repFew)
	}

	// Higher candidate threshold blocks approval.
	repHigh := EvaluatePairedAdmission(results, "target", 60, 3)
	if repHigh.MeetsCandidateThreshold || repHigh.Approved {
		t.Fatalf("threshold 60 should block approval: %+v", repHigh)
	}

	// Empty target group never approves by default.
	repEmpty := EvaluatePairedAdmission(results, "missing", 10, 1)
	if !repEmpty.InsufficientEvidence || repEmpty.Approved || repEmpty.NetChangePP != 0 {
		t.Fatalf("empty target group report: %+v", repEmpty)
	}
}

func TestEvaluatePairedAdmissionDeterministicClusterCI(t *testing.T) {
	var results []PairedEvalResult
	// Mixed per-cluster outcomes: 6 clusters with varying deltas.
	pattern := []struct {
		work string
		base []bool
		cand []bool
	}{
		{"w1", []bool{false, true}, []bool{true, true}},
		{"w2", []bool{false, false}, []bool{true, false}},
		{"w3", []bool{true, true}, []bool{true, true}},
		{"w4", []bool{false, true}, []bool{true, true}},
		{"w5", []bool{true, false}, []bool{false, true}},
		{"w6", []bool{false, false}, []bool{true, true}},
	}
	for _, p := range pattern {
		for i := range p.base {
			id := p.work + "-" + string(rune('a'+i))
			results = append(results, pairedCase(id, id, p.work, "target", p.base[i], p.cand[i]))
		}
	}
	rep1 := EvaluatePairedAdmission(results, "target", 0, 1)
	rep2 := EvaluatePairedAdmission(results, "target", 0, 1)
	if rep1.ClusterLowerBound != rep2.ClusterLowerBound || rep1.ClusterUpperBound != rep2.ClusterUpperBound {
		t.Fatalf("CI not deterministic: %v vs %v", rep1, rep2)
	}
	if rep1.ClusterLowerBound > rep1.ClusterUpperBound {
		t.Fatalf("lower %v > upper %v", rep1.ClusterLowerBound, rep1.ClusterUpperBound)
	}
	if rep1.ClusterCount != 6 {
		t.Fatalf("ClusterCount = %d, want 6", rep1.ClusterCount)
	}

	// Reversing input order must not change the report (clusters are sorted before resampling).
	rev := make([]PairedEvalResult, len(results))
	for i := range results {
		rev[len(results)-1-i] = results[i]
	}
	repRev := EvaluatePairedAdmission(rev, "target", 0, 1)
	if rep1.ClusterLowerBound != repRev.ClusterLowerBound || rep1.ClusterUpperBound != repRev.ClusterUpperBound {
		t.Fatalf("CI depends on input order: %v vs %v", rep1.ClusterLowerBound, repRev.ClusterLowerBound)
	}
	if rep1.NetChangePP != repRev.NetChangePP {
		t.Fatalf("NetChangePP depends on input order")
	}
}

func TestEvaluatePairedAdmissionZeroToleranceVeto(t *testing.T) {
	baseResults := func() []PairedEvalResult {
		var rs []PairedEvalResult
		for _, w := range []string{"w1", "w2", "w3"} {
			rs = append(rs,
				pairedCase(w+"-1", w+"-g", w, "target", false, true),
				pairedCase(w+"-2", w+"-g2", w, "target", true, true),
			)
		}
		return rs
	}

	for _, tc := range []struct {
		name  string
		apply func(*SevereDefect)
		count func(SevereDefectCounts) int
	}{
		{"citation_error", func(d *SevereDefect) { d.CitationError = true }, func(c SevereDefectCounts) int { return c.CitationError }},
		{"out_of_scope", func(d *SevereDefect) { d.OutOfScope = true }, func(c SevereDefectCounts) int { return c.OutOfScope }},
		{"attribution_inversion", func(d *SevereDefect) { d.AttributionInversion = true }, func(c SevereDefectCounts) int { return c.AttributionInversion }},
	} {
		rs := baseResults()
		tc.apply(&rs[0].Candidate.SevereDefects)
		rep := EvaluatePairedAdmission(rs, "target", 10, 3)
		if !rep.Vetoed {
			t.Fatalf("%s: expected Vetoed", tc.name)
		}
		if rep.Approved || rep.ApprovedForDefault {
			t.Fatalf("%s: severe defect must veto even with strong net gain: %+v", tc.name, rep)
		}
		if tc.count(rep.SevereDefects) != 1 {
			t.Fatalf("%s: defect count = %+v", tc.name, rep.SevereDefects)
		}
		if len(rep.VetoReasons) == 0 || !strings.Contains(strings.Join(rep.VetoReasons, ";"), tc.name) {
			t.Fatalf("%s: missing veto reason: %v", tc.name, rep.VetoReasons)
		}

		// A pre-existing baseline defect that does not worsen must not veto.
		pre := baseResults()
		tc.apply(&pre[0].Baseline.SevereDefects)
		tc.apply(&pre[0].Candidate.SevereDefects)
		repPre := EvaluatePairedAdmission(pre, "target", 10, 3)
		if repPre.Vetoed || !repPre.Approved {
			t.Fatalf("%s: pre-existing unchanged defect should not veto: %+v", tc.name, repPre)
		}
	}

	// Veto applies even when the defective case is outside the target group.
	out := baseResults()
	out = append(out, pairedCase("o1", "og", "ow", "other", true, true))
	out[len(out)-1].Candidate.SevereDefects.OutOfScope = true
	repOut := EvaluatePairedAdmission(out, "target", 10, 3)
	if !repOut.Vetoed || repOut.Approved {
		t.Fatalf("out-of-target severe defect must still veto: %+v", repOut)
	}
}

func TestEvaluatePairedAdmissionIncompleteBlocksApproval(t *testing.T) {
	var results []PairedEvalResult
	for _, w := range []string{"w1", "w2", "w3"} {
		results = append(results,
			pairedCase(w+"-1", w+"-g", w, "target", false, true),
			pairedCase(w+"-2", w+"-g2", w, "target", true, true),
		)
	}
	results[2].Candidate.Incomplete = true
	results[2].Candidate.IncompleteReason = "budget exceeded"
	rep := EvaluatePairedAdmission(results, "target", 10, 3)
	if !rep.Incomplete || rep.Approved || rep.ApprovedForDefault {
		t.Fatalf("incomplete run must not approve: %+v", rep)
	}
	if len(rep.IncompleteReasons) != 1 || !strings.Contains(rep.IncompleteReasons[0], "budget exceeded") {
		t.Fatalf("incomplete reasons = %v", rep.IncompleteReasons)
	}
	// Incomplete cases are excluded from the paired outcome denominator.
	if rep.TotalPairedInTargetGroup != 6 || rep.Wins != 2 || rep.Ties != 3 {
		t.Fatalf("counts with incomplete case: total=%d wins=%d ties=%d", rep.TotalPairedInTargetGroup, rep.Wins, rep.Ties)
	}
}

func TestValidateWorkIDHoldoutIsolation(t *testing.T) {
	if err := ValidateWorkIDHoldoutIsolation([]string{"w1", "w2"}, []string{"w3", "w4"}); err != nil {
		t.Fatalf("disjoint work IDs rejected: %v", err)
	}
	err := ValidateWorkIDHoldoutIsolation([]string{"w1", " w2 "}, []string{"w2", "w3"})
	if err == nil || !strings.Contains(err.Error(), "w2") {
		t.Fatalf("leaked work_id error = %v", err)
	}
	dev := []BlindEvalCase{{CaseID: "d1", WorkID: "w1"}, {CaseID: "d2", WorkID: "w2"}}
	holdout := []BlindEvalCase{{CaseID: "h1", WorkID: "w2"}}
	if err := ValidateCasesHoldoutIsolation(dev, holdout); err == nil {
		t.Fatal("expected case-based holdout isolation error")
	}
	if err := ValidateCasesHoldoutIsolation(dev, []BlindEvalCase{{CaseID: "h1", WorkID: "w9"}}); err != nil {
		t.Fatalf("disjoint cases rejected: %v", err)
	}
}

func TestRandomizeBlindOrderDeterministicAndReversible(t *testing.T) {
	cases := []BlindEvalCase{
		{CaseID: "c1", WorkID: "w1"},
		{CaseID: "c2", WorkID: "w1"},
		{CaseID: "c3", WorkID: "w2"},
		{CaseID: "c4", WorkID: "w2"},
		{CaseID: "c5", WorkID: "w3"},
		{CaseID: "c6", WorkID: "w4"},
		{CaseID: "c7", WorkID: "w5"},
		{CaseID: "c8", WorkID: "w6"},
	}
	original := make([]BlindEvalCase, len(cases))
	copy(original, cases)

	shuf1 := RandomizeBlindOrder(cases, 42)
	shuf2 := RandomizeBlindOrder(cases, 42)
	for i := range cases {
		if cases[i].CaseID != original[i].CaseID {
			t.Fatalf("input mutated at %d", i)
		}
		if shuf1[i].CaseID != shuf2[i].CaseID {
			t.Fatalf("same seed produced different orders at %d", i)
		}
	}
	shufOther := RandomizeBlindOrder(cases, 43)
	same := true
	for i := range cases {
		if shuf1[i].CaseID != shufOther[i].CaseID {
			same = false
			break
		}
	}
	if same {
		t.Fatal("different seeds produced identical order for 8 cases")
	}

	seen := map[string]int{}
	for _, c := range shuf1 {
		seen[c.CaseID]++
	}
	for _, c := range cases {
		if seen[c.CaseID] != 1 {
			t.Fatalf("shuffled order is not a permutation: %v", seen)
		}
	}

	restored := UnshuffleBlindOrder(shuf1, 42)
	for i := range cases {
		if restored[i].CaseID != original[i].CaseID {
			t.Fatalf("unshuffle mismatch at %d: got %s want %s", i, restored[i].CaseID, original[i].CaseID)
		}
	}
}

func TestPairedCaseGroupsAndValidation(t *testing.T) {
	cases := []BlindEvalCase{
		{CaseID: "t1-a", GroupID: "t1", WorkID: "w1", TargetGroup: "g", PairKind: "translation"},
		{CaseID: "t1-b", GroupID: "t1", WorkID: "w1", TargetGroup: "g", PairKind: "translation"},
		{CaseID: "n1-true", GroupID: "n1", WorkID: "w2", TargetGroup: "g", PairKind: "nocha_true_false"},
		{CaseID: "n1-false", GroupID: "n1", WorkID: "w2", TargetGroup: "g", PairKind: "nocha_true_false"},
		{CaseID: "solo"},
	}
	if err := ValidatePairedCaseGroups(cases); err != nil {
		t.Fatalf("valid groups rejected: %v", err)
	}
	groups := BuildPairedCaseGroups(cases)
	if len(groups) != 3 {
		t.Fatalf("groups = %+v", groups)
	}
	if groups[0].GroupID != "t1" || len(groups[0].CaseIDs) != 2 || groups[2].GroupID != "case:solo" {
		t.Fatalf("unexpected groups: %+v", groups)
	}

	bad := []BlindEvalCase{
		{CaseID: "x1", GroupID: "mix", WorkID: "w1", TargetGroup: "g"},
		{CaseID: "x2", GroupID: "mix", WorkID: "w2", TargetGroup: "g"},
	}
	if err := ValidatePairedCaseGroups(bad); err == nil {
		t.Fatal("mixed work_id group should fail validation")
	}
	dup := []BlindEvalCase{{CaseID: "d", WorkID: "w1"}, {CaseID: "d", WorkID: "w1"}}
	if err := ValidatePairedCaseGroups(dup); err == nil {
		t.Fatal("duplicate case_id should fail validation")
	}
}

func TestClassifyFirstFailureOrder(t *testing.T) {
	if got := ClassifyFirstFailure(true, true, true, true); got != FailureLayerNone {
		t.Fatalf("got %v", got)
	}
	if got := ClassifyFirstFailure(false, true, true, true); got != FailureLayerL0ParseAttrib {
		t.Fatalf("got %v", got)
	}
	if got := ClassifyFirstFailure(true, false, true, true); got != FailureLayerL1CandidatePool {
		t.Fatalf("got %v", got)
	}
	if got := ClassifyFirstFailure(true, true, false, true); got != FailureLayerL2VisibleContext {
		t.Fatalf("got %v", got)
	}
	if got := ClassifyFirstFailure(true, true, true, false); got != FailureLayerL3FinalGrounding {
		t.Fatalf("got %v", got)
	}
	if string(FailureLayerL0ParseAttrib) != "L0_parse_attribution" || string(FailureLayerL1CandidatePool) != "L1_candidate_pool" ||
		string(FailureLayerL2VisibleContext) != "L2_visible_context" || string(FailureLayerL3FinalGrounding) != "L3_final_grounding" {
		t.Fatal("first-failure layer labels drifted from contract")
	}
}

func TestSharedBudgetUnknownPricingPausesAndExhaustionMarksIncomplete(t *testing.T) {
	// Unknown pricing under strict tracker pauses with ErrUnknownModelPricing and marks incomplete.
	strict := llm.NewStrictBudgetTracker(1.0)
	if _, err := ReserveSharedBudget(strict, "mystery-model-x", 1000, 1000); !errors.Is(err, llm.ErrUnknownModelPricing) {
		t.Fatalf("err = %v, want ErrUnknownModelPricing", err)
	}
	if !strict.IsIncomplete() || !strings.Contains(strict.IncompleteReason(), "unknown model pricing") {
		t.Fatalf("strict tracker not marked incomplete: %v %q", strict.IsIncomplete(), strict.IncompleteReason())
	}
	if err := CheckBudgetReady(strict); err == nil {
		t.Fatal("CheckBudgetReady should fail for incomplete ledger")
	}

	// Non-strict tracker falls back to EstimateCost and reserves successfully.
	legacy := llm.NewBudgetTracker(1.0)
	charge, err := ReserveSharedBudget(legacy, "mystery-model-x", 1000, 1000)
	if err != nil {
		t.Fatalf("legacy reserve err = %v", err)
	}
	if charge.ReservationID == 0 || charge.EstimatedUSD <= 0 {
		t.Fatalf("charge = %+v", charge)
	}
	if err := SettleSharedBudget(legacy, charge, 0.001); err != nil {
		t.Fatalf("settle err = %v", err)
	}
	bd := legacy.Breakdown()
	if bd.EstimatedUSD <= 0 || math.Abs(bd.ActualUSD-0.001) > 1e-12 || bd.Incomplete {
		t.Fatalf("breakdown after settle = %+v", bd)
	}

	// Strict known pricing reserves fine.
	strictOk := llm.NewStrictBudgetTracker(1.0)
	okCharge, err := ReserveSharedBudget(strictOk, "gpt-4o-mini", 1_000_000, 0)
	if err != nil {
		t.Fatalf("strict known reserve err = %v", err)
	}
	if math.Abs(okCharge.EstimatedUSD-0.15) > 1e-9 {
		t.Fatalf("estimated = %v, want 0.15", okCharge.EstimatedUSD)
	}
	ReleaseSharedBudget(strictOk, okCharge)
	if strictOk.IsIncomplete() {
		t.Fatal("releasing a reservation must not mark incomplete")
	}

	// Shared overhead exceeding the ledger limit marks incomplete and returns ErrBudgetExceeded.
	tiny := llm.NewStrictBudgetTracker(0.01)
	if err := RecordSharedOverhead(tiny, "index", 0.02); !errors.Is(err, llm.ErrBudgetExceeded) {
		t.Fatalf("overhead err = %v, want ErrBudgetExceeded", err)
	}
	if !tiny.IsIncomplete() || !strings.Contains(tiny.IncompleteReason(), "index") {
		t.Fatalf("tiny tracker: incomplete=%v reason=%q", tiny.IsIncomplete(), tiny.IncompleteReason())
	}

	// Exhausted reservation marks incomplete.
	exhaust := llm.NewBudgetTracker(0.05)
	if _, err := ReserveSharedBudget(exhaust, "gpt-4o-mini", 1_000_000, 0); !errors.Is(err, llm.ErrBudgetExceeded) {
		t.Fatalf("exhaust err = %v", err)
	}
	if !exhaust.IsIncomplete() {
		t.Fatal("exhausted tracker must be incomplete")
	}

	// Nil tracker helpers are safe no-ops.
	if _, err := ReserveSharedBudget(nil, "x", 1, 1); err != nil {
		t.Fatalf("nil reserve err = %v", err)
	}
	if err := CheckBudgetReady(nil); err != nil {
		t.Fatalf("nil ready err = %v", err)
	}
	if bd := PairedSuiteBudgetSummary(nil); bd != (llm.CostBreakdown{}) {
		t.Fatalf("nil breakdown = %+v", bd)
	}
}
