package pegimport

import (
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

const (
	ReportDetailSummary = "summary"
	ReportDetailFull    = "full"
)

// ConvertOptions configures PEG-to-Prosa conversion.
type ConvertOptions struct {
	Roots         []string
	ReportOnly    bool
	InputSHA256   string
	ChoicePolicy  string
	ReportDetail  string
	Augmentations []*CategoryAugmentation
	Manifest      *SelectManifest
}

// SiteRef locates one upstream rule and 1-based source line anchor.
type SiteRef struct {
	Rule string `json:"rule"`
	Line int    `json:"line"`
}

// RelaxedSiteRef records an explicitly acknowledged ~ or && site whose
// semantics were relaxed by caller manifest declaration.
type RelaxedSiteRef struct {
	Rule          string `json:"rule"`
	Line          int    `json:"line"`
	Justification string `json:"justification"`
	Notice        string `json:"notice"`
}

// UnsupportedLookaheadRef records a reachable & or ! predicate that cannot be
// lowered to Prosa's single-token lookahead syntax.
type UnsupportedLookaheadRef struct {
	Rule   string `json:"rule"`
	Line   int    `json:"line"`
	Detail string `json:"detail"`
}

// LoweredLeftRecRef records one direct left-recursive rule mechanically lowered
// into consuming base (tail)* form.
type LoweredLeftRecRef struct {
	Rule          string `json:"rule"`
	Line          int    `json:"line"`
	RecursiveAlts int    `json:"recursiveAlts"`
	BaseAlts      int    `json:"baseAlts"`
}

// LeftRecCycleRef records one unlowerable direct or indirect left-recursive
// cycle with defining 1-based line anchors for every rule in the cycle.
type LeftRecCycleRef struct {
	Rules []SiteRef `json:"rules"`
}

// LiteralBindingRef records the independent neutral host token identity
// assigned to one single-quoted or double-quoted literal.
type LiteralBindingRef struct {
	TokenName       string          `json:"tokenName"`
	Value           string          `json:"value"`
	LiteralCategory LiteralCategory `json:"literalCategory"`
}

// Report summarizes mechanical PEG-to-Prosa conversion and semantic diagnostics.
type Report struct {
	InputSHA256               string                    `json:"inputSha256,omitempty"`
	ChoicePolicy              string                    `json:"choicePolicy"`
	UnboundedLookahead        bool                      `json:"unboundedLookahead"`
	Compilable                bool                      `json:"compilable"`
	Roots                     []string                  `json:"roots"`
	Directives                []Directive               `json:"directives,omitempty"`
	TotalOriginalRules        int                       `json:"totalOriginalRules"`
	TotalOriginalAlts         int                       `json:"totalOriginalAlts"`
	RetainedRuleCount         int                       `json:"retainedRuleCount"`
	RetainedAltCount          int                       `json:"retainedAltCount"`
	ExcludedRuleCount         int                       `json:"excludedRuleCount"`
	ExcludedAltCount          int                       `json:"excludedAltCount"`
	TotalRulesInSlice         int                       `json:"totalRulesInSlice"`
	StrippedActions           int                       `json:"strippedActions"`
	StrippedBareCaptures      int                       `json:"strippedBareCaptures"`
	StrippedAnnotatedCaptures int                       `json:"strippedAnnotatedCaptures"`
	ExternalTokens            []string                  `json:"externalTokens"`
	LiteralBindings           []LiteralBindingRef       `json:"literalBindings,omitempty"`
	LoweredLeftRecursion      []LoweredLeftRecRef       `json:"loweredLeftRecursion,omitempty"`
	LeftRecursiveCycles       []LeftRecCycleRef         `json:"leftRecursiveCycles,omitempty"`
	UnsupportedLookaheads     []UnsupportedLookaheadRef `json:"unsupportedLookaheads,omitempty"`
	UnsupportedCuts           []SiteRef                 `json:"unsupportedCuts,omitempty"`
	UnsupportedForcedErrors   []SiteRef                 `json:"unsupportedForcedErrors,omitempty"`
	RelaxedCuts               []RelaxedSiteRef          `json:"relaxedCuts,omitempty"`
	RelaxedForcedErrors       []RelaxedSiteRef          `json:"relaxedForcedErrors,omitempty"`
	Augmentations             []AugmentationReportRef   `json:"augmentations,omitempty"`
	RetainedRules             []RetainedRuleRef         `json:"retainedRules,omitempty"`
	ExcludedRules             []ExcludedRuleRef         `json:"excludedRules,omitempty"`
	ExcludedAlts              []ExcludedAltRef          `json:"excludedAlts,omitempty"`
	RenamedIdentifiers        map[string]string         `json:"renamedIdentifiers,omitempty"`
}

// ConvertResult holds the emitted rootless Prosa fragment and conversion report.
type ConvertResult struct {
	Prosa  string
	Report Report
}

var prosaReserved = map[string]bool{
	"language": true,
	"import":   true,
	"class":    true,
	"pattern":  true,
	"token":    true,
	"skip":     true,
	"node":     true,
	"anyof":    true,
	"root":     true,
	"expr":     true,
	"prefix":   true,
	"infix":    true,
	"postfix":  true,
	"left":     true,
	"right":    true,
	"nonassoc": true,
	"as":       true,
	"i":        true,
}

func validProsaIdent(s string) bool {
	if s == "" || prosaReserved[s] {
		return false
	}
	for i := 0; i < len(s); i++ {
		if i == 0 && !isIdentStart(s[i]) {
			return false
		}
		if i > 0 && !isIdentPart(s[i]) {
			return false
		}
	}
	return true
}

func isASCIIAlnum(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

func encodeLiteralBaseName(cat LiteralCategory, val string) string {
	prefix := "SQ"
	if cat == LiteralDouble {
		prefix = "DQ"
	}
	if isASCIIAlnum(val) {
		return prefix + "_" + val
	}
	return prefix + "_u_" + hex.EncodeToString([]byte(val))
}

type literalKey struct {
	cat LiteralCategory
	val string
}

// Convert mechanically converts a parsed PEG Grammar into a rootless Prosa
// fragment and structured semantic report.
func Convert(orig *Grammar, opts ConvertOptions) (*ConvertResult, error) {
	if orig == nil {
		return nil, fmt.Errorf("convert: nil grammar")
	}
	detail := opts.ReportDetail
	if detail == "" {
		detail = ReportDetailSummary
	}
	if detail != ReportDetailSummary && detail != ReportDetailFull {
		return nil, fmt.Errorf("convert: unsupported report detail %q (expected %s or %s)", detail, ReportDetailSummary, ReportDetailFull)
	}

	policy := opts.ChoicePolicy
	if policy == "" && opts.Manifest != nil {
		policy = opts.Manifest.ChoicePolicy
	}
	if policy == "" {
		policy = "first"
	}
	if policy != "first" && policy != "longest" {
		return nil, fmt.Errorf("convert: unsupported choice policy %q (expected first or longest)", policy)
	}

	filtered, audit, err := applySelectManifest(orig, opts.Manifest)
	if err != nil {
		return nil, err
	}

	excludedRuleSet := make(map[string]bool, len(audit.droppedRuleReason))
	for r := range audit.droppedRuleReason {
		excludedRuleSet[r] = true
	}

	if err := validateCategoryAugmentationCollisions(filtered, opts.Augmentations, excludedRuleSet); err != nil {
		return nil, err
	}
	work, augAudit := applyCategoryAugmentations(filtered, opts.Augmentations, excludedRuleSet)

	// Resolve root rules.
	var roots []string
	switch {
	case len(opts.Roots) > 0:
		roots = append([]string(nil), opts.Roots...)
	case opts.Manifest != nil && len(opts.Manifest.Roots) > 0:
		roots = append([]string(nil), opts.Manifest.Roots...)
	case len(work.Rules) > 0:
		roots = []string{work.Rules[0].Name}
	}
	if len(roots) == 0 {
		return nil, fmt.Errorf("convert: grammar has no rules")
	}
	for _, root := range roots {
		if work.ByName[root] == nil {
			return nil, fmt.Errorf("convert: root rule %q not found in grammar", root)
		}
	}

	// Reachability closure from roots.
	reachable := map[string]bool{}
	queue := append([]string(nil), roots...)
	for _, r := range queue {
		reachable[r] = true
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		rule := work.ByName[cur]
		if rule == nil {
			continue
		}
		for _, alt := range rule.Alternatives {
			for _, ident := range exprReferencedIdents(alt.Expr) {
				if work.ByName[ident] != nil && !reachable[ident] {
					reachable[ident] = true
					queue = append(queue, ident)
				}
			}
		}
	}

	// Collect reachable rules in deterministic source/augmentation order.
	var activeRules []*Rule
	for _, r := range work.Rules {
		if reachable[r.Name] {
			activeRules = append(activeRules, r)
		}
	}

	// Reconcile original grammar inventory against manifest + closure.
	origInClosure := map[string]bool{}
	for _, r := range orig.Rules {
		if reachable[r.Name] {
			origInClosure[r.Name] = true
		}
	}
	retainedRules, excludedRules, excludedAlts := buildManifestInventory(orig, origInClosure, audit)

	totalOrigAlts := 0
	for _, r := range orig.Rules {
		totalOrigAlts += len(r.Alternatives)
	}
	retainedAltCount := 0
	for _, rr := range retainedRules {
		retainedAltCount += len(rr.RetainedAlts)
	}

	// Summarize applied augmentations in reachable closure.
	var augRefs []AugmentationReportRef
	if len(opts.Augmentations) > 0 {
		counts := make([]AugmentationReportRef, len(opts.Augmentations))
		for i, aug := range opts.Augmentations {
			if aug != nil {
				counts[i].SourceName = aug.SourceName
				counts[i].InputSHA256 = aug.InputSHA256
			}
		}
		for ruleName, owner := range augAudit.addedRuleOwner {
			if reachable[ruleName] {
				counts[owner].AddedProductions++
			}
		}
		for ruleName, owners := range augAudit.altOwners {
			if reachable[ruleName] {
				for _, owner := range owners {
					counts[owner].AddedAlternatives++
				}
			}
		}
		for i, aug := range opts.Augmentations {
			if aug != nil {
				augRefs = append(augRefs, counts[i])
			}
		}
	}

	report := Report{
		InputSHA256:               opts.InputSHA256,
		ChoicePolicy:              policy,
		UnboundedLookahead:        policy == "first",
		Compilable:                true,
		Roots:                     roots,
		Directives:                append([]Directive(nil), orig.Directives...),
		TotalOriginalRules:        len(orig.Rules),
		TotalOriginalAlts:         totalOrigAlts,
		RetainedRuleCount:         len(retainedRules),
		RetainedAltCount:          retainedAltCount,
		ExcludedRuleCount:         len(excludedRules),
		ExcludedAltCount:          len(excludedAlts),
		TotalRulesInSlice:         len(activeRules),
		StrippedActions:           orig.StrippedActions,
		StrippedBareCaptures:      orig.StrippedBareCaptures,
		StrippedAnnotatedCaptures: orig.StrippedAnnotatedCaptures,
		Augmentations:             augRefs,
	}

	// Step 1: Fail-closed handling of reachable ~ (cut) and && (forced-error) sites.
	var relaxedCutDecls, relaxedForcedDecls []RelaxedSiteDecl
	if opts.Manifest != nil {
		relaxedCutDecls = opts.Manifest.RelaxedCutRules
		relaxedForcedDecls = opts.Manifest.RelaxedForcedErrorRules
	}
	cutNotice := "cut semantics relaxed to uncut PEG-first backtracking under choicePolicy=first + unboundedLookahead=true"
	forcedNotice := "forced-error semantics relaxed to uncut PEG-first backtracking under choicePolicy=first + unboundedLookahead=true"
	if policy != "first" {
		cutNotice = fmt.Sprintf("cut semantics relaxed under choicePolicy=%s", policy)
		forcedNotice = fmt.Sprintf("forced-error semantics relaxed under choicePolicy=%s", policy)
	}

	matchRelax := func(decls []RelaxedSiteDecl, rule string, line int) (string, bool) {
		for _, d := range decls {
			if d.Rule == rule && (d.Line == 0 || d.Line == line) {
				return d.Justification, true
			}
		}
		return "", false
	}

	var processCutsAndForced func(ruleName string, e *Expr) (*Expr, bool)
	processCutsAndForced = func(ruleName string, e *Expr) (*Expr, bool) {
		if e == nil {
			return nil, false
		}
		switch e.Kind {
		case ExprCut:
			if just, ok := matchRelax(relaxedCutDecls, ruleName, e.Line); ok {
				report.RelaxedCuts = append(report.RelaxedCuts, RelaxedSiteRef{
					Rule:          ruleName,
					Line:          e.Line,
					Justification: just,
					Notice:        cutNotice,
				})
				return nil, true // stripped after explicit acknowledgment
			}
			report.UnsupportedCuts = append(report.UnsupportedCuts, SiteRef{Rule: ruleName, Line: e.Line})
			report.Compilable = false
			return e, false

		case ExprForcedError:
			if just, ok := matchRelax(relaxedForcedDecls, ruleName, e.Line); ok {
				report.RelaxedForcedErrors = append(report.RelaxedForcedErrors, RelaxedSiteRef{
					Rule:          ruleName,
					Line:          e.Line,
					Justification: just,
					Notice:        forcedNotice,
				})
				if e.Inner == nil {
					return nil, true
				}
				return processCutsAndForced(ruleName, e.Inner)
			}
			report.UnsupportedForcedErrors = append(report.UnsupportedForcedErrors, SiteRef{Rule: ruleName, Line: e.Line})
			report.Compilable = false
			if e.Inner != nil {
				// Still walk inner to surface any nested sites deterministically.
				processCutsAndForced(ruleName, e.Inner)
			}
			return e, false

		case ExprSequence:
			var kept []*Expr
			for _, it := range e.Items {
				out, stripped := processCutsAndForced(ruleName, it)
				if stripped && out == nil {
					continue
				}
				if out != nil {
					kept = append(kept, out)
				}
			}
			if len(kept) == 0 {
				return nil, true
			}
			if len(kept) == 1 {
				return kept[0], false
			}
			e.Items = kept
			return e, false

		case ExprChoice:
			var kept []*Expr
			for _, it := range e.Items {
				out, stripped := processCutsAndForced(ruleName, it)
				if stripped && out == nil {
					report.Compilable = false
					continue
				}
				if out != nil {
					kept = append(kept, out)
				}
			}
			if len(kept) == 0 {
				return nil, true
			}
			if len(kept) == 1 {
				return kept[0], false
			}
			e.Items = kept
			return e, false

		case ExprGroup, ExprOptional, ExprZeroOrMore, ExprOneOrMore, ExprLookaheadPos, ExprLookaheadNeg:
			out, stripped := processCutsAndForced(ruleName, e.Inner)
			if stripped && out == nil {
				return nil, true
			}
			e.Inner = out
			return e, false

		case ExprGather:
			sepOut, _ := processCutsAndForced(ruleName, e.Sep)
			elemOut, _ := processCutsAndForced(ruleName, e.Elem)
			e.Sep = sepOut
			e.Elem = elemOut
			return e, false

		default:
			return e, false
		}
	}

	for _, r := range activeRules {
		for _, alt := range r.Alternatives {
			out, stripped := processCutsAndForced(r.Name, alt.Expr)
			if stripped && out == nil {
				// An alternative reduced to empty after stripping a bare ~ or && is not compilable.
				report.Compilable = false
			} else {
				alt.Expr = out
			}
		}
	}

	// Step 2: Mechanically desugar gathers `sep.elem+` -> `elem (sep elem)*`.
	for _, r := range activeRules {
		for _, alt := range r.Alternatives {
			alt.Expr = desugarGathers(alt.Expr)
			alt.Expr = simplifyRedundantQuantifiers(alt.Expr)
		}
	}

	// Step 3: Allocate deterministic Prosa identifiers for rules, external tokens,
	// and distinct single-quoted vs double-quoted literals.
	usedIdents := map[string]bool{}
	ruleProsaName := map[string]string{}
	tokenProsaName := map[string]string{}
	renamed := map[string]string{}

	allocIdent := func(base string) string {
		cand := base
		if !validProsaIdent(cand) {
			cand = "R_" + cand
		}
		if !usedIdents[cand] && validProsaIdent(cand) {
			usedIdents[cand] = true
			return cand
		}
		for i := 1; ; i++ {
			alt := fmt.Sprintf("%s_%d", cand, i)
			if !usedIdents[alt] && validProsaIdent(alt) {
				usedIdents[alt] = true
				return alt
			}
		}
	}

	// Reserve rule names first (sorted for deterministic collision resolution).
	sortedRuleNames := make([]string, 0, len(activeRules))
	for _, r := range activeRules {
		sortedRuleNames = append(sortedRuleNames, r.Name)
	}
	sort.Strings(sortedRuleNames)
	for _, name := range sortedRuleNames {
		pName := allocIdent(name)
		ruleProsaName[name] = pName
		if pName != name {
			renamed[name] = pName
		}
	}

	// Collect external tokens and distinct (category, value) literals across all reachable rules.
	extTokenSet := map[string]bool{}
	litSet := map[literalKey]bool{}
	var collectSymbols func(*Expr)
	collectSymbols = func(e *Expr) {
		if e == nil {
			return
		}
		switch e.Kind {
		case ExprIdent:
			if work.ByName[e.Name] == nil {
				extTokenSet[e.Name] = true
			}
		case ExprLiteral:
			litSet[literalKey{cat: e.Category, val: e.Value}] = true
		}
		for _, it := range e.Items {
			collectSymbols(it)
		}
		collectSymbols(e.Inner)
		collectSymbols(e.Sep)
		collectSymbols(e.Elem)
	}
	for _, r := range activeRules {
		for _, alt := range r.Alternatives {
			collectSymbols(alt.Expr)
		}
	}

	extTokenNames := make([]string, 0, len(extTokenSet))
	for name := range extTokenSet {
		extTokenNames = append(extTokenNames, name)
	}
	sort.Strings(extTokenNames)
	for _, name := range extTokenNames {
		pName := allocIdent(name)
		tokenProsaName[name] = pName
		if pName != name {
			renamed[name] = pName
		}
	}

	litKeys := make([]literalKey, 0, len(litSet))
	for k := range litSet {
		litKeys = append(litKeys, k)
	}
	sort.Slice(litKeys, func(i, j int) bool {
		if litKeys[i].cat != litKeys[j].cat {
			return litKeys[i].cat < litKeys[j].cat
		}
		return litKeys[i].val < litKeys[j].val
	})
	litTokenName := map[literalKey]string{}
	for _, k := range litKeys {
		base := encodeLiteralBaseName(k.cat, k.val)
		pName := allocIdent(base)
		litTokenName[k] = pName
		report.LiteralBindings = append(report.LiteralBindings, LiteralBindingRef{
			TokenName:       pName,
			Value:           k.val,
			LiteralCategory: k.cat,
		})
	}

	allExternalTokens := make([]string, 0, len(extTokenNames)+len(litKeys))
	for _, name := range extTokenNames {
		allExternalTokens = append(allExternalTokens, tokenProsaName[name])
	}
	for _, k := range litKeys {
		allExternalTokens = append(allExternalTokens, litTokenName[k])
	}
	sort.Strings(allExternalTokens)
	report.ExternalTokens = allExternalTokens

	// Step 4: Resolve and inline single-token / literal-choice lookahead predicates.
	inlinedLookaheads := map[*Expr][]string{}
	var resolveSingleTokenLookahead func(e *Expr, visiting map[string]bool) ([]string, bool)
	resolveSingleTokenLookahead = func(e *Expr, visiting map[string]bool) ([]string, bool) {
		if e == nil {
			return nil, false
		}
		switch e.Kind {
		case ExprLiteral:
			tok := litTokenName[literalKey{cat: e.Category, val: e.Value}]
			return []string{tok}, true
		case ExprIdent:
			if work.ByName[e.Name] == nil {
				return []string{tokenProsaName[e.Name]}, true
			}
			if visiting[e.Name] {
				return nil, false
			}
			visiting[e.Name] = true
			defer delete(visiting, e.Name)
			rule := work.ByName[e.Name]
			if len(rule.Alternatives) == 0 {
				return nil, false
			}
			var out []string
			seen := map[string]bool{}
			for _, alt := range rule.Alternatives {
				toks, ok := resolveSingleTokenLookahead(alt.Expr, visiting)
				if !ok {
					return nil, false
				}
				for _, t := range toks {
					if !seen[t] {
						seen[t] = true
						out = append(out, t)
					}
				}
			}
			return out, len(out) > 0
		case ExprGroup:
			return resolveSingleTokenLookahead(e.Inner, visiting)
		case ExprSequence:
			if len(e.Items) == 1 {
				return resolveSingleTokenLookahead(e.Items[0], visiting)
			}
			return nil, false
		case ExprChoice:
			var out []string
			seen := map[string]bool{}
			for _, arm := range e.Items {
				toks, ok := resolveSingleTokenLookahead(arm, visiting)
				if !ok {
					return nil, false
				}
				for _, t := range toks {
					if !seen[t] {
						seen[t] = true
						out = append(out, t)
					}
				}
			}
			return out, len(out) > 0
		default:
			return nil, false
		}
	}

	var checkLookaheads func(ruleName string, e *Expr)
	checkLookaheads = func(ruleName string, e *Expr) {
		if e == nil {
			return
		}
		if e.Kind == ExprLookaheadPos || e.Kind == ExprLookaheadNeg {
			toks, ok := resolveSingleTokenLookahead(e.Inner, map[string]bool{})
			if !ok {
				op := "&"
				if e.Kind == ExprLookaheadNeg {
					op = "!"
				}
				report.UnsupportedLookaheads = append(report.UnsupportedLookaheads, UnsupportedLookaheadRef{
					Rule:   ruleName,
					Line:   e.Line,
					Detail: fmt.Sprintf("unlowerable multi-token or recursive %s lookahead predicate", op),
				})
				report.Compilable = false
				return
			}
			inlinedLookaheads[e] = toks
			return
		}
		for _, it := range e.Items {
			checkLookaheads(ruleName, it)
		}
		checkLookaheads(ruleName, e.Inner)
		checkLookaheads(ruleName, e.Sep)
		checkLookaheads(ruleName, e.Elem)
	}
	for _, r := range activeRules {
		for _, alt := range r.Alternatives {
			checkLookaheads(r.Name, alt.Expr)
		}
	}

	// Step 5: Compute nullability and mechanically lower direct left-recursive rules.
	nullable := computeNullable(activeRules, work.ByName)

	for _, r := range activeRules {
		var recTails []*Expr
		var bases []*Expr
		seenBase := false
		recursiveAfterBase := false
		for _, alt := range r.Alternatives {
			if tail, ok := splitDirectLeftRec(r.Name, alt.Expr); ok {
				if seenBase {
					recursiveAfterBase = true
				}
				recTails = append(recTails, tail)
			} else {
				seenBase = true
				bases = append(bases, alt.Expr)
			}
		}
		if len(recTails) == 0 || len(bases) == 0 || recursiveAfterBase {
			continue
		}
		canLower := true
		for _, base := range bases {
			if exprNullable(base, work.ByName, nullable) || exprLeftCorners(base, work.ByName, nullable)[r.Name] {
				canLower = false
				break
			}
		}
		if canLower {
			for _, tail := range recTails {
				if exprNullable(tail, work.ByName, nullable) || exprLeftCorners(tail, work.ByName, nullable)[r.Name] {
					canLower = false
					break
				}
			}
		}
		if !canLower {
			continue
		}

		var baseExpr *Expr
		if len(bases) == 1 {
			baseExpr = bases[0]
		} else {
			baseExpr = &Expr{Kind: ExprChoice, Items: bases, Line: r.Line}
		}
		var tailExpr *Expr
		if len(recTails) == 1 {
			tailExpr = recTails[0]
		} else {
			tailExpr = &Expr{Kind: ExprChoice, Items: recTails, Line: r.Line}
		}
		lowered := &Expr{
			Kind: ExprSequence,
			Items: []*Expr{
				baseExpr,
				{Kind: ExprZeroOrMore, Inner: tailExpr, Line: r.Line},
			},
			Line: r.Line,
		}
		r.Alternatives = []*Alternative{{Expr: lowered, Line: r.Line}}
		report.LoweredLeftRecursion = append(report.LoweredLeftRecursion, LoweredLeftRecRef{
			Rule:          r.Name,
			Line:          r.Line,
			RecursiveAlts: len(recTails),
			BaseAlts:      len(bases),
		})
	}

	// Step 6: Detect remaining unlowerable direct and indirect left-recursive cycles.
	nullable = computeNullable(activeRules, work.ByName)
	cycles := findLeftRecursiveCycles(activeRules, work.ByName, nullable)
	if len(cycles) > 0 {
		report.LeftRecursiveCycles = cycles
		report.Compilable = false
	}

	// Sort diagnostic slices deterministically.
	sort.Slice(report.UnsupportedCuts, func(i, j int) bool {
		if report.UnsupportedCuts[i].Rule != report.UnsupportedCuts[j].Rule {
			return report.UnsupportedCuts[i].Rule < report.UnsupportedCuts[j].Rule
		}
		return report.UnsupportedCuts[i].Line < report.UnsupportedCuts[j].Line
	})
	sort.Slice(report.UnsupportedForcedErrors, func(i, j int) bool {
		if report.UnsupportedForcedErrors[i].Rule != report.UnsupportedForcedErrors[j].Rule {
			return report.UnsupportedForcedErrors[i].Rule < report.UnsupportedForcedErrors[j].Rule
		}
		return report.UnsupportedForcedErrors[i].Line < report.UnsupportedForcedErrors[j].Line
	})
	sort.Slice(report.RelaxedCuts, func(i, j int) bool {
		if report.RelaxedCuts[i].Rule != report.RelaxedCuts[j].Rule {
			return report.RelaxedCuts[i].Rule < report.RelaxedCuts[j].Rule
		}
		return report.RelaxedCuts[i].Line < report.RelaxedCuts[j].Line
	})
	sort.Slice(report.RelaxedForcedErrors, func(i, j int) bool {
		if report.RelaxedForcedErrors[i].Rule != report.RelaxedForcedErrors[j].Rule {
			return report.RelaxedForcedErrors[i].Rule < report.RelaxedForcedErrors[j].Rule
		}
		return report.RelaxedForcedErrors[i].Line < report.RelaxedForcedErrors[j].Line
	})
	sort.Slice(report.UnsupportedLookaheads, func(i, j int) bool {
		if report.UnsupportedLookaheads[i].Rule != report.UnsupportedLookaheads[j].Rule {
			return report.UnsupportedLookaheads[i].Rule < report.UnsupportedLookaheads[j].Rule
		}
		return report.UnsupportedLookaheads[i].Line < report.UnsupportedLookaheads[j].Line
	})
	sort.Slice(report.LoweredLeftRecursion, func(i, j int) bool {
		if report.LoweredLeftRecursion[i].Rule != report.LoweredLeftRecursion[j].Rule {
			return report.LoweredLeftRecursion[i].Rule < report.LoweredLeftRecursion[j].Rule
		}
		return report.LoweredLeftRecursion[i].Line < report.LoweredLeftRecursion[j].Line
	})

	if len(renamed) > 0 {
		report.RenamedIdentifiers = renamed
	}
	if detail == ReportDetailFull {
		report.RetainedRules = retainedRules
		report.ExcludedRules = excludedRules
		report.ExcludedAlts = excludedAlts
	}

	res := &ConvertResult{Report: report}
	if !report.Compilable {
		if opts.ReportOnly {
			return res, nil
		}
		return res, fmt.Errorf("grammar is not compilable (%s)", summarizeNonCompilable(report))
	}

	// Step 7: Emit deterministic rootless Prosa fragment.
	var sb strings.Builder
	sb.WriteString("// Generated by peg2prosa — do not hand-edit.\n")
	if opts.InputSHA256 != "" {
		sb.WriteString("// input sha256: ")
		sb.WriteString(opts.InputSHA256)
		sb.WriteString("\n")
	}
	sb.WriteString("// choice policy: ")
	sb.WriteString(policy)
	if policy == "first" {
		sb.WriteString(" (unboundedLookahead: true)")
	}
	sb.WriteString("\n")

	emitCtx := &prosaEmitter{
		byName:            work.ByName,
		ruleProsaName:     ruleProsaName,
		tokenProsaName:    tokenProsaName,
		litTokenName:      litTokenName,
		inlinedLookaheads: inlinedLookaheads,
	}

	for _, r := range activeRules {
		sb.WriteString("\n")
		pName := ruleProsaName[r.Name]
		alts := make([]string, 0, len(r.Alternatives))
		for _, alt := range r.Alternatives {
			alts = append(alts, emitCtx.emit(alt.Expr, precChoice))
		}
		emitNodeDecl(&sb, pName, alts)
	}

	res.Prosa = sb.String()
	return res, nil
}

func summarizeNonCompilable(r Report) string {
	var parts []string
	if len(r.UnsupportedCuts) > 0 {
		parts = append(parts, fmt.Sprintf("%d unsupported cut (~) site(s)", len(r.UnsupportedCuts)))
	}
	if len(r.UnsupportedForcedErrors) > 0 {
		parts = append(parts, fmt.Sprintf("%d unsupported forced-error (&&) site(s)", len(r.UnsupportedForcedErrors)))
	}
	if len(r.UnsupportedLookaheads) > 0 {
		parts = append(parts, fmt.Sprintf("%d unsupported lookahead(s)", len(r.UnsupportedLookaheads)))
	}
	if len(r.LeftRecursiveCycles) > 0 {
		parts = append(parts, fmt.Sprintf("%d unlowerable left-recursive cycle(s)", len(r.LeftRecursiveCycles)))
	}
	if len(parts) == 0 {
		return "empty or invalid lowered alternative"
	}
	return strings.Join(parts, ", ")
}

func desugarGathers(e *Expr) *Expr {
	if e == nil {
		return nil
	}
	switch e.Kind {
	case ExprGather:
		sep := desugarGathers(e.Sep)
		elem := desugarGathers(e.Elem)
		// sep.elem+ -> elem (sep elem)*
		return &Expr{
			Kind: ExprSequence,
			Items: []*Expr{
				elem,
				{
					Kind: ExprZeroOrMore,
					Inner: &Expr{
						Kind:  ExprSequence,
						Items: []*Expr{sep, elem.Clone()},
						Line:  e.Line,
					},
					Line: e.Line,
				},
			},
			Line: e.Line,
		}
	case ExprSequence, ExprChoice:
		for i, it := range e.Items {
			e.Items[i] = desugarGathers(it)
		}
		return e
	case ExprGroup, ExprOptional, ExprZeroOrMore, ExprOneOrMore, ExprLookaheadPos, ExprLookaheadNeg, ExprForcedError:
		e.Inner = desugarGathers(e.Inner)
		return e
	default:
		return e
	}
}

func simplifyRedundantQuantifiers(e *Expr) *Expr {
	if e == nil {
		return nil
	}
	switch e.Kind {
	case ExprSequence, ExprChoice:
		for i, it := range e.Items {
			e.Items[i] = simplifyRedundantQuantifiers(it)
		}
		return e
	case ExprGroup:
		e.Inner = simplifyRedundantQuantifiers(e.Inner)
		if e.Inner != nil && (e.Inner.Kind == ExprIdent || e.Inner.Kind == ExprLiteral || e.Inner.Kind == ExprGroup) {
			return e.Inner
		}
		return e
	case ExprOptional:
		e.Inner = simplifyRedundantQuantifiers(e.Inner)
		if e.Inner != nil {
			inner := unwrapGroup(e.Inner)
			if inner.Kind == ExprOptional || inner.Kind == ExprZeroOrMore {
				return inner
			}
		}
		return e
	case ExprZeroOrMore:
		e.Inner = simplifyRedundantQuantifiers(e.Inner)
		if e.Inner != nil {
			inner := unwrapGroup(e.Inner)
			if inner.Kind == ExprZeroOrMore {
				return inner
			}
			if inner.Kind == ExprOptional || inner.Kind == ExprOneOrMore {
				return &Expr{Kind: ExprZeroOrMore, Inner: inner.Inner, Line: e.Line}
			}
		}
		return e
	case ExprOneOrMore:
		e.Inner = simplifyRedundantQuantifiers(e.Inner)
		return e
	case ExprLookaheadPos, ExprLookaheadNeg, ExprForcedError:
		e.Inner = simplifyRedundantQuantifiers(e.Inner)
		return e
	default:
		return e
	}
}

func unwrapGroup(e *Expr) *Expr {
	for e != nil && e.Kind == ExprGroup {
		e = e.Inner
	}
	return e
}

func flattenSeq(e *Expr) []*Expr {
	e = unwrapGroup(e)
	if e == nil {
		return nil
	}
	if e.Kind != ExprSequence {
		return []*Expr{e}
	}
	var out []*Expr
	for _, it := range e.Items {
		out = append(out, flattenSeq(it)...)
	}
	return out
}

func splitDirectLeftRec(ruleName string, e *Expr) (*Expr, bool) {
	items := flattenSeq(e)
	if len(items) < 2 {
		return nil, false
	}
	first := unwrapGroup(items[0])
	if first == nil || first.Kind != ExprIdent || first.Name != ruleName {
		return nil, false
	}
	if len(items) == 2 {
		return items[1], true
	}
	return &Expr{Kind: ExprSequence, Items: items[1:], Line: items[1].Line}, true
}

func computeNullable(rules []*Rule, byName map[string]*Rule) map[string]bool {
	nullable := map[string]bool{}
	changed := true
	for changed {
		changed = false
		for _, r := range rules {
			if nullable[r.Name] {
				continue
			}
			for _, alt := range r.Alternatives {
				if exprNullable(alt.Expr, byName, nullable) {
					nullable[r.Name] = true
					changed = true
					break
				}
			}
		}
	}
	return nullable
}

func exprNullable(e *Expr, byName map[string]*Rule, nullable map[string]bool) bool {
	if e == nil {
		return true
	}
	switch e.Kind {
	case ExprOptional, ExprZeroOrMore, ExprLookaheadPos, ExprLookaheadNeg, ExprCut:
		return true
	case ExprLiteral:
		return false
	case ExprIdent:
		if byName[e.Name] != nil {
			return nullable[e.Name]
		}
		return false
	case ExprGroup, ExprOneOrMore:
		return exprNullable(e.Inner, byName, nullable)
	case ExprForcedError:
		return e.Inner == nil || exprNullable(e.Inner, byName, nullable)
	case ExprGather:
		return exprNullable(e.Elem, byName, nullable)
	case ExprSequence:
		for _, it := range e.Items {
			if !exprNullable(it, byName, nullable) {
				return false
			}
		}
		return true
	case ExprChoice:
		for _, arm := range e.Items {
			if exprNullable(arm, byName, nullable) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func exprLeftCorners(e *Expr, byName map[string]*Rule, nullable map[string]bool) map[string]bool {
	out := map[string]bool{}
	var walk func(*Expr)
	walk = func(n *Expr) {
		if n == nil {
			return
		}
		switch n.Kind {
		case ExprIdent:
			if byName[n.Name] != nil {
				out[n.Name] = true
			}
		case ExprGroup, ExprOptional, ExprZeroOrMore, ExprOneOrMore, ExprForcedError:
			walk(n.Inner)
		case ExprGather:
			walk(n.Elem)
		case ExprChoice:
			for _, arm := range n.Items {
				walk(arm)
			}
		case ExprSequence:
			for _, it := range n.Items {
				walk(it)
				if !exprNullable(it, byName, nullable) {
					break
				}
			}
		case ExprLookaheadPos, ExprLookaheadNeg, ExprLiteral, ExprCut:
			// Zero-width terminal lookahead predicates and literals do not add
			// nonterminal left-corner edges (unlowerable lookaheads already fail closed).
		}
	}
	walk(e)
	return out
}

func findLeftRecursiveCycles(rules []*Rule, byName map[string]*Rule, nullable map[string]bool) []LeftRecCycleRef {
	edges := map[string][]string{}
	ruleLine := map[string]int{}
	names := make([]string, 0, len(rules))
	for _, r := range rules {
		names = append(names, r.Name)
		ruleLine[r.Name] = r.Line
		lc := map[string]bool{}
		for _, alt := range r.Alternatives {
			for k := range exprLeftCorners(alt.Expr, byName, nullable) {
				lc[k] = true
			}
		}
		var dsts []string
		for k := range lc {
			dsts = append(dsts, k)
		}
		sort.Strings(dsts)
		edges[r.Name] = dsts
	}
	sort.Strings(names)

	// Tarjan's SCC algorithm.
	index := 0
	indices := map[string]int{}
	lowlink := map[string]int{}
	onStack := map[string]bool{}
	var stack []string
	var cycles []LeftRecCycleRef

	var strongConnect func(v string)
	strongConnect = func(v string) {
		indices[v] = index
		lowlink[v] = index
		index++
		stack = append(stack, v)
		onStack[v] = true

		for _, w := range edges[v] {
			if _, seen := indices[w]; !seen {
				strongConnect(w)
				if lowlink[w] < lowlink[v] {
					lowlink[v] = lowlink[w]
				}
			} else if onStack[w] {
				if indices[w] < lowlink[v] {
					lowlink[v] = indices[w]
				}
			}
		}

		if lowlink[v] == indices[v] {
			var scc []string
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[w] = false
				scc = append(scc, w)
				if w == v {
					break
				}
			}
			isCycle := len(scc) > 1
			if len(scc) == 1 {
				for _, w := range edges[scc[0]] {
					if w == scc[0] {
						isCycle = true
						break
					}
				}
			}
			if isCycle {
				sort.Strings(scc)
				refs := make([]SiteRef, len(scc))
				for i, name := range scc {
					refs[i] = SiteRef{Rule: name, Line: ruleLine[name]}
				}
				cycles = append(cycles, LeftRecCycleRef{Rules: refs})
			}
		}
	}

	for _, name := range names {
		if _, seen := indices[name]; !seen {
			strongConnect(name)
		}
	}

	sort.Slice(cycles, func(i, j int) bool {
		return cycles[i].Rules[0].Rule < cycles[j].Rules[0].Rule
	})
	return cycles
}

const (
	precChoice  = 1
	precSeq     = 2
	precPostfix = 3
	precAtom    = 4
)

type prosaEmitter struct {
	byName            map[string]*Rule
	ruleProsaName     map[string]string
	tokenProsaName    map[string]string
	litTokenName      map[literalKey]string
	inlinedLookaheads map[*Expr][]string
}

func (e *prosaEmitter) emit(expr *Expr, minPrec int) string {
	if expr == nil {
		return ""
	}
	var out string
	var prec int

	switch expr.Kind {
	case ExprIdent:
		if e.byName[expr.Name] != nil {
			out = e.ruleProsaName[expr.Name]
		} else {
			out = e.tokenProsaName[expr.Name]
		}
		prec = precAtom
	case ExprLiteral:
		out = e.litTokenName[literalKey{cat: expr.Category, val: expr.Value}]
		prec = precAtom
	case ExprGroup:
		return e.emit(expr.Inner, minPrec)
	case ExprLookaheadPos, ExprLookaheadNeg:
		op := "&"
		if expr.Kind == ExprLookaheadNeg {
			op = "!"
		}
		toks := e.inlinedLookaheads[expr]
		if len(toks) == 1 {
			out = op + toks[0]
		} else {
			out = op + "(" + strings.Join(toks, " | ") + ")"
		}
		prec = precAtom
	case ExprOptional:
		out = e.emit(expr.Inner, precAtom) + "?"
		prec = precPostfix
	case ExprZeroOrMore:
		out = e.emit(expr.Inner, precAtom) + "*"
		prec = precPostfix
	case ExprOneOrMore:
		out = e.emit(expr.Inner, precAtom) + "+"
		prec = precPostfix
	case ExprSequence:
		parts := make([]string, 0, len(expr.Items))
		for _, it := range expr.Items {
			parts = append(parts, e.emit(it, precSeq))
		}
		out = strings.Join(parts, " ")
		prec = precSeq
	case ExprChoice:
		parts := make([]string, 0, len(expr.Items))
		for _, arm := range expr.Items {
			parts = append(parts, e.emit(arm, precChoice))
		}
		out = strings.Join(parts, " | ")
		prec = precChoice
	default:
		out = ""
		prec = precAtom
	}

	if prec < minPrec {
		return "(" + out + ")"
	}
	return out
}

func emitNodeDecl(sb *strings.Builder, name string, alts []string) {
	if len(alts) == 1 {
		sb.WriteString("node ")
		sb.WriteString(name)
		sb.WriteString(" = ")
		sb.WriteString(alts[0])
		sb.WriteString("\n")
		return
	}
	sb.WriteString("node ")
	sb.WriteString(name)
	sb.WriteString(" = {\n")
	for i, alt := range alts {
		if i == 0 {
			sb.WriteString("    ")
		} else {
			sb.WriteString("    | ")
		}
		sb.WriteString(alt)
		sb.WriteString("\n")
	}
	sb.WriteString("}\n")
}
