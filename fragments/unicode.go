package fragments

import "unicode"

// unicodeTables maps every supported case-sensitive Prosa Unicode general
// category and binary property name to its Go standard-library RangeTable.
// Every key matches an exported *unicode.RangeTable variable in Go 1.23+'s
// unicode package (unicode.Categories and unicode.Properties), so frontend
// validation, ByteScan validation, and Go code emission share one exact table.
var unicodeTables = map[string]*unicode.RangeTable{
	// General Categories (unicode.Categories)
	"C":  unicode.C,
	"Cc": unicode.Cc,
	"Cf": unicode.Cf,
	"Co": unicode.Co,
	"Cs": unicode.Cs,
	"L":  unicode.L,
	"Ll": unicode.Ll,
	"Lm": unicode.Lm,
	"Lo": unicode.Lo,
	"Lt": unicode.Lt,
	"Lu": unicode.Lu,
	"M":  unicode.M,
	"Mc": unicode.Mc,
	"Me": unicode.Me,
	"Mn": unicode.Mn,
	"N":  unicode.N,
	"Nd": unicode.Nd,
	"Nl": unicode.Nl,
	"No": unicode.No,
	"P":  unicode.P,
	"Pc": unicode.Pc,
	"Pd": unicode.Pd,
	"Pe": unicode.Pe,
	"Pf": unicode.Pf,
	"Pi": unicode.Pi,
	"Po": unicode.Po,
	"Ps": unicode.Ps,
	"S":  unicode.S,
	"Sc": unicode.Sc,
	"Sk": unicode.Sk,
	"Sm": unicode.Sm,
	"So": unicode.So,
	"Z":  unicode.Z,
	"Zl": unicode.Zl,
	"Zp": unicode.Zp,
	"Zs": unicode.Zs,

	// Binary Properties (unicode.Properties)
	"ASCII_Hex_Digit":                    unicode.ASCII_Hex_Digit,
	"Bidi_Control":                       unicode.Bidi_Control,
	"Dash":                               unicode.Dash,
	"Deprecated":                         unicode.Deprecated,
	"Diacritic":                          unicode.Diacritic,
	"Extender":                           unicode.Extender,
	"Hex_Digit":                          unicode.Hex_Digit,
	"Hyphen":                             unicode.Hyphen,
	"IDS_Binary_Operator":                unicode.IDS_Binary_Operator,
	"IDS_Trinary_Operator":               unicode.IDS_Trinary_Operator,
	"Ideographic":                        unicode.Ideographic,
	"Join_Control":                       unicode.Join_Control,
	"Logical_Order_Exception":            unicode.Logical_Order_Exception,
	"Noncharacter_Code_Point":            unicode.Noncharacter_Code_Point,
	"Other_Alphabetic":                   unicode.Other_Alphabetic,
	"Other_Default_Ignorable_Code_Point": unicode.Other_Default_Ignorable_Code_Point,
	"Other_Grapheme_Extend":              unicode.Other_Grapheme_Extend,
	"Other_ID_Continue":                  unicode.Other_ID_Continue,
	"Other_ID_Start":                     unicode.Other_ID_Start,
	"Other_Lowercase":                    unicode.Other_Lowercase,
	"Other_Math":                         unicode.Other_Math,
	"Other_Uppercase":                    unicode.Other_Uppercase,
	"Pattern_Syntax":                     unicode.Pattern_Syntax,
	"Pattern_White_Space":                unicode.Pattern_White_Space,
	"Prepended_Concatenation_Mark":       unicode.Prepended_Concatenation_Mark,
	"Quotation_Mark":                     unicode.Quotation_Mark,
	"Radical":                            unicode.Radical,
	"Regional_Indicator":                 unicode.Regional_Indicator,
	"STerm":                              unicode.STerm,
	"Sentence_Terminal":                  unicode.Sentence_Terminal,
	"Soft_Dotted":                        unicode.Soft_Dotted,
	"Terminal_Punctuation":               unicode.Terminal_Punctuation,
	"Unified_Ideograph":                  unicode.Unified_Ideograph,
	"Variation_Selector":                 unicode.Variation_Selector,
	"White_Space":                        unicode.White_Space,
}

// UnicodeTable returns the Go standard-library Unicode range table for a
// supported case-sensitive Prosa Unicode general-category or property name.
func UnicodeTable(name string) (*unicode.RangeTable, bool) {
	tbl, ok := unicodeTables[name]
	return tbl, ok
}
