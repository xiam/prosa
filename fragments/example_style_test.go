package fragments_test

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
)

func prosaDeclGroup(keyword string) string {
	switch keyword {
	case "language", "version", "fragment", "import":
		return "header"
	case "skip", "class", "pattern", "token":
		return "lexical"
	case "node", "expr", "anyof", "rule":
		return "syntax"
	case "root":
		return "entry"
	default:
		return ""
	}
}

func updateBraceDepth(line string, depth int) int {
	inString := false
	escaped := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inString = false
			}
			continue
		}
		if ch == '/' && i+1 < len(line) && line[i+1] == '/' {
			break
		}
		switch ch {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			if depth > 0 {
				depth--
			}
		}
	}
	return depth
}

func splitPhysicalLines(source string) []string {
	normalized := strings.ReplaceAll(source, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	return strings.Split(normalized, "\n")
}

func leadingIdentifier(s string) string {
	for i, r := range s {
		if i == 0 {
			if !unicode.IsLetter(r) && r != '_' {
				return ""
			}
			continue
		}
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' {
			return s[:i]
		}
	}
	return s
}

func checkProsaParagraphStyle(source string, startLine int, srcName string) []string {
	var violations []string
	lines := splitPhysicalLines(source)
	depth := 0
	prevGroup := ""
	prevKeyword := ""
	sawBlank := false

	for idx, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			sawBlank = true
			continue
		}
		if strings.HasPrefix(trimmed, "//") {
			continue
		}

		if depth == 0 {
			if kw := leadingIdentifier(trimmed); kw != "" {
				if group := prosaDeclGroup(kw); group != "" {
					if prevGroup != "" && group != prevGroup && !sawBlank {
						violations = append(violations, fmt.Sprintf(
							"%s:%d: missing blank line between %s (%s) and %s (%s)",
							srcName, startLine+idx, prevKeyword, prevGroup, kw, group,
						))
					}
					prevGroup = group
					prevKeyword = kw
				}
			}
		}

		sawBlank = false
		depth = updateBraceDepth(raw, depth)
	}
	return violations
}

type fencedProsaBlock struct {
	startLine int
	content   string
}

func parseFenceOpen(trimmed string) (char byte, count int, info string, ok bool) {
	if len(trimmed) < 3 {
		return 0, 0, "", false
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0, "", false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, "", false
	}
	rest := strings.TrimSpace(trimmed[n:])
	if ch == '`' && strings.ContainsRune(rest, '`') {
		return 0, 0, "", false
	}
	return ch, n, rest, true
}

