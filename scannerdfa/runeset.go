package scannerdfa

import (
	"sort"
	"unicode"
	"unicode/utf8"
)

// runeRange is an inclusive range [lo, hi] of valid Unicode scalar values.
type runeRange struct {
	lo, hi rune
}

// runeSet is a canonical (sorted, disjoint, non-adjacent) set of valid Unicode
// scalar value ranges, never containing UTF-16 surrogates (0xD800..0xDFFF).
type runeSet []runeRange

const (
	surrogateLo rune = 0xD800
	surrogateHi rune = 0xDFFF
)

func runeSetFromSingle(r rune) runeSet {
	return normalizeRuneSet([]runeRange{{lo: r, hi: r}})
}

func runeSetFromRange(lo, hi rune) runeSet {
	if hi < lo {
		return nil
	}
	return normalizeRuneSet([]runeRange{{lo: lo, hi: hi}})
}

func runeSetFromString(s string) runeSet {
	var ranges []runeRange
	for _, r := range s {
		ranges = append(ranges, runeRange{lo: r, hi: r})
	}
	return normalizeRuneSet(ranges)
}

func runeSetFromUnicodeTable(rt *unicode.RangeTable) runeSet {
	if rt == nil {
		return nil
	}
	var ranges []runeRange
	for _, r16 := range rt.R16 {
		if r16.Stride == 1 {
			ranges = append(ranges, runeRange{lo: rune(r16.Lo), hi: rune(r16.Hi)})
		} else {
			for r := uint32(r16.Lo); r <= uint32(r16.Hi); r += uint32(r16.Stride) {
				ranges = append(ranges, runeRange{lo: rune(r), hi: rune(r)})
			}
		}
	}
	for _, r32 := range rt.R32 {
		if r32.Stride == 1 {
			ranges = append(ranges, runeRange{lo: rune(r32.Lo), hi: rune(r32.Hi)})
		} else {
			for r := r32.Lo; r <= r32.Hi; r += r32.Stride {
				ranges = append(ranges, runeRange{lo: rune(r), hi: rune(r)})
			}
		}
	}
	return normalizeRuneSet(ranges)
}

func normalizeRuneSet(in []runeRange) runeSet {
	if len(in) == 0 {
		return nil
	}
	// Clamp to valid Unicode scalar values and split around surrogates.
	cleaned := make([]runeRange, 0, len(in))
	for _, rr := range in {
		lo, hi := rr.lo, rr.hi
		if lo < 0 {
			lo = 0
		}
		if hi > unicode.MaxRune {
			hi = unicode.MaxRune
		}
		if hi < lo {
			continue
		}
		if hi < surrogateLo || lo > surrogateHi {
			cleaned = append(cleaned, runeRange{lo: lo, hi: hi})
			continue
		}
		if lo < surrogateLo {
			cleaned = append(cleaned, runeRange{lo: lo, hi: surrogateLo - 1})
		}
		if hi > surrogateHi {
			cleaned = append(cleaned, runeRange{lo: surrogateHi + 1, hi: hi})
		}
	}
	if len(cleaned) == 0 {
		return nil
	}

	sort.Slice(cleaned, func(i, j int) bool {
		if cleaned[i].lo != cleaned[j].lo {
			return cleaned[i].lo < cleaned[j].lo
		}
		return cleaned[i].hi < cleaned[j].hi
	})

	out := make(runeSet, 0, len(cleaned))
	cur := cleaned[0]
	for _, next := range cleaned[1:] {
		if next.lo <= cur.hi+1 {
			if next.hi > cur.hi {
				cur.hi = next.hi
			}
		} else {
			out = append(out, cur)
			cur = next
		}
	}
	out = append(out, cur)
	return out
}

func unionRuneSets(sets ...runeSet) runeSet {
	total := 0
	for _, s := range sets {
		total += len(s)
	}
	if total == 0 {
		return nil
	}
	all := make([]runeRange, 0, total)
	for _, s := range sets {
		all = append(all, s...)
	}
	return normalizeRuneSet(all)
}

func complementRuneSet(s runeSet) runeSet {
	// Subtract s from [0, 0xD7FF] U [0xE000, 0x10FFFF].
	var out []runeRange
	cur := rune(0)
	for _, rr := range s {
		if cur < rr.lo {
			out = append(out, runeRange{lo: cur, hi: rr.lo - 1})
		}
		cur = rr.hi + 1
	}
	if cur <= unicode.MaxRune {
		out = append(out, runeRange{lo: cur, hi: unicode.MaxRune})
	}
	return normalizeRuneSet(out)
}

// foldRuneSet closes s under Go's unicode.SimpleFold equivalence relation.
func foldRuneSet(s runeSet) runeSet {
	if len(s) == 0 {
		return nil
	}
	out := make([]runeRange, len(s), len(s)*2)
	copy(out, s)
	for _, rr := range s {
		for r := rr.lo; r <= rr.hi; r++ {
			for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
				out = append(out, runeRange{lo: f, hi: f})
			}
		}
	}
	return normalizeRuneSet(out)
}

// asciiFoldRuneSet closes s under ASCII case folding ('a'..'z' <-> 'A'..'Z').
func asciiFoldRuneSet(s runeSet) runeSet {
	if len(s) == 0 {
		return nil
	}
	out := make([]runeRange, len(s), len(s)+2)
	copy(out, s)
	for _, rr := range s {
		// Intersect with 'a'..'z'.
		lo := maxRune(rr.lo, 'a')
		hi := minRune(rr.hi, 'z')
		if lo <= hi {
			out = append(out, runeRange{lo: lo - ('a' - 'A'), hi: hi - ('a' - 'A')})
		}
		// Intersect with 'A'..'Z'.
		lo = maxRune(rr.lo, 'A')
		hi = minRune(rr.hi, 'Z')
		if lo <= hi {
			out = append(out, runeRange{lo: lo + ('a' - 'A'), hi: hi + ('a' - 'A')})
		}
	}
	return normalizeRuneSet(out)
}

