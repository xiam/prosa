package lemonimport

import (
	"fmt"
	"sort"
	"strings"
)

const (
	ReportDetailSummary = "summary"
	ReportDetailFull    = "full"
)

// ConvertOptions configures closure extraction, lowering, and reporting.
type ConvertOptions struct {
	Roots         []string
	ReportOnly    bool
	InputSHA256   string
	ChoicePolicy  string
	ReportDetail  string
	Augmentations []*CategoryAugmentation
	Manifest      *SelectManifest
}

// PrecRuleRef records a reachable production alternative carrying Lemon precedence.
type PrecRuleRef struct {
	Rule string `json:"rule"`
	Line int    `json:"line"`
	Prec string `json:"prec"`
}

// Report is the deterministic structured Lemon conversion and metadata report.
type Report struct {
	InputSHA256           string                  `json:"inputSha256,omitempty"`
	Defines               []string                `json:"defines,omitempty"`
	Augmentations         []AugmentationReportRef `json:"augmentations,omitempty"`
	ChoicePolicy          string                  `json:"choicePolicy,omitempty"`
	EntrySource           string                  `json:"entrySource,omitempty"`
	StartSymbol           string                  `json:"startSymbol,omitempty"`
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
	TokenClasses          []TokenClassDecl        `json:"tokenClasses,omitempty"`
	Fallbacks             []FallbackDecl          `json:"fallbacks,omitempty"`
	Directives            []DirectiveRef          `json:"directives,omitempty"`
	StrippedAliases       int                     `json:"strippedAliases"`
	StrippedActions       int                     `json:"strippedActions"`
	ManifestCounts        *ManifestSummaryCounts  `json:"manifestCounts,omitempty"`
	RetainedRules         []RetainedRuleRef       `json:"retainedRules,omitempty"`
	ExcludedRules         []ExcludedRuleRef       `json:"excludedRules,omitempty"`
	ExcludedAlts          []ExcludedAltRef        `json:"excludedAlts,omitempty"`
	SanitizedNames        map[string]string       `json:"sanitizedNames,omitempty"`
	ExternalTokens        []string                `json:"externalTokens"`
	NonListLeftRecursive  []string                `json:"nonListLeftRecursive"`
	IndirectLeftRecursive [][]string              `json:"indirectLeftRecursive"`
	EmptyRoots            []string                `json:"emptyRoots"`
	GreedyOverlaps        []GreedyOverlapRef      `json:"greedyOverlaps"`
	PrecAnnotatedRules    []PrecRuleRef           `json:"precAnnotatedRules"`
	Compilable            bool                    `json:"compilable"`
}

// ConvertResult holds the emitted Prosa fragment source alongside the Report.
type ConvertResult struct {
	Prosa  string
	Report Report
}

func resolveRoots(g *Grammar, requested []string, manifestRoots []string) ([]string, string, error) {
	resolveExplicit := func(raw []string, source string) ([]string, string, error) {
		seen := make(map[string]bool, len(raw))
		out := make([]string, 0, len(raw))
		for _, r := range raw {
			r = strings.TrimSpace(r)
			if r == "" {
				continue
			}
			if g.ByName[r] == nil {
				return nil, "", fmt.Errorf("unknown root nonterminal %q", r)
			}
			if !seen[r] {
				seen[r] = true
				out = append(out, r)
			}
		}
		if len(out) == 0 {
			return nil, "", fmt.Errorf("no roots specified")
		}
		return out, source, nil
	}

	if len(requested) > 0 {
		return resolveExplicit(requested, "roots-flag")
	}
	if len(manifestRoots) > 0 {
		return resolveExplicit(manifestRoots, "manifest-roots")
	}
	if g.Start != "" {
		if g.ByName[g.Start] == nil {
			return nil, "", newSourceError(g.StartPos, "%%start_symbol %q does not name a defined production", g.Start)
		}
		return []string{g.Start}, "start_symbol", nil
	}
	return []string{g.Productions[0].Name}, "first-production", nil
}

