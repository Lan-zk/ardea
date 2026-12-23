package eval

import (
	"errors"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"strings"

	"github.com/Lan-zk/ardea/internal/llm"
)

// ExpectedBlindSuiteSize is the pre-registered size of the paired blind screening suite.
const ExpectedBlindSuiteSize = 60

// FirstFailureLayer identifies the earliest layer where an evaluation case failed.
type FirstFailureLayer string

const (
	FailureLayerNone             FirstFailureLayer = "none"
	FailureLayerL0ParseAttrib    FirstFailureLayer = "L0_parse_attribution"
	FailureLayerL1CandidatePool  FirstFailureLayer = "L1_candidate_pool"
	FailureLayerL2VisibleContext FirstFailureLayer = "L2_visible_context"
	FailureLayerL3FinalGrounding FirstFailureLayer = "L3_final_grounding"
	// Short aliases kept for callers that prefer compact names.
	LayerNone               = FailureLayerNone
	LayerL0ParseAttribution = FailureLayerL0ParseAttrib
	LayerL1CandidatePool    = FailureLayerL1CandidatePool
	LayerL2VisibleContext   = FailureLayerL2VisibleContext
	LayerL3FinalGrounding   = FailureLayerL3FinalGrounding
)

// ClassifyFirstFailure returns the earliest failed layer in L0 -> L1 -> L2 -> L3 order.
func ClassifyFirstFailure(l0, l1, l2, l3 bool) FirstFailureLayer {
	switch {
	case !l0:
		return FailureLayerL0ParseAttrib
	case !l1:
		return FailureLayerL1CandidatePool
	case !l2:
		return FailureLayerL2VisibleContext
	case !l3:
		return FailureLayerL3FinalGrounding
	default:
		return FailureLayerNone
	}
}

// SevereDefect records zero-tolerance defects. Any new occurrence in the candidate arm
// vetoes admission regardless of net improvement.
type SevereDefect struct {
	CitationError        bool `json:"citation_error,omitempty"`
	OutOfScope           bool `json:"out_of_scope,omitempty"`
	AttributionInversion bool `json:"attribution_inversion,omitempty"`
}

// Any reports whether any severe defect flag is set.
func (d SevereDefect) Any() bool {
	return d.CitationError || d.OutOfScope || d.AttributionInversion
}

// BlindEvalCase describes one case in the paired blind screening suite.
type BlindEvalCase struct {
	CaseID      string `json:"case_id"`
	Question    string `json:"question"`
	GroupID     string `json:"group_id"`
	WorkID      string `json:"work_id"`
	TargetGroup string `json:"target_group"`
	// Optional TLDM-style dimensions.
	Domain     string `json:"domain,omitempty"`
	StoryWorld string `json:"story_world,omitempty"`
	StoryTime  string `json:"story_time,omitempty"`
	// PairKind labels grouped variants, e.g. "translation" or "nocha_true_false".
	PairKind string `json:"pair_kind,omitempty"`
}

// PairedCaseGroup groups same-work translations and NoCha minimal true/false pairs so
// paired analysis never splits a group across arms or holdout boundaries.
type PairedCaseGroup struct {
	GroupID     string   `json:"group_id"`
	WorkID      string   `json:"work_id"`
	TargetGroup string   `json:"target_group"`
	PairKind    string   `json:"pair_kind,omitempty"`
	CaseIDs     []string `json:"case_ids"`
}

// BuildPairedCaseGroups groups cases by GroupID (falling back to CaseID for ungrouped cases)
// preserving first-seen order.
func BuildPairedCaseGroups(cases []BlindEvalCase) []PairedCaseGroup {
	var order []string
	byID := map[string]*PairedCaseGroup{}
	for _, c := range cases {
		gid := strings.TrimSpace(c.GroupID)
		if gid == "" {
			gid = "case:" + strings.TrimSpace(c.CaseID)
		}
		g, ok := byID[gid]
		if !ok {
			g = &PairedCaseGroup{
				GroupID:     gid,
				WorkID:      c.WorkID,
				TargetGroup: c.TargetGroup,
				PairKind:    c.PairKind,
			}
			byID[gid] = g
			order = append(order, gid)
		}
		g.CaseIDs = append(g.CaseIDs, c.CaseID)
	}
	out := make([]PairedCaseGroup, 0, len(order))
	for _, gid := range order {
		out = append(out, *byID[gid])
	}
	return out
}

