package yaccimport

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// ReportDetail values control whether per-rule/per-alternative manifest audit
// inventories are emitted in Report.
const (
	ReportDetailSummary = "summary"
	ReportDetailFull    = "full"
)

// ManifestSummaryCounts records lightweight reconciliation totals when a
// selection manifest is applied. Fields are non-omitempty so a manifest with
// zero exclusions explicitly reports 0 rather than being indistinguishable from
// a non-manifest run.
type ManifestSummaryCounts struct {
	RetainedProductions  int `json:"retainedProductions"`
	ExcludedProductions  int `json:"excludedProductions"`
	RetainedAlternatives int `json:"retainedAlternatives"`
	ExcludedAlternatives int `json:"excludedAlternatives"`
}

// ConvertOptions configures closure extraction, desugaring, and reporting.
type ConvertOptions struct {
	// Roots names the entry nonterminals to extract. When empty, Manifest.Roots
	// is used if present, else Grammar.Start, otherwise the first production.
	Roots []string
	// ReportOnly computes the complete reachability and cycle analysis report
	// without failing when unlowered non-list left recursion or indirect cycles
	// are present (leaving ConvertResult.Prosa empty when not compilable).
	ReportOnly bool
	// InputSHA256 optionally records the SHA-256 hex digest of the raw .y input
	// in the conversion report.
	InputSHA256 string
	// ChoicePolicy selects target Prosa choice semantics ("first" or "longest").
	// Defaults to Manifest.ChoicePolicy when set, otherwise "first".
	ChoicePolicy string
	// ReportDetail controls manifest inventory verbosity ("summary" or "full").
	// Empty defaults to "full" for library callers; CLI tools may default to
	// "summary" to omit verbose per-rule/per-alternative line inventories while
	// preserving ManifestCounts.
	ReportDetail string
	// Augmentations optionally merges grammar-neutral external rule/token
	// category augmentations into the grammar before closure extraction (after
	// manifest exclusions are validated against the upstream .y grammar).
	Augmentations []*CategoryAugmentation
	// Manifest optionally filters roots, excluded rules, and excluded 0-based
	// alternatives deterministically before closure pruning.
	Manifest *SelectManifest
}

// PrecRuleRef records a reachable production alternative carrying %prec.
type PrecRuleRef struct {
	Rule string `json:"rule"`
	Line int    `json:"line"`
	Prec string `json:"prec"`
}

// GreedyOverlapRef records an optional, list, or factored-prefix boundary whose
// FIRST set overlaps its FOLLOW set, where greedy ordered-choice lowering can
// consume a required following token.
type GreedyOverlapRef struct {
	Rule   string   `json:"rule"`
	Kind   string   `json:"kind"`
	Tokens []string `json:"tokens"`
}

// Report is the deterministic structured conversion and diagnostic summary.
type Report struct {
	InputSHA256           string                  `json:"inputSha256,omitempty"`
	Augmentations         []AugmentationReportRef `json:"augmentations,omitempty"`
	ChoicePolicy          string                  `json:"choicePolicy,omitempty"`
	TotalProductions      int                     `json:"totalProductions"`
	TotalAlternatives     int                     `json:"totalAlternatives"`
	Roots                 []string                `json:"roots"`
	ReachableProductions  int                     `json:"reachableProductions"`
	ReachableAlternatives int                     `json:"reachableAlternatives"`
	AddedProductions      int                     `json:"addedProductions,omitempty"`
	AddedAlternatives     int                     `json:"addedAlternatives,omitempty"`
	DesugaredLists        []string                `json:"desugaredLists"`
	DesugaredNullables    []string                `json:"desugaredNullables"`
	LoweredPrecRules      []LoweredPrecRef        `json:"loweredPrecRules,omitempty"`
	LoweredSCCs           []LoweredSCCRef         `json:"loweredSCCs,omitempty"`
	LoweredNonOpPrec      []LoweredNonOpPrecRef   `json:"loweredNonOpPrec,omitempty"`
	UnfactoredNonOpPrec   []PrecRuleRef           `json:"unfactoredNonOpPrec,omitempty"`
	ManifestCounts        *ManifestSummaryCounts  `json:"manifestCounts,omitempty"`
	RetainedRules         []RetainedRuleRef       `json:"retainedRules,omitempty"`
	ExcludedRules         []ExcludedRuleRef       `json:"excludedRules,omitempty"`
	ExcludedAlts          []ExcludedAltRef        `json:"excludedAlts,omitempty"`
	SanitizedNames        map[string]string       `json:"sanitizedNames,omitempty"`
	ExternalTokens        []string                `json:"externalTokens"`
	InlineLiterals        []string                `json:"inlineLiterals"`
	NonListLeftRecursive  []string                `json:"nonListLeftRecursive"`
	IndirectLeftRecursive [][]string              `json:"indirectLeftRecursive"`
	EmptyRoots            []string                `json:"emptyRoots"`
	GreedyOverlaps        []GreedyOverlapRef      `json:"greedyOverlaps"`
	PrecAnnotatedRules    []PrecRuleRef           `json:"precAnnotatedRules"`
	Compilable            bool                    `json:"compilable"`
}