// Convert extracts the reachable closure from the selected root(s), runs exact
// Lemon LALR(1) conflict/fallback/precedence validation, lowers admitted
// expressions, pure lists, and conflict/fallback guards into deterministic Prosa
// fragment source, and fails closed with `file:line:col` outside the admitted
// boundary.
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
		choicePolicy = "longest"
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

	work, mAudit, err := applySelectManifest(g, opts.Manifest)
	if err != nil {
		return ConvertResult{}, err
	}

	// Fail closed on any active production referencing Lemon's built-in `error`
	// recovery symbol (after preprocessing and manifest exclusions).
	if err := checkActiveErrorSymbol(work); err != nil {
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
					if len(syms) == 1 && len(syms[0].Members) == 0 {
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

	if len(work.Productions) == 0 {
		return ConvertResult{}, newSourceError(Pos{File: g.Filename, Line: 1, Col: 1}, "no productions remain after selection and augmentation")
	}

	var manifestRoots []string
	if opts.Manifest != nil {
		manifestRoots = opts.Manifest.Roots
	}
	roots, entrySource, err := resolveRoots(work, opts.Roots, manifestRoots)
	if err != nil {
		return ConvertResult{}, err
	}

	origReachable, origInClosure := computeClosureOrdered(work, roots)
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

	pl := buildPrecLookup(work)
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
			_, _, precSym, _ := lemonRulePrec(work, pl, alt)
			if precSym != "" {
				precRefs = append(precRefs, PrecRuleRef{Rule: p.Name, Line: alt.Line, Prec: precSym})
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

	// Check nested list bounds before rewriting any of their callers.
	listGuardCtx := newPureListGuardContext(work, roots)
	skipExprSet := map[string]bool{}
	for _, p := range origReachable {
		arms, expr := classifyLemonExprArms(p, work, pl)
		sep := repeatedItemSeparator(arms, work, pl)
		if expr && sep == "" {
			continue
		}
		spec, ok := classifyPureListStruct(work, p)
		if !ok {
			if pos, nested := nestedListCall(p); nested {
				return ConvertResult{}, newSourceError(pos, "cannot lower nested left-recursive list %s without a distinct terminal opener and closer", p.Name)
			}
			continue
		}
		if expr {
			if err := checkItemBoundary(work, origReachable, listGuardCtx, p.Name, sep); err != nil {
				return ConvertResult{}, err
			}
		}
		skipExprSet[p.Name] = true
		if spec.closer != "" {
			if err := checkDelimitedList(work, p, spec, origReachable); err != nil {
				return ConvertResult{}, err
			}
		}
	}

	// Build exact Lemon LALR(1) + action/fallback models per root, failing closed
	// on any SSCONFLICT, unresolved S/R, or unresolved R/R conflict.
	lrByRoot := make(map[string]*lrModel, len(roots))
	for _, r := range roots {
		lr, err := buildLRModel(work, r)
		if err != nil {
			return ConvertResult{}, err
		}
		lrByRoot[r] = lr
	}

	listRules, err := proveNullablePrefixLists(work, origReachable, roots, lrByRoot)
	if err != nil {
		return ConvertResult{}, err
	}
	for name := range listRules {
		skipExprSet[name] = true
	}

	collectRuleLRs := func(ruleName string) []*lrModel {
		var lrs []*lrModel
		for _, r := range roots {
			if lr := lrByRoot[r]; lr != nil && lr.ruleIndex[ruleName] != nil {
				lrs = append(lrs, lr)
			}
		}
		return lrs
	}

	// Lower Lemon expression precedence rules (`expr`) including %token_class
	// and split shift-vs-reduce rules.
	work, exprSpecs, loweredPrec, err := lowerLemonExprRules(work, roots, skipExprSet, lrByRoot)
	if err != nil {
		return ConvertResult{}, err
	}

	// Recompute guarded pureListRules in work before non-expr LALR lowering.
	preListReach, _ := computeClosureWithExprs(work, roots, exprSpecs)
	for _, p := range preListReach {
		if _, proven := listRules[p.Name]; proven {
			continue
		}
		if _, isExpr := exprSpecs[p.Name]; isExpr {
			continue
		}
		spec, ok, err := classifyPureListGuarded(work, p, listGuardCtx, collectRuleLRs(p.Name))
		if err != nil {
			return ConvertResult{}, err
		}
		if ok {
			listRules[p.Name] = spec
		} else if spec, ok := classifyPureListStruct(work, p); ok && spec.closer != "" {
			pos := Pos{File: work.Filename, Line: p.Line, Col: p.Col}
			return ConvertResult{}, newSourceError(pos, "cannot preserve Lemon shifts or reductions for delimited list %s", p.Name)
		}
	}

	// Lower non-expr conflict & %fallback behaviors from exact LALR(1) automaton.
	work, err = lowerNonExprFromLALR(work, roots, exprSpecs, listRules, lrByRoot)
	if err != nil {
		return ConvertResult{}, err
	}

	// Final closure including specialized/synthesized rules and expr specs.
	reachable, inClosure := computeClosureWithExprs(work, roots, exprSpecs)

	var desugaredLists []string
	var nonListDLR []string
	nonListDLRSet := map[string]bool{}
	for _, p := range reachable {
		if _, isExpr := exprSpecs[p.Name]; isExpr {
			continue
		}
		if _, ok := listRules[p.Name]; ok {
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

	nullable := computeNullableWithExprs(work, reachable, inClosure, exprSpecs)
	purelyEmpty := computePurelyEmptyWithExprs(work, reachable, inClosure, exprSpecs)
	indirectCycles := detectIndirectLeftRecursion(work, reachable, inClosure, nullable, listRules, nonListDLRSet, exprSpecs)

	sanitized, nameMap := buildNameMapWithExprs(work, reachable, inClosure, exprSpecs)
	extTokens := collectTerminalsWithExprs(work, reachable, inClosure, nameMap, exprSpecs)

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

	first := computeFirstSetsWithExprs(work, reachable, inClosure, nullable, nameMap, exprSpecs)
	minNonEmpty, maxToks := computeTokenLengths(work, reachable, inClosure, nullable, purelyEmpty, listRules, exprSpecs)
	greedyOverlaps, err := detectGreedyOverlaps(work, reachable, inClosure, nullable, purelyEmpty, listRules, first, minNonEmpty, maxToks, nameMap, exprSpecs)
	if err != nil {
		return ConvertResult{}, err
	}

	longestListRules := map[string]bool{}
	expandOptRules := map[string]bool{}
	if choicePolicy == "longest" {
		for _, ov := range greedyOverlaps {
			switch ov.Kind {
			case "list":
				if listRules[ov.Rule].contextualItemEntry {
					if err := checkContextualListBoundary(ov.Rule, roots, lrByRoot); err != nil {
						return ConvertResult{}, err
					}
				}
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

	var tokenClasses []TokenClassDecl
	if len(g.TokenClasses) > 0 {
		tokenClasses = append([]TokenClassDecl(nil), g.TokenClasses...)
	}
	var fallbacks []FallbackDecl
	if len(g.Fallbacks) > 0 {
		fallbacks = append([]FallbackDecl(nil), g.Fallbacks...)
	}
	var directives []DirectiveRef
	if len(g.Directives) > 0 {
		directives = append([]DirectiveRef(nil), g.Directives...)
	}

	report := Report{
		InputSHA256:           opts.InputSHA256,
		Defines:               append([]string(nil), g.Defines...),
		Augmentations:         augRefs,
		ChoicePolicy:          choicePolicy,
		EntrySource:           entrySource,
		StartSymbol:           g.Start,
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
		TokenClasses:          tokenClasses,
		Fallbacks:             fallbacks,
		Directives:            directives,
		StrippedAliases:       g.StrippedAliases,
		StrippedActions:       g.StrippedActions,
		ManifestCounts:        manifestCounts,
		RetainedRules:         retainedRules,
		ExcludedRules:         excludedRules,
		ExcludedAlts:          excludedAlts,
		SanitizedNames:        sanitized,
		ExternalTokens:        nonNilStrings(extTokens),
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

	emptyGuards, err := collectEmptyGuards(work, reachable, nullable)
	if err != nil {
		report.Compilable = false
		return ConvertResult{Report: report}, err
	}
	prosaSrc, err := emitProsa(
		work,
		reachable,
		roots,
		inClosure,
		listRules,
		exprSpecs,
		choicePolicy,
		longestListRules,
		expandOptRules,
		nullable,
		purelyEmpty,
		emptyGuards,
		nameMap,
		first,
		minNonEmpty,
		maxToks,
	)
	if err != nil {
		report.Compilable = false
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