// ValidatePairedCaseGroups verifies every group stays inside a single work_id, target group,
// and pair kind, and that no case is assigned to multiple groups.
func ValidatePairedCaseGroups(cases []BlindEvalCase) error {
	byCase := map[string]BlindEvalCase{}
	for _, c := range cases {
		id := strings.TrimSpace(c.CaseID)
		if id == "" {
			return errors.New("blind eval: case with empty case_id")
		}
		if _, dup := byCase[id]; dup {
			return fmt.Errorf("blind eval: duplicate case_id %q", id)
		}
		byCase[id] = c
	}
	seenGroup := map[string]bool{}
	for _, c := range cases {
		gid := strings.TrimSpace(c.GroupID)
		if gid == "" {
			continue
		}
		if seenGroup[gid] {
			continue
		}
		seenGroup[gid] = true
		var members []BlindEvalCase
		for _, other := range cases {
			if strings.TrimSpace(other.GroupID) == gid {
				members = append(members, other)
			}
		}
		ref := members[0]
		for _, m := range members[1:] {
			if m.WorkID != ref.WorkID {
				return fmt.Errorf("blind eval: group %q mixes work_id %q and %q", gid, ref.WorkID, m.WorkID)
			}
			if m.TargetGroup != ref.TargetGroup {
				return fmt.Errorf("blind eval: group %q mixes target_group %q and %q", gid, ref.TargetGroup, m.TargetGroup)
			}
			if m.PairKind != ref.PairKind {
				return fmt.Errorf("blind eval: group %q mixes pair_kind %q and %q", gid, ref.PairKind, m.PairKind)
			}
		}
	}
	return nil
}

// BlindEvalArmOutput is one arm's output for a case. It deliberately carries no arm identity
// so blind graders cannot infer baseline vs candidate.
type BlindEvalArmOutput struct {
	CaseID            string            `json:"case_id"`
	Passed            bool              `json:"passed"`
	Answer            string            `json:"answer,omitempty"`
	CitedBlockIDs     []string          `json:"cited_block_ids,omitempty"`
	FirstFailureLayer FirstFailureLayer `json:"first_failure_layer,omitempty"`
	SevereDefects     SevereDefect      `json:"severe_defects,omitempty"`
	// Optional TLDM-style sub-scores (0..1, higher is better).
	DomainScore      *float64 `json:"domain_score,omitempty"`
	StoryWorldScore  *float64 `json:"story_world_score,omitempty"`
	StoryTimeScore   *float64 `json:"story_time_score,omitempty"`
	Incomplete       bool     `json:"incomplete,omitempty"`
	IncompleteReason string   `json:"incomplete_reason,omitempty"`
}

// PairedEvalResult holds the fixed baseline and candidate outputs for one paired case.
type PairedEvalResult struct {
	CaseID      string             `json:"case_id"`
	GroupID     string             `json:"group_id,omitempty"`
	WorkID      string             `json:"work_id"`
	TargetGroup string             `json:"target_group"`
	Baseline    BlindEvalArmOutput `json:"baseline"`
	Candidate   BlindEvalArmOutput `json:"candidate"`
}

// SevereDefectCounts reports new severe defects introduced by the candidate arm.
type SevereDefectCounts struct {
	CitationError        int `json:"citation_error"`
	OutOfScope           int `json:"out_of_scope"`
	AttributionInversion int `json:"attribution_inversion"`
}

// AdmissionReport is the deterministic, pre-registered decision report for paired admission.
type AdmissionReport struct {
	TargetGroup          string  `json:"target_group"`
	CandidateThresholdPP float64 `json:"candidate_threshold_pp"`
	ConfidenceLevel      float64 `json:"confidence_level"`

	TotalPairedInTargetGroup int     `json:"total_paired_in_target_group"`
	Wins                     int     `json:"wins"`
	Losses                   int     `json:"losses"`
	Ties                     int     `json:"ties"`
	Rescued                  int     `json:"rescued"`
	Regressed                int     `json:"regressed"`
	NetChangePP              float64 `json:"net_change_pp"`

	ClusterCount        int     `json:"cluster_count"`
	ClusterLowerBound   float64 `json:"cluster_lower_bound"`
	ClusterUpperBound   float64 `json:"cluster_upper_bound"`
	ClusterLowerBoundPP float64 `json:"cluster_lower_bound_pp"`
	ClusterUpperBoundPP float64 `json:"cluster_upper_bound_pp"`

	SevereDefects        SevereDefectCounts `json:"severe_defects"`
	Vetoed               bool               `json:"vetoed"`
	VetoReasons          []string           `json:"veto_reasons,omitempty"`
	Incomplete           bool               `json:"incomplete"`
	IncompleteReasons    []string           `json:"incomplete_reasons,omitempty"`
	InsufficientClusters bool               `json:"insufficient_clusters"`
	InsufficientEvidence bool               `json:"insufficient_evidence"`

	MeetsCandidateThreshold bool `json:"meets_candidate_threshold"`
	ApprovedForDefault      bool `json:"approved_for_default"`
	Approved                bool `json:"approved"`
}

