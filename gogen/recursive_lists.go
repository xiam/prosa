package gogen

import (
	"github.com/xiam/prosa/codegenir"
	f "github.com/xiam/prosa/fragments"
)

type recursiveList = *codegenir.RecursiveListInfo

// lowerRecursiveLists prepares a private view of the resolved grammar. All
// later checks and emission see the same tree, including its original captures.
func (g *generator) lowerRecursiveLists() (map[f.Identity]recursiveList, error) {
	mode := codegenir.ModeStandalone
	if g.options.LexicalOnly {
		mode = codegenir.ModeLexicalOnly
	} else if g.options.Bindings != nil {
		mode = codegenir.ModeHost
	}
	program, lists, err := codegenir.LowerRecursiveLists(g.p, mode)
	if err != nil {
		return nil, err
	}
	g.p = program
	return lists, nil
}

// validateListBoundaries proves that greedy list tails cannot take the first
// token of any continuation reachable from the selected whole-input entry.
func (g *generator) validateListBoundaries(selected *f.Declaration, lists map[f.Identity]recursiveList) error {
	return codegenir.ValidateListBoundaries(g.p, selected, lists)
}

// listReachableRules keeps the boundary proof within the effective entry's
// reachable parser rules, including productive cycles.
func (g *generator) listReachableRules(entry *f.Declaration) []*f.Declaration {
	return codegenir.ListReachableRules(g.p, entry)
}
