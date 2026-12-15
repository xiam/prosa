package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/xiam/prosa/lemonimport"
)

const cliUsage = "usage: lemon2prosa -in FILE.y [-out FILE.prosa] [-bindings-out FILE.json] [-roots NAME[,NAME...]] [-D NAME...] [-select-manifest FILE.json] [-augment FILE.json] [-augment-sha256 HEX] [-choice-policy first|longest] [-report-out FILE.json] [-report-detail summary|full] [-report-only] [-verify-sha256 HEX]"

type multiFlag []string

func (m *multiFlag) String() string {
	return strings.Join(*m, ",")
}

func (m *multiFlag) Set(val string) error {
	*m = append(*m, val)
	return nil
}

func splitPathComponents(p string) []string {
	raw := strings.Split(p, string(filepath.Separator))
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func resolveDestPath(p string) (string, error) {
	var cur string
	var rest []string
	if filepath.IsAbs(p) {
		cur = string(filepath.Separator)
		rest = splitPathComponents(p[1:])
	} else {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		if realWD, err := filepath.EvalSymlinks(wd); err == nil {
			wd = realWD
		}
		cur = wd
		rest = splitPathComponents(p)
	}
	hops := 0
	for len(rest) > 0 {
		seg := rest[0]
		rest = rest[1:]
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, seg)
		fi, err := os.Lstat(next)
		if err == nil && fi.Mode()&os.ModeSymlink != 0 {
			hops++
			if hops > 40 {
				return "", fmt.Errorf("too many symlink hops resolving %s", p)
			}
			target, err := os.Readlink(next)
			if err != nil {
				return "", err
			}
			if filepath.IsAbs(target) {
				cur = string(filepath.Separator)
				rest = append(splitPathComponents(target[1:]), rest...)
			} else {
				rest = append(splitPathComponents(target), rest...)
			}
			continue
		}
		cur = next
	}
	return filepath.Clean(cur), nil
}