// bootstrapSeed is fixed so work_id-clustered uncertainty intervals are deterministic.
const bootstrapSeed int64 = 20261118
const bootstrapResamples = 2000

// EvaluatePairedAdmission applies the pre-registered paired admission rules:
//   - target-group NetChangePP = (rescued - regressed) / total paired in target group * 100.
//     There is deliberately no "overall net positive" bypass.
//   - ANY new CitationError, OutOfScope, or AttributionInversion vetoes admission.
//   - ANY incomplete case or exhausted budget marks the report incomplete and blocks approval.
//   - Approval requires the candidate threshold, a work_id-clustered 95% CI lower bound > 0,
//     and at least minClusterCount work_id clusters.
func EvaluatePairedAdmission(results []PairedEvalResult, targetGroup string, candidateThresholdPP float64, minClusterCount int) AdmissionReport {
	rep := AdmissionReport{
		TargetGroup:          targetGroup,
		CandidateThresholdPP: candidateThresholdPP,
		ConfidenceLevel:      0.95,
	}
	if minClusterCount < 1 {
		minClusterCount = 1
	}

	type clusterAgg struct {
		net int // rescued - regressed
		n   int // paired cases in target group
	}
	clusters := map[string]*clusterAgg{}

	for _, r := range results {
		caseID := r.CaseID
		if caseID == "" {
			caseID = r.Candidate.CaseID
		}
		// Zero-tolerance severe defect veto scans every paired case, not only target group.
		for _, d := range []struct {
			name string
			base bool
			cand bool
		}{
			{"citation_error", r.Baseline.SevereDefects.CitationError, r.Candidate.SevereDefects.CitationError},
			{"out_of_scope", r.Baseline.SevereDefects.OutOfScope, r.Candidate.SevereDefects.OutOfScope},
			{"attribution_inversion", r.Baseline.SevereDefects.AttributionInversion, r.Candidate.SevereDefects.AttributionInversion},
		} {
			if d.cand && !d.base {
				rep.Vetoed = true
				switch d.name {
				case "citation_error":
					rep.SevereDefects.CitationError++
				case "out_of_scope":
					rep.SevereDefects.OutOfScope++
				case "attribution_inversion":
					rep.SevereDefects.AttributionInversion++
				}
				rep.VetoReasons = append(rep.VetoReasons, fmt.Sprintf("%s: new %s", caseID, d.name))
			}
		}
		// Any incomplete arm blocks admission.
		if r.Baseline.Incomplete || r.Candidate.Incomplete {
			rep.Incomplete = true
			reason := strings.TrimSpace(r.Candidate.IncompleteReason)
			if reason == "" {
				reason = strings.TrimSpace(r.Baseline.IncompleteReason)
			}
			if reason == "" {
				reason = "incomplete case"
			}
			rep.IncompleteReasons = append(rep.IncompleteReasons, fmt.Sprintf("%s: %s", caseID, reason))
		}
	}

	for _, r := range results {
		if r.TargetGroup != targetGroup {
			continue
		}
		rep.TotalPairedInTargetGroup++
		if r.Baseline.Incomplete || r.Candidate.Incomplete {
			continue
		}
		basePass := r.Baseline.Passed
		candPass := r.Candidate.Passed
		switch {
		case !basePass && candPass:
			rep.Wins++
			rep.Rescued++
		case basePass && !candPass:
			rep.Losses++
			rep.Regressed++
		default:
			rep.Ties++
		}
		clusterKey := strings.TrimSpace(r.WorkID)
		if clusterKey == "" {
			clusterKey = "case:" + r.CaseID
		}
		agg := clusters[clusterKey]
		if agg == nil {
			agg = &clusterAgg{}
			clusters[clusterKey] = agg
		}
		agg.n++
		switch {
		case !basePass && candPass:
			agg.net++
		case basePass && !candPass:
			agg.net--
		}
	}

	if rep.TotalPairedInTargetGroup > 0 {
		rep.NetChangePP = float64(rep.Rescued-rep.Regressed) / float64(rep.TotalPairedInTargetGroup) * 100.0
	}

	keys := make([]string, 0, len(clusters))
	netByKey := make(map[string]int, len(clusters))
	nByKey := make(map[string]int, len(clusters))
	for k, agg := range clusters {
		if agg.n > 0 {
			keys = append(keys, k)
			netByKey[k] = agg.net
			nByKey[k] = agg.n
		}
	}
	sort.Strings(keys)
	rep.ClusterCount = len(keys)
	rep.ClusterLowerBound, rep.ClusterUpperBound = workIDClusterCIImpl(keys, netByKey, nByKey)
	rep.ClusterLowerBoundPP = rep.ClusterLowerBound
	rep.ClusterUpperBoundPP = rep.ClusterUpperBound

	rep.InsufficientClusters = rep.ClusterCount < minClusterCount
	rep.InsufficientEvidence = rep.TotalPairedInTargetGroup == 0 || rep.InsufficientClusters
	rep.MeetsCandidateThreshold = rep.TotalPairedInTargetGroup > 0 && rep.NetChangePP >= candidateThresholdPP

	rep.Approved = !rep.Vetoed && !rep.Incomplete && !rep.InsufficientEvidence &&
		rep.MeetsCandidateThreshold && rep.ClusterLowerBound > 0
	rep.ApprovedForDefault = rep.Approved
	return rep
}