// ConvertResult holds the emitted Prosa fragment source (when compilable and
// not suppressed by unlowered cycles) alongside the structured Report.
type ConvertResult struct {
	Prosa  string
	Report Report
}

// SHA256Hex returns the lowercase hex SHA-256 digest of data.
func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Convert extracts the exact reachable closure from opts.Roots, classifies and
// desugars direct left-recursive lists, operator-precedence rules, mutual
// binary-operator SCCs, non-operator %prec reductions, and nullable rules,
// detects remaining unsupported cycles, and emits deterministic Prosa fragment
// source when compilable.
func Convert(g *Grammar, opts ConvertOptions) (ConvertResult, error) {
	if g == nil || len(g.Productions) == 0 {
		return ConvertResult{}, fmt.Errorf("empty grammar")
	}

	origTotalProds := len(g.Productions)
	origTotalAlts := g.TotalAlternatives()

	choicePolicy := opts.ChoicePolicy
	if choicePolicy == "" && opts.Manifest != nil && opts.Manifest.ChoicePolicy != "" {
		choicePolicy = opts.Manifest.ChoicePolicy
	}
	if choicePolicy == "" {
		choicePolicy = "first"
	}
	if choicePolicy != "first" && choicePolicy != "longest" {
		return ConvertResult{}, fmt.Errorf("unsupported choice policy %q (expected first or longest)", choicePolicy)
	}

	reportDetail := opts.ReportDetail
	if reportDetail == "" {
		reportDetail = ReportDetailFull
	}
	if reportDetail != ReportDetailSummary && reportDetail != ReportDetailFull {
		return ConvertResult{}, fmt.Errorf("unsupported report detail %q (expected %s or %s)", reportDetail, ReportDetailSummary, ReportDetailFull)
	}

	// Validate and apply the selection manifest strictly against the upstream .y
	// grammar g before merging external augmentations so excludeRules /
	// excludeAlts indices can never silently target augmented alternatives.
	work, mAudit, err := applySelectManifest(g, opts.Manifest)
	if err != nil {
		return ConvertResult{}, err
	}

	var nonNilAugs []*CategoryAugmentation
	for _, a := range opts.Augmentations {
		if a != nil {
			nonNilAugs = append(nonNilAugs, a)
		}
	}
	var augAudit augmentationAudit
	if len(nonNilAugs) > 0 {
		excludedRuleSet := make(map[string]bool, len(mAudit.droppedRuleReason))
		for r := range mAudit.droppedRuleReason {
			excludedRuleSet[r] = true
		}
		excludedTokensByRule := map[string]map[string]bool{}
		for r, altMap := range mAudit.droppedAlts {
			origP := g.ByName[r]
			if origP == nil {
				continue
			}
			for idx := range altMap {
				if idx >= 0 && idx < len(origP.Alternatives) {
					syms := origP.Alternatives[idx].Symbols
					if len(syms) == 1 && !syms[0].IsLiteral {
						if excludedTokensByRule[r] == nil {
							excludedTokensByRule[r] = map[string]bool{}
						}
						excludedTokensByRule[r][syms[0].Name] = true
					}
				}
			}
		}
		if err := validateCategoryAugmentationCollisions(work, nonNilAugs, excludedRuleSet, excludedTokensByRule); err != nil {
			return ConvertResult{}, err
		}
		work, augAudit = applyCategoryAugmentations(work, nonNilAugs, excludedRuleSet, excludedTokensByRule)
	}

	requestedRoots := opts.Roots
	if len(requestedRoots) == 0 && opts.Manifest != nil {
		requestedRoots = opts.Manifest.Roots
	}
	roots, err := resolveRoots(work, requestedRoots)
	if err != nil {
		return ConvertResult{}, err
	}

	// Snapshot original pre-lowering reachable productions & %prec annotations,
	// separating upstream .y coverage from any augmented additions.
	origReachable, origInClosure := computeClosure(work, roots)
	origReachCount := 0
	origReachAlts := 0
	addedProds := 0
	addedAlts := 0
	var augRefs []AugmentationReportRef
	if len(nonNilAugs) > 0 {
		augRefs = make([]AugmentationReportRef, len(nonNilAugs))
		for i, a := range nonNilAugs {
			augRefs[i] = AugmentationReportRef{
				SourceName:  a.SourceName,
				InputSHA256: a.InputSHA256,
			}
		}
	}
	var precRefs []PrecRuleRef
	for _, p := range origReachable {
		if ownerIdx, ok := augAudit.addedRuleOwner[p.Name]; ok {
			addedProds++
			addedAlts += len(p.Alternatives)
			if ownerIdx >= 0 && ownerIdx < len(augRefs) {
				augRefs[ownerIdx].AddedProductions++
			}
			for _, altOwner := range augAudit.altOwners[p.Name] {
				if altOwner >= 0 && altOwner < len(augRefs) {
					augRefs[altOwner].AddedAlternatives++
				}
			}
		} else {
			origReachCount++
			if start, ok := augAudit.origAltCount[p.Name]; ok && start <= len(p.Alternatives) {
				origReachAlts += start
				addedAlts += len(p.Alternatives) - start
				for _, altOwner := range augAudit.altOwners[p.Name] {
					if altOwner >= 0 && altOwner < len(augRefs) {
						augRefs[altOwner].AddedAlternatives++
					}
				}
			} else {
				origReachAlts += len(p.Alternatives)
			}
		}
		for _, alt := range p.Alternatives {
			if alt.Prec != "" {
				precRefs = append(precRefs, PrecRuleRef{Rule: p.Name, Line: alt.Line, Prec: alt.Prec})
			}
		}
	}
	var manifestCounts *ManifestSummaryCounts
	var retainedRules []RetainedRuleRef
	var excludedRules []ExcludedRuleRef
	var excludedAlts []ExcludedAltRef
	if opts.Manifest != nil {
		retainedRules, excludedRules, excludedAlts = buildManifestInventory(g, origInClosure, mAudit)
		retainedAlts := 0
		for _, rr := range retainedRules {
			retainedAlts += len(rr.RetainedAlts)
		}
		manifestCounts = &ManifestSummaryCounts{
			RetainedProductions:  len(retainedRules),
			ExcludedProductions:  len(excludedRules),
			RetainedAlternatives: retainedAlts,
			ExcludedAlternatives: len(excludedAlts),
		}
		if reportDetail == ReportDetailSummary {
			retainedRules = nil
			excludedRules = nil
			excludedAlts = nil
		}
	}

	// Build original-grammar pure-list soundness context BEFORE SCC,
	// operator-precedence, and non-op %prec lowerings mutate caller rules,
	// FOLLOW sets, or rule precedences.
	listGuardCtx := newPureListGuardContext(work, roots)

	// Pass A: Lower supported mutual binary-operator SCCs (select_clause <-> simple_select,
	// table_ref <-> joined_table, and synthetic equivalents).
	work, loweredSCCs := lowerMutualBinarySCCs(work, roots)

	// Pre-identify pure direct left-recursive list rules (and structurally pure
	// postfix lists refused by the original-grammar soundness guard) so
	// operator-precedence lowering skips them instead of bypassing the guard.
	preReach, _ := computeClosure(work, roots)
	pureListSet := map[string]bool{}
	skipPrecSet := map[string]bool{}
	for _, p := range preReach {
		if _, ok := classifyPureListGuarded(p, listGuardCtx); ok {
			pureListSet[p.Name] = true
			skipPrecSet[p.Name] = true
		} else if _, isStructList := classifyPureListStruct(p); isStructList {
			skipPrecSet[p.Name] = true
		}
	}

	// Pass C: Lower direct operator-precedence rules (a_expr, b_expr, synthetic exprs).
	work, exprSpecs, loweredPrec := lowerOperatorPrecedenceRules(work, roots, skipPrecSet)
	loweredPrecSet := map[string]bool{}
	for _, lp := range loweredPrec {
		loweredPrecSet[lp.Rule] = true
	}

	// Pass B: Lower non-operator %prec reduction conflicts (relation_expr_opt_alias).
	skipNonOpPrec := make(map[string]bool, len(loweredPrecSet)+len(pureListSet))
	for r := range loweredPrecSet {
		skipNonOpPrec[r] = true
	}
	for r := range pureListSet {
		skipNonOpPrec[r] = true
	}
	work, loweredNonOpPrec, unfactoredNonOpPrec := lowerNonOpPrecReductions(work, roots, skipNonOpPrec)

	// Under choicePolicy == "longest", rewrite caller sequences where a guarded
	// single-tail pure list L is followed by literal copies of its own tail
	// and/or an overlapping trailing clause or inline suffix.
	if choicePolicy == "longest" {
		work = rewriteListFollowedByTailAndSuffix(work, roots, listGuardCtx, exprSpecs)
	}

	// Final closure (including all rules referenced inside generated ExprSpecs).
	reachable, inClosure := computeClosureWithExprs(work, roots, exprSpecs)

	// Classify direct left-recursive rules into pure list/tail vs remaining unsupported non-list.
	listRules := map[string]listSpec{}
	nonListDLRSet := map[string]bool{}
	var desugaredLists []string
	var nonListDLR []string

	for _, p := range reachable {
		if _, isExpr := exprSpecs[p.Name]; isExpr {
			continue
		}
		if spec, ok := classifyPureListGuarded(p, listGuardCtx); ok {
			listRules[p.Name] = spec
			desugaredLists = append(desugaredLists, p.Name)
		} else if hasDirectLeftRec(p) {
			nonListDLRSet[p.Name] = true
			nonListDLR = append(nonListDLR, p.Name)
		}
	}

	sort.Strings(desugaredLists)
	sort.Strings(nonListDLR)
	sort.Slice(precRefs, func(i, j int) bool {
		if precRefs[i].Rule != precRefs[j].Rule {
			return precRefs[i].Rule < precRefs[j].Rule
		}
		if precRefs[i].Line != precRefs[j].Line {
			return precRefs[i].Line < precRefs[j].Line
		}
		return precRefs[i].Prec < precRefs[j].Prec
	})

	// Compute nullability and purely-empty fixed points across the final closure.
	nullable := computeNullableWithExprs(reachable, inClosure, exprSpecs)
	purelyEmpty := computePurelyEmptyWithExprs(reachable, inClosure, exprSpecs)

	// Detect remaining unsupported indirect (and nullable-prefix) left-recursive cycles.
	indirectCycles := detectIndirectLeftRecursion(reachable, inClosure, nullable, listRules, nonListDLRSet)

	// Compute deterministic sanitized names, external tokens, and inline literals.
	sanitized, nameMap := buildNameMapWithExprs(reachable, inClosure, exprSpecs)
	extTokens, literals := collectTerminalsWithExprs(reachable, inClosure, nameMap, exprSpecs)

	var desugaredNullables []string
	for _, p := range reachable {
		if nullable[p.Name] {
			desugaredNullables = append(desugaredNullables, p.Name)
		}
	}
	sort.Strings(desugaredNullables)

	var emptyRoots []string
	for _, r := range roots {
		if purelyEmpty[r] {
			emptyRoots = append(emptyRoots, r)
		}
	}
	sort.Strings(emptyRoots)

	// Detect greedy optional, list-repetition, and nested choice/prefix boundaries
	// whose continuation tokens overlap FOLLOW.
	first := computeFirstSetsWithExprs(reachable, inClosure, nullable, nameMap, exprSpecs)
	minNonEmpty, maxToks := computeTokenLengths(reachable, inClosure, nullable, purelyEmpty, listRules)
	greedyOverlaps := detectGreedyOverlaps(reachable, inClosure, nullable, purelyEmpty, listRules, first, minNonEmpty, maxToks, nameMap)

	// Under choicePolicy == "longest", choice/prefix overlaps are handled natively
	// by p.Choose(p.Longest, ...), while list/optional overlaps are mechanically
	// lowered via consuming right-recursive tails and expanded optional branches
	// (eliminating p.Many/p.Opt partial-progress commit traps).
	longestListRules := map[string]bool{}
	expandOptRules := map[string]bool{}
	if choicePolicy == "longest" {
		for _, ov := range greedyOverlaps {
			switch ov.Kind {
			case "list":
				longestListRules[ov.Rule] = true
			case "optional":
				expandOptRules[ov.Rule] = true
			}
		}
	}

	effectiveOverlaps := greedyOverlaps
	if choicePolicy == "longest" {
		effectiveOverlaps = nil
	}

	compilable := len(nonListDLR) == 0 && len(indirectCycles) == 0 && len(emptyRoots) == 0 && len(effectiveOverlaps) == 0

	report := Report{
		InputSHA256:           opts.InputSHA256,
		Augmentations:         augRefs,
		ChoicePolicy:          choicePolicy,
		TotalProductions:      origTotalProds,
		TotalAlternatives:     origTotalAlts,
		Roots:                 roots,
		ReachableProductions:  origReachCount,
		ReachableAlternatives: origReachAlts,
		AddedProductions:      addedProds,
		AddedAlternatives:     addedAlts,
		DesugaredLists:        nonNilStrings(desugaredLists),
		DesugaredNullables:    nonNilStrings(desugaredNullables),
		LoweredPrecRules:      loweredPrec,
		LoweredSCCs:           loweredSCCs,
		LoweredNonOpPrec:      loweredNonOpPrec,
		UnfactoredNonOpPrec:   unfactoredNonOpPrec,
		ManifestCounts:        manifestCounts,
		RetainedRules:         retainedRules,
		ExcludedRules:         excludedRules,
		ExcludedAlts:          excludedAlts,
		SanitizedNames:        sanitized,
		ExternalTokens:        nonNilStrings(extTokens),
		InlineLiterals:        nonNilStrings(literals),
		NonListLeftRecursive:  nonNilStrings(nonListDLR),
		IndirectLeftRecursive: nonNilCycles(indirectCycles),
		EmptyRoots:            nonNilStrings(emptyRoots),
		GreedyOverlaps:        nonNilGreedyOverlaps(greedyOverlaps),
		PrecAnnotatedRules:    nonNilPrecRefs(precRefs),
		Compilable:            compilable,
	}

	if !compilable {
		if opts.ReportOnly {
			return ConvertResult{Report: report}, nil
		}
		return ConvertResult{Report: report}, fmt.Errorf(
			"cannot emit compilable Prosa for roots %s: unlowered non-list left recursion=%v, indirect left-recursive cycles=%v, empty-only roots=%v, greedy overlaps=%v (use -report-only for diagnostics)",
			strings.Join(roots, ","), nonListDLR, indirectCycles, emptyRoots, effectiveOverlaps,
		)
	}

	prosaSrc, err := emitProsa(reachable, roots, inClosure, listRules, exprSpecs, choicePolicy, longestListRules, expandOptRules, nullable, purelyEmpty, nameMap, first, minNonEmpty, maxToks)
	if err != nil {
		return ConvertResult{Report: report}, err
	}
	return ConvertResult{Prosa: prosaSrc, Report: report}, nil
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func nonNilCycles(c [][]string) [][]string {
	if c == nil {
		return [][]string{}
	}
	return c
}

func nonNilPrecRefs(r []PrecRuleRef) []PrecRuleRef {
	if r == nil {
		return []PrecRuleRef{}
	}
	return r
}

func nonNilGreedyOverlaps(g []GreedyOverlapRef) []GreedyOverlapRef {
	if g == nil {
		return []GreedyOverlapRef{}
	}
	return g
}