func isFenceClose(trimmed string, char byte, minCount int) bool {
	if len(trimmed) < minCount || trimmed[0] != char {
		return false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == char {
		n++
	}
	return n >= minCount && strings.TrimSpace(trimmed[n:]) == ""
}

func stripBlockQuotePrefix(line string, maxDepth int) (string, int) {
	s := line
	depth := 0
	for maxDepth < 0 || depth < maxDepth {
		trimmedLeft := strings.TrimLeft(s, " \t")
		if !strings.HasPrefix(trimmedLeft, ">") {
			return s, depth
		}
		s = trimmedLeft[1:]
		if strings.HasPrefix(s, " ") {
			s = s[1:]
		}
		depth++
	}
	return s, depth
}

func extractProsaFencedBlocks(markdown string) []fencedProsaBlock {
	var blocks []fencedProsaBlock
	lines := splitPhysicalLines(markdown)
	inBlock := false
	isProsa := false
	var fenceChar byte
	fenceLen := 0
	openQuoteDepth := 0
	blockStart := 0
	var buf []string

	closeBlock := func() {
		if isProsa {
			blocks = append(blocks, fencedProsaBlock{
				startLine: blockStart,
				content:   strings.Join(buf, "\n"),
			})
		}
		inBlock = false
		isProsa = false
		openQuoteDepth = 0
		buf = nil
	}

	for i, rawLine := range lines {
		if inBlock {
			line, qDepth := stripBlockQuotePrefix(rawLine, openQuoteDepth)
			if qDepth < openQuoteDepth {
				closeBlock()
			} else {
				trimmed := strings.TrimSpace(line)
				if isFenceClose(trimmed, fenceChar, fenceLen) {
					closeBlock()
					continue
				}
				if isProsa {
					buf = append(buf, line)
				}
				continue
			}
		}

		line, qDepth := stripBlockQuotePrefix(rawLine, -1)
		trimmed := strings.TrimSpace(line)
		ch, n, info, ok := parseFenceOpen(trimmed)
		if ok {
			inBlock = true
			fenceChar = ch
			fenceLen = n
			openQuoteDepth = qDepth
			fields := strings.Fields(info)
			isProsa = len(fields) > 0 && fields[0] == "prosa"
			blockStart = i + 2 // 1-based line number of first line inside fence
			buf = nil
		}
	}
	return blocks
}

func TestProsaParagraphStyleCheck(t *testing.T) {
	dense := strings.Join([]string{
		`language Records`,
		`token Word = [\p{L}]+`,
		`token Equals = "="`,
		`token Separator = ";"`,
		`node Record = Word->key Equals Word->value`,
		`root File = Record->records (Separator Record->records)*`,
	}, "\n")

	violations := checkProsaParagraphStyle(dense, 1, "dense.prosa")
	if len(violations) != 3 {
		t.Fatalf("expected 3 paragraph-grouping violations for dense grammar, got %d: %v", len(violations), violations)
	}

	grouped := strings.Join([]string{
		`language Records`,
		``,
		`// Lexical rules.`,
		`token Word = [\p{L}]+`,
		`token Equals = "="`,
		`token Separator = ";"`,
		``,
		`// Syntax rules.`,
		`node Record = Word->key Equals Word->value`,
		``,
		`root File = Record->records (Separator Record->records)*`,
	}, "\n")

	if got := checkProsaParagraphStyle(grouped, 1, "grouped.prosa"); len(got) != 0 {
		t.Fatalf("expected 0 violations for paragraph-grouped grammar, got: %v", got)
	}

	bracedInternalBlank := strings.Join([]string{
		`node Item = {`,
		`    "a"`,
		``,
		`}`,
		`root File = Item`,
	}, "\n")

	bracedViolations := checkProsaParagraphStyle(bracedInternalBlank, 1, "braced.prosa")
	if len(bracedViolations) != 1 || !strings.Contains(bracedViolations[0], "braced.prosa:5:") {
		t.Fatalf("expected 1 violation on line 5 for braced node with internal blank line before root, got: %v", bracedViolations)
	}

	fourBacktickMD := strings.Join([]string{
		`# Example`,
		``,
		"````prosa",
		`language Probe`,
		`root Entry = Entry{0}`,
		"````",
	}, "\n")

	blocks := extractProsaFencedBlocks(fourBacktickMD)
	if len(blocks) != 1 {
		t.Fatalf("expected 1 fenced prosa block from 4-backtick fence, got %d", len(blocks))
	}
	mdViolations := checkProsaParagraphStyle(blocks[0].content, blocks[0].startLine, "sample.md")
	if len(mdViolations) != 1 || !strings.Contains(mdViolations[0], "sample.md:5:") {
		t.Fatalf("expected 1 violation on sample.md:5 for 4-backtick prosa fence, got: %v", mdViolations)
	}

	threeLineSample := []string{
		`language Probe`,
		`token A = "a"`,
		`root Entry = A`,
	}
	for _, tc := range []struct {
		name string
		sep  string
	}{
		{name: "LF", sep: "\n"},
		{name: "CRLF", sep: "\r\n"},
		{name: "CR", sep: "\r"},
	} {
		got := checkProsaParagraphStyle(strings.Join(threeLineSample, tc.sep), 1, tc.name+".prosa")
		if len(got) != 2 || !strings.Contains(got[0], tc.name+".prosa:2:") || !strings.Contains(got[1], tc.name+".prosa:3:") {
			t.Fatalf("%s: expected 2 violations on lines 2 and 3, got: %v", tc.name, got)
		}
	}

	quotedMD := strings.Join([]string{
		"> ```prosa",
		`> language Probe`,
		`> token A = "a"`,
		`> root Entry = A`,
		"> ```",
	}, "\n")
	quotedBlocks := extractProsaFencedBlocks(quotedMD)
	if len(quotedBlocks) != 1 {
		t.Fatalf("expected 1 fenced prosa block from block-quoted fence, got %d", len(quotedBlocks))
	}
	quotedViolations := checkProsaParagraphStyle(quotedBlocks[0].content, quotedBlocks[0].startLine, "quoted.md")
	if len(quotedViolations) != 2 || !strings.Contains(quotedViolations[0], "quoted.md:3:") || !strings.Contains(quotedViolations[1], "quoted.md:4:") {
		t.Fatalf("expected 2 violations on quoted.md lines 3 and 4, got: %v", quotedViolations)
	}

	falseCloseMD := strings.Join([]string{
		"```text",
		"> ```",
		"```",
		"",
		"```prosa",
		`language Probe`,
		`token A = "a"`,
		`root Entry = A`,
		"```",
	}, "\n")
	falseCloseBlocks := extractProsaFencedBlocks(falseCloseMD)
	if len(falseCloseBlocks) != 1 {
		t.Fatalf("expected 1 fenced prosa block after text fence containing '> ```', got %d", len(falseCloseBlocks))
	}
	falseCloseViolations := checkProsaParagraphStyle(falseCloseBlocks[0].content, falseCloseBlocks[0].startLine, "false_close.md")
	if len(falseCloseViolations) != 2 || !strings.Contains(falseCloseViolations[0], "false_close.md:7:") || !strings.Contains(falseCloseViolations[1], "false_close.md:8:") {
		t.Fatalf("expected 2 violations on false_close.md lines 7 and 8, got: %v", falseCloseViolations)
	}

	for _, tc := range []struct {
		name   string
		source string
	}{
		{
			name:   "compact-import",
			source: "import\"./support.prosa\"\nnode Value = support.Item",
		},
		{
			name:   "spaced-import",
			source: "import \"./support.prosa\"\nnode Value = support.Item",
		},
	} {
		got := checkProsaParagraphStyle(tc.source, 1, tc.name+".prosa")
		if len(got) != 1 || !strings.Contains(got[0], tc.name+".prosa:2:") {
			t.Fatalf("%s: expected 1 violation on line 2, got: %v", tc.name, got)
		}
	}
}

func TestExamplesAndDocsParagraphStyle(t *testing.T) {
	repoRoot := filepath.Clean("..")
	var allViolations []string
	prosaFiles := 0
	docBlocks := 0

	examplesDir := filepath.Join(repoRoot, "examples")
	err := filepath.WalkDir(examplesDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || filepath.Ext(path) != ".prosa" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		prosaFiles++
		rel, err := filepath.Rel(repoRoot, path)
		if err != nil {
			rel = path
		}
		allViolations = append(allViolations, checkProsaParagraphStyle(string(data), 1, rel)...)
		return nil
	})
	if err != nil {
		t.Fatalf("walk examples: %v", err)
	}

	mdPaths := []string{filepath.Join(repoRoot, "README.md")}
	docsDir := filepath.Join(repoRoot, "docs")
	err = filepath.WalkDir(docsDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		if filepath.Ext(path) != ".md" {
			return nil
		}
		mdPaths = append(mdPaths, path)
		return nil
	})
	if err != nil {
		t.Fatalf("walk docs: %v", err)
	}

	for _, path := range mdPaths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		rel, err := filepath.Rel(repoRoot, path)
		if err != nil {
			rel = path
		}
		for _, block := range extractProsaFencedBlocks(string(data)) {
			docBlocks++
			allViolations = append(allViolations, checkProsaParagraphStyle(block.content, block.startLine, rel)...)
		}
	}

	if prosaFiles == 0 {
		t.Fatal("expected at least one .prosa file under examples/")
	}
	if docBlocks == 0 {
		t.Fatal("expected at least one fenced prosa block in docs/ or README.md")
	}
	if len(allViolations) > 0 {
		t.Fatalf("paragraph style violations found:\n%s", strings.Join(allViolations, "\n"))
	}
}