// workIDClusterCIImpl computes a deterministic 95% percentile bootstrap CI of NetChangePP by
// resampling work_id clusters with replacement.
func workIDClusterCIImpl(keys []string, netByKey map[string]int, nByKey map[string]int) (float64, float64) {
	if len(keys) == 0 {
		return 0, 0
	}
	rng := rand.New(rand.NewSource(bootstrapSeed))
	samples := make([]float64, 0, bootstrapResamples)
	for s := 0; s < bootstrapResamples; s++ {
		totalNet, totalN := 0, 0
		for range keys {
			k := keys[rng.Intn(len(keys))]
			totalNet += netByKey[k]
			totalN += nByKey[k]
		}
		if totalN == 0 {
			samples = append(samples, 0)
			continue
		}
		samples = append(samples, float64(totalNet)/float64(totalN)*100.0)
	}
	sort.Float64s(samples)
	return percentileSorted(samples, 0.025), percentileSorted(samples, 0.975)
}

func percentileSorted(sorted []float64, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	if q <= 0 {
		return sorted[0]
	}
	if q >= 1 {
		return sorted[len(sorted)-1]
	}
	pos := q * float64(len(sorted)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return sorted[lo]
	}
	frac := pos - float64(lo)
	return sorted[lo]*(1-frac) + sorted[hi]*frac
}

// RandomizeBlindOrder returns a deterministically shuffled copy of cases (seeded Fisher-Yates).
// The input slice is not modified and outputs carry no arm identity.
func RandomizeBlindOrder(cases []BlindEvalCase, seed int64) []BlindEvalCase {
	out := make([]BlindEvalCase, len(cases))
	copy(out, cases)
	ops := blindShuffleOps(len(out), seed)
	for _, op := range ops {
		out[op.i], out[op.j] = out[op.j], out[op.i]
	}
	return out
}

// UnshuffleBlindOrder reverses RandomizeBlindOrder for the same seed, recovering the original order.
func UnshuffleBlindOrder(ordered []BlindEvalCase, seed int64) []BlindEvalCase {
	out := make([]BlindEvalCase, len(ordered))
	copy(out, ordered)
	ops := blindShuffleOps(len(out), seed)
	for k := len(ops) - 1; k >= 0; k-- {
		op := ops[k]
		out[op.i], out[op.j] = out[op.j], out[op.i]
	}
	return out
}

type shuffleOp struct{ i, j int }

func blindShuffleOps(n int, seed int64) []shuffleOp {
	if n <= 1 {
		return nil
	}
	state := uint64(seed)
	if state == 0 {
		state = 0x9e3779b97f4a7c15
	}
	next := func() uint64 {
		state ^= state << 13
		state ^= state >> 7
		state ^= state << 17
		return state
	}
	ops := make([]shuffleOp, 0, n-1)
	for i := n - 1; i > 0; i-- {
		j := int(next() % uint64(i+1))
		ops = append(ops, shuffleOp{i: i, j: j})
	}
	return ops
}