func sameOutputFile(a, b string) (bool, error) {
	ra, err := resolveDestPath(a)
	if err != nil {
		return false, err
	}
	rb, err := resolveDestPath(b)
	if err != nil {
		return false, err
	}
	if ra == rb {
		return true, nil
	}
	fiA, errA := os.Stat(a)
	fiB, errB := os.Stat(b)
	if errA == nil && errB == nil && os.SameFile(fiA, fiB) {
		return true, nil
	}
	return false, nil
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("lemon2prosa", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	inPath := flags.String("in", "", "input Lemon .y grammar file")
	outPath := flags.String("out", "", "output Prosa fragment file (defaults to stdout)")
	bindingsOutPath := flags.String("bindings-out", "", "optional Prosa host-bindings JSON output file")
	rootsFlag := flags.String("roots", "", "comma-separated root nonterminals")
	var defines multiFlag
	flags.Var(&defines, "D", "define preprocessor macro symbol for %ifdef/%ifndef (repeatable)")
	manifestPath := flags.String("select-manifest", "", "optional JSON selection manifest")
	augmentPath := flags.String("augment", "", "optional grammar-neutral CategoryAugmentation JSON file")
	augmentSHA := flags.String("augment-sha256", "", "optional expected SHA-256 hex digest of raw -augment JSON file")
	choicePolicy := flags.String("choice-policy", "", "target Prosa choice policy (first or longest; defaults to longest)")
	reportOutPath := flags.String("report-out", "", "optional JSON conversion report output file")
	reportAliasPath := flags.String("report", "", "alias for -report-out")
	reportDetail := flags.String("report-detail", lemonimport.ReportDetailSummary, "JSON report verbosity (summary or full)")
	reportOnly := flags.Bool("report-only", false, "emit diagnostic report only without requiring compilable Prosa")
	verifySHA := flags.String("verify-sha256", "", "optional expected SHA-256 hex digest of input file")

	if err := flags.Parse(args); err != nil {
		return fmt.Errorf("%w\n%s", err, cliUsage)
	}
	reportDetailExplicit := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "report-detail" {
			reportDetailExplicit = true
		}
	})
	if flags.NArg() != 0 {
		return fmt.Errorf("%s", cliUsage)
	}
	if *reportOutPath != "" && *reportAliasPath != "" {
		return fmt.Errorf("-report-out and -report are aliases and cannot both be set")
	}
	reportPath := *reportOutPath
	if reportPath == "" {
		reportPath = *reportAliasPath
	}

	if *inPath == "" && *augmentPath == "" {
		return fmt.Errorf("%s", cliUsage)
	}
	if *augmentSHA != "" && *augmentPath == "" {
		return fmt.Errorf("-augment-sha256 requires -augment")
	}
	if *inPath == "" {
		if *rootsFlag != "" || len(defines) > 0 || *manifestPath != "" || *verifySHA != "" || *choicePolicy != "" || *bindingsOutPath != "" || reportDetailExplicit {
			return fmt.Errorf("-roots, -D, -select-manifest, -verify-sha256, -choice-policy, -bindings-out, and -report-detail require -in")
		}
	}
	if *reportDetail != lemonimport.ReportDetailSummary && *reportDetail != lemonimport.ReportDetailFull {
		return fmt.Errorf("unsupported -report-detail %q (expected %s or %s)", *reportDetail, lemonimport.ReportDetailSummary, lemonimport.ReportDetailFull)
	}
	if *reportOnly && *outPath != "" {
		return fmt.Errorf("-report-only and -out are mutually exclusive")
	}
	if *reportOnly && *bindingsOutPath != "" {
		return fmt.Errorf("-report-only and -bindings-out are mutually exclusive")
	}

	type namedDest struct {
		flag string
		path string
	}
	var dests []namedDest
	if *outPath != "" {
		dests = append(dests, namedDest{"-out", *outPath})
	}
	if reportPath != "" {
		dests = append(dests, namedDest{"-report-out", reportPath})
	}
	if *bindingsOutPath != "" {
		dests = append(dests, namedDest{"-bindings-out", *bindingsOutPath})
	}
	for i := 0; i < len(dests); i++ {
		for j := i + 1; j < len(dests); j++ {
			same, err := sameOutputFile(dests[i].path, dests[j].path)
			if err != nil {
				return err
			}
			if same {
				return fmt.Errorf("%s and %s must not refer to the same file: %s", dests[i].flag, dests[j].flag, dests[i].path)
			}
		}
	}

	var aug *lemonimport.CategoryAugmentation
	var augFileSHA string
	if *augmentPath != "" {
		augRaw, err := os.ReadFile(*augmentPath)
		if err != nil {
			return err
		}
		if *augmentSHA != "" {
			if err := lemonimport.VerifySHA256(augRaw, *augmentSHA); err != nil {
				return fmt.Errorf("%s: %w", *augmentPath, err)
			}
		}
		augFileSHA = lemonimport.SHA256Hex(augRaw)
		aug, err = lemonimport.ParseCategoryAugmentation(augRaw)
		if err != nil {
			return fmt.Errorf("%s: %w", *augmentPath, err)
		}
	}

	if *inPath == "" {
		if err := lemonimport.ValidateStandaloneCategoryAugmentation(aug); err != nil {
			return fmt.Errorf("%s: %w", *augmentPath, err)
		}
		if reportPath != "" || *reportOnly {
			categories := make(map[string]int, len(aug.RuleOrder))
			totalEntries := 0
			for _, ruleName := range aug.RuleOrder {
				count := len(aug.RuleTokens[ruleName])
				categories[ruleName] = count
				totalEntries += count
			}
			summary := struct {
				SourceName    string         `json:"sourceName,omitempty"`
				InputSHA256   string         `json:"inputSha256"`
				AugmentSHA256 string         `json:"augmentSha256"`
				TotalEntries  int            `json:"totalEntries"`
				Categories    map[string]int `json:"categories"`
			}{
				SourceName:    aug.SourceName,
				InputSHA256:   aug.InputSHA256,
				AugmentSHA256: augFileSHA,
				TotalEntries:  totalEntries,
				Categories:    categories,
			}
			data, err := json.MarshalIndent(summary, "", "  ")
			if err != nil {
				return err
			}
			data = append(data, '\n')
			if reportPath != "" {
				if err := os.WriteFile(reportPath, data, 0644); err != nil {
					return err
				}
			}
			if *reportOnly {
				if reportPath == "" {
					_, err = stdout.Write(data)
					return err
				}
				return nil
			}
		}
		var out strings.Builder
		out.WriteString("// Generated by lemon2prosa -augment — do not hand-edit.\n")
		out.WriteString("// augment sha256: ")
		out.WriteString(augFileSHA)
		out.WriteString("\n")
		out.WriteString(lemonimport.EmitCategoryProsa(aug))
		if *outPath != "" {
			return os.WriteFile(*outPath, []byte(out.String()), 0644)
		}
		_, err := io.WriteString(stdout, out.String())
		return err
	}

	var manifest *lemonimport.SelectManifest
	if *manifestPath != "" {
		mRaw, err := os.ReadFile(*manifestPath)
		if err != nil {
			return err
		}
		manifest, err = lemonimport.ParseSelectManifest(mRaw)
		if err != nil {
			return fmt.Errorf("%s: %w", *manifestPath, err)
		}
	}

	raw, err := os.ReadFile(*inPath)
	if err != nil {
		return err
	}
	if *verifySHA != "" {
		if err := lemonimport.VerifySHA256(raw, *verifySHA); err != nil {
			return fmt.Errorf("%s: %w", *inPath, err)
		}
	}

	grammar, err := lemonimport.ParseWithOptions(string(raw), lemonimport.ParseOptions{
		Filename: *inPath,
		Defines:  defines,
	})
	if err != nil {
		var srcErr *lemonimport.SourceError
		if errors.As(err, &srcErr) {
			return err
		}
		return fmt.Errorf("%s: %w", *inPath, err)
	}

	var roots []string
	if strings.TrimSpace(*rootsFlag) != "" {
		for _, part := range strings.Split(*rootsFlag, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				roots = append(roots, part)
			}
		}
	}

	var augs []*lemonimport.CategoryAugmentation
	if aug != nil {
		augs = append(augs, aug)
	}

	res, convErr := lemonimport.Convert(grammar, lemonimport.ConvertOptions{
		Roots:         roots,
		ReportOnly:    *reportOnly,
		InputSHA256:   lemonimport.SHA256Hex(raw),
		ChoicePolicy:  *choicePolicy,
		ReportDetail:  *reportDetail,
		Augmentations: augs,
		Manifest:      manifest,
	})

	if convErr != nil {
		return convErr
	}

	if reportPath != "" {
		data, err := json.MarshalIndent(res.Report, "", "  ")
		if err != nil {
			return err
		}
		data = append(data, '\n')
		if err := os.WriteFile(reportPath, data, 0644); err != nil {
			return err
		}
	}

	if *reportOnly {
		if reportPath == "" {
			data, err := json.MarshalIndent(res.Report, "", "  ")
			if err != nil {
				return err
			}
			data = append(data, '\n')
			_, err = stdout.Write(data)
			return err
		}
		return nil
	}

	if *bindingsOutPath != "" {
		if !res.Report.Compilable {
			return fmt.Errorf("cannot emit -bindings-out for non-compilable grammar")
		}
		bData, err := lemonimport.GenerateTokenBindings(res.Report.ExternalTokens, res.Report.ChoicePolicy)
		if err != nil {
			return err
		}
		if err := os.WriteFile(*bindingsOutPath, bData, 0644); err != nil {
			return err
		}
	}

	if *outPath != "" {
		return os.WriteFile(*outPath, []byte(res.Prosa), 0644)
	}
	_, err = io.WriteString(stdout, res.Prosa)
	return err
}