func minRune(a, b rune) rune {
	if a < b {
		return a
	}
	return b
}

func maxRune(a, b rune) rune {
	if a > b {
		return a
	}
	return b
}

// byteRange is an inclusive range of UTF-8 bytes [lo, hi].
type byteRange struct {
	lo, hi byte
}

// utf8Seq is a sequence of 1..4 byte ranges matching a contiguous set of
// valid UTF-8 encodings.
type utf8Seq []byteRange

// utf8Sequences compiles a canonical runeSet into a list of UTF-8 byte-range
// sequences that match the exact same set of Unicode scalar values.
func utf8Sequences(s runeSet) []utf8Seq {
	var seqs []utf8Seq
	for _, rr := range s {
		appendUTF8Range(&seqs, rr.lo, rr.hi)
	}
	return seqs
}

func appendUTF8Range(out *[]utf8Seq, lo, hi rune) {
	// Split at UTF-8 byte-length boundaries.
	type band struct{ lo, hi rune }
	bands := [4]band{
		{0x0000, 0x007F},
		{0x0080, 0x07FF},
		{0x0800, 0xFFFF},
		{0x10000, 0x10FFFF},
	}
	for _, b := range bands {
		subLo := maxRune(lo, b.lo)
		subHi := minRune(hi, b.hi)
		if subLo <= subHi {
			splitSameLenUTF8(out, subLo, subHi)
		}
	}
}

func splitSameLenUTF8(out *[]utf8Seq, lo, hi rune) {
	var a, b [utf8.UTFMax]byte
	n := utf8.EncodeRune(a[:], lo)
	utf8.EncodeRune(b[:], hi)
	splitByteSeq(out, a[:n], b[:n])
}

func splitByteSeq(out *[]utf8Seq, lo, hi []byte) {
	n := len(lo)
	if n == 1 {
		*out = append(*out, utf8Seq{{lo: lo[0], hi: hi[0]}})
		return
	}

	// Find the first byte position where lo and hi differ.
	diff := 0
	for diff < n && lo[diff] == hi[diff] {
		diff++
	}
	if diff == n {
		seq := make(utf8Seq, n)
		for i := 0; i < n; i++ {
			seq[i] = byteRange{lo: lo[i], hi: hi[i]}
		}
		*out = append(*out, seq)
		return
	}

	// Check if all trailing bytes after diff span the full continuation range [0x80, 0xBF].
	fullSuffix := true
	for i := diff + 1; i < n; i++ {
		if lo[i] != 0x80 || hi[i] != 0xBF {
			fullSuffix = false
			break
		}
	}
	if fullSuffix {
		seq := make(utf8Seq, n)
		for i := 0; i < n; i++ {
			seq[i] = byteRange{lo: lo[i], hi: hi[i]}
		}
		*out = append(*out, seq)
		return
	}

	// Split into up to 3 parts at position diff:
	// 1. lo .. [lo[0..diff], 0xBF, ..., 0xBF]
	// 2. [lo[0..diff-1], lo[diff]+1, 0x80...] .. [lo[0..diff-1], hi[diff]-1, 0xBF...]
	// 3. [hi[0..diff], 0x80, ..., 0x80] .. hi
	if !isAllMinCont(lo[diff+1:]) {
		midHi := make([]byte, n)
		copy(midHi, lo[:diff+1])
		for i := diff + 1; i < n; i++ {
			midHi[i] = 0xBF
		}
		splitByteSeq(out, lo, midHi)
		lo = nextByteSeq(midHi)
	}

	if !isAllMaxCont(hi[diff+1:]) {
		midLo := make([]byte, n)
		copy(midLo, hi[:diff+1])
		for i := diff + 1; i < n; i++ {
			midLo[i] = 0x80
		}
		if compareBytes(lo, midLo) < 0 {
			splitByteSeq(out, lo, prevByteSeq(midLo))
		}
		splitByteSeq(out, midLo, hi)
		return
	}

	if compareBytes(lo, hi) <= 0 {
		splitByteSeq(out, lo, hi)
	}
}

func isAllMinCont(b []byte) bool {
	for _, x := range b {
		if x != 0x80 {
			return false
		}
	}
	return true
}

func isAllMaxCont(b []byte) bool {
	for _, x := range b {
		if x != 0xBF {
			return false
		}
	}
	return true
}

func nextByteSeq(b []byte) []byte {
	out := make([]byte, len(b))
	copy(out, b)
	for i := len(out) - 1; i >= 0; i-- {
		if i > 0 && out[i] == 0xBF {
			out[i] = 0x80
		} else {
			out[i]++
			break
		}
	}
	return out
}

func prevByteSeq(b []byte) []byte {
	out := make([]byte, len(b))
	copy(out, b)
	for i := len(out) - 1; i >= 0; i-- {
		if i > 0 && out[i] == 0x80 {
			out[i] = 0xBF
		} else {
			out[i]--
			break
		}
	}
	return out
}

func compareBytes(a, b []byte) int {
	for i := range a {
		if a[i] < b[i] {
			return -1
		}
		if a[i] > b[i] {
			return 1
		}
	}
	return 0
}