// ValidateWorkIDHoldoutIsolation verifies no work_id leaks between tuning/dev and holdout sets.
func ValidateWorkIDHoldoutIsolation(devWorkIDs, holdoutWorkIDs []string) error {
	dev := map[string]bool{}
	for _, id := range devWorkIDs {
		if id = strings.TrimSpace(id); id != "" {
			dev[id] = true
		}
	}
	leakedSet := map[string]bool{}
	for _, id := range holdoutWorkIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if dev[id] {
			leakedSet[id] = true
		}
	}
	if len(leakedSet) == 0 {
		return nil
	}
	leaked := make([]string, 0, len(leakedSet))
	for id := range leakedSet {
		leaked = append(leaked, id)
	}
	sort.Strings(leaked)
	return fmt.Errorf("holdout isolation violated: work_id(s) leak across dev and holdout: %s", strings.Join(leaked, ", "))
}

// ValidateCasesHoldoutIsolation extracts work_ids from dev/holdout case sets and validates isolation.
func ValidateCasesHoldoutIsolation(devCases, holdoutCases []BlindEvalCase) error {
	dev := make([]string, 0, len(devCases))
	for _, c := range devCases {
		dev = append(dev, c.WorkID)
	}
	holdout := make([]string, 0, len(holdoutCases))
	for _, c := range holdoutCases {
		holdout = append(holdout, c.WorkID)
	}
	return ValidateWorkIDHoldoutIsolation(dev, holdout)
}

// SharedBudgetCharge captures a reservation taken against a shared llm.BudgetTracker.
type SharedBudgetCharge struct {
	ReservationID uint64
	EstimatedUSD  float64
	Model         string
}

// ReserveSharedBudget estimates cost (strictly when tracker.StrictPricing() is enabled) and
// reserves it against the shared ledger. Unknown pricing marks the ledger incomplete and
// returns llm.ErrUnknownModelPricing; exhausted budget also marks it incomplete.
func ReserveSharedBudget(tracker *llm.BudgetTracker, model string, promptTokens, completionTokens int) (SharedBudgetCharge, error) {
	charge := SharedBudgetCharge{Model: model}
	if tracker == nil {
		return charge, nil
	}
	var (
		est float64
		err error
	)
	if tracker.StrictPricing() {
		est, err = tracker.EstimateCostStrict(model, promptTokens, completionTokens)
		if err != nil {
			tracker.MarkIncomplete("unknown model pricing: " + model)
			return charge, err
		}
	} else {
		est = llm.EstimateCost(model, promptTokens, completionTokens)
	}
	tracker.RecordEstimated(est)
	id, err := tracker.Reserve(est)
	if err != nil {
		tracker.MarkIncomplete("budget exceeded")
		return charge, err
	}
	charge.ReservationID = id
	charge.EstimatedUSD = est
	return charge, nil
}

// SettleSharedBudget commits the actual (or estimated) cost for a previously reserved charge.
func SettleSharedBudget(tracker *llm.BudgetTracker, charge SharedBudgetCharge, actualUSD float64) error {
	if tracker == nil {
		return nil
	}
	err := tracker.RecordReservation(charge.ReservationID, actualUSD)
	if err != nil {
		tracker.MarkIncomplete("budget exceeded")
	}
	return err
}

// ReleaseSharedBudget releases an unused reservation without charging the ledger.
func ReleaseSharedBudget(tracker *llm.BudgetTracker, charge SharedBudgetCharge) {
	if tracker == nil {
		return
	}
	tracker.ReleaseReservation(charge.ReservationID)
}

// RecordSharedOverhead charges shared phases (indexing, retries, judge) to the shared ledger.
func RecordSharedOverhead(tracker *llm.BudgetTracker, phase string, costUSD float64) error {
	if tracker == nil {
		return nil
	}
	if err := tracker.RecordShared(costUSD); err != nil {
		label := strings.TrimSpace(phase)
		if label == "" {
			label = "shared"
		}
		tracker.MarkIncomplete(label + ": budget exceeded")
		return err
	}
	return nil
}

// CheckBudgetReady verifies the shared ledger is usable before an eval run starts.
func CheckBudgetReady(tracker *llm.BudgetTracker) error {
	if tracker == nil {
		return nil
	}
	if tracker.IsIncomplete() {
		reason := tracker.IncompleteReason()
		if reason == "" {
			reason = "ledger incomplete"
		}
		return fmt.Errorf("eval budget incomplete: %s", reason)
	}
	return nil
}

// PairedSuiteBudgetSummary renders the shared-ledger breakdown for reports.
func PairedSuiteBudgetSummary(tracker *llm.BudgetTracker) llm.CostBreakdown {
	if tracker == nil {
		return llm.CostBreakdown{}
	}
	return tracker.Breakdown()
}
