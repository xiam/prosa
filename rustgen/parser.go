package rustgen

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/xiam/prosa/codegenir"
	f "github.com/xiam/prosa/fragments"
)

type parserEmitter struct {
	mod           *codegenir.Module
	mode          codegenir.Mode
	ruleIndex     map[f.Identity]int
	explicitRules map[f.Identity]bool
	currentRule   *codegenir.Rule
	buf           *bytes.Buffer
	tempSeq       int
}

func emitParser(buf *bytes.Buffer, mod *codegenir.Module, mode codegenir.Mode, rulePolicies map[f.Identity]codegenir.RulePolicy) error {
	explicit := make(map[f.Identity]bool, len(rulePolicies))
	for id, pol := range rulePolicies {
		if pol.Lookahead > 0 || pol.UnboundedLookahead {
			explicit[id] = true
		}
	}
	e := &parserEmitter{
		mod:           mod,
		mode:          mode,
		ruleIndex:     make(map[f.Identity]int, len(mod.Rules)),
		explicitRules: explicit,
		buf:           buf,
	}
	for i, r := range mod.Rules {
		e.ruleIndex[r.Symbol.ID] = i
	}

	e.emitHelpers()
	for i := range mod.Rules {
		e.currentRule = &mod.Rules[i]
		if err := e.emitRule(i, &mod.Rules[i]); err != nil {
			return err
		}
	}
	e.currentRule = nil
	return e.emitEntrypoints()
}

func (e *parserEmitter) nextTemp(prefix string) string {
	e.tempSeq++
	return fmt.Sprintf("__%s_%d", prefix, e.tempSeq)
}

func (e *parserEmitter) emitHelpers() {
	e.buf.WriteString(`// --- Generated parser helpers ---

#[derive(Debug, Clone, Default)]
struct NodeDelta {
    tokens: Vec<Token>,
    children: Vec<Node>,
    fields: Fields,
}

impl NodeDelta {
    fn new() -> Self {
        Self::default()
    }

    fn merge_into(self, node: &mut Node) {
        node.tokens.extend(self.tokens);
        node.children.extend(self.children);
        for (k, v) in self.fields {
            node.fields.entry(k).or_default().extend(v);
        }
    }

    fn merge_delta(&mut self, other: NodeDelta) {
        self.tokens.extend(other.tokens);
        self.children.extend(other.children);
        for (k, v) in other.fields {
            self.fields.entry(k).or_default().extend(v);
        }
    }

    fn add_token(&mut self, tok: Token, capture: Option<&str>) {
        if let Some(name) = capture {
            self.fields
                .entry(name.to_string())
                .or_default()
                .push(Value::Token(tok.clone()));
        }
        self.tokens.push(tok);
    }

    fn add_child(&mut self, child: Node, capture: Option<&str>) {
        if let Some(name) = capture {
            self.fields
                .entry(name.to_string())
                .or_default()
                .push(Value::Node(child.clone()));
        }
        self.children.push(child);
    }
}

fn finalize_node_span(node: &mut Node, source: &str, start_byte: usize) {
    let mut span: Option<Span> = None;
    for t in &node.tokens {
        span = Some(match span {
            None => t.span.clone(),
            Some(s) => s.merge(&t.span),
        });
    }
    for c in &node.children {
        span = Some(match span {
            None => c.span.clone(),
            Some(s) => s.merge(&c.span),
        });
    }
    node.span = span.unwrap_or_else(|| Span::point(source.to_string(), start_byte));
}

fn token_matches_predicates(tok: &Token, kinds: &[&str], literals: &[&str]) -> bool {
    kinds.iter().any(|k| tok.kind == *k) || literals.iter().any(|l| tok.text == *l)
}

`)
}

func (e *parserEmitter) emitRule(idx int, rule *codegenir.Rule) error {
	switch rule.Symbol.Kind {
	case codegenir.SymbolNode, codegenir.SymbolRoot:
		if rule.Symbol.ReachesAnyof {
			return e.emitAnyofReachingRule(idx, rule)
		}
		return e.emitNodeRule(idx, rule)
	case codegenir.SymbolAnyof:
		return e.emitAnyofRule(idx, rule)
	case codegenir.SymbolExpr:
		return e.emitExprRule(idx, rule)
	default:
		return &f.Diagnostic{
			Line:    rule.Symbol.Line,
			Span:    rule.Symbol.Span,
			Message: fmt.Sprintf("rustgen: unsupported rule kind %q", rule.Symbol.Kind),
		}
	}
}

func (e *parserEmitter) emitNodeRule(idx int, rule *codegenir.Rule) error {
	fmt.Fprintf(e.buf, "fn parse_rule_%d<R: TokenReader>(p: &mut Parser<R>) -> Result<Node, ParseError> {\n", idx)
	fmt.Fprintf(e.buf, "    p.enter_rule(|p| {\n")
	fmt.Fprintf(e.buf, "        let __start = p.mark().byte;\n")
	fmt.Fprintf(e.buf, "        let mut __node = Node::new(%s, Span::point(p.source().to_string(), __start));\n", rustStringLiteral(rule.Symbol.FlatName))
	fmt.Fprintf(e.buf, "        let mut __delta = NodeDelta::new();\n")
	if err := e.emitExpr(rule.Body, "__delta", "", 2); err != nil {
		return err
	}
	fmt.Fprintf(e.buf, "        __delta.merge_into(&mut __node);\n")
	fmt.Fprintf(e.buf, "        finalize_node_span(&mut __node, p.source(), __start);\n")
	fmt.Fprintf(e.buf, "        Ok(__node)\n")
	fmt.Fprintf(e.buf, "    })\n")
	fmt.Fprintf(e.buf, "}\n\n")
	return nil
}

func (e *parserEmitter) emitAnyofRule(idx int, rule *codegenir.Rule) error {
	fmt.Fprintf(e.buf, "fn parse_rule_%d_anyof<R: TokenReader>(p: &mut Parser<R>) -> Result<Vec<Reading<Node>>, ParseError> {\n", idx)
	fmt.Fprintf(e.buf, "    p.enter_rule(|p| {\n")
	fmt.Fprintf(e.buf, "        let __saved = p.save();\n")
	fmt.Fprintf(e.buf, "        let mut __all: Vec<Reading<Node>> = Vec::new();\n")
	fmt.Fprintf(e.buf, "        let mut __last_err: Option<ParseError> = None;\n")

	for _, alt := range rule.Anyof.Alternatives {
		fmt.Fprintf(e.buf, "        {\n")
		fmt.Fprintf(e.buf, "            p.step()?;\n")
		fmt.Fprintf(e.buf, "            p.restore(__saved);\n")
		fmt.Fprintf(e.buf, "            let __res: Result<Vec<Reading<Node>>, ParseError> = (|p: &mut Parser<R>| {\n")
		fmt.Fprintf(e.buf, "                let __start = p.mark().byte;\n")
		fmt.Fprintf(e.buf, "                let mut __readings = vec![Reading { value: Node::new(%s, Span::point(p.source().to_string(), __start)), end: p.save() }];\n", rustStringLiteral(rule.Symbol.FlatName))
		if err := e.emitAnyofExpr(alt, "__readings", "", 4); err != nil {
			return err
		}
		fmt.Fprintf(e.buf, "                for __r in &mut __readings {\n")
		fmt.Fprintf(e.buf, "                    finalize_node_span(&mut __r.value, p.source(), __start);\n")
		fmt.Fprintf(e.buf, "                }\n")
		fmt.Fprintf(e.buf, "                Ok(__readings)\n")
		fmt.Fprintf(e.buf, "            })(p);\n")
		fmt.Fprintf(e.buf, "            match __res {\n")
		fmt.Fprintf(e.buf, "                Ok(__rs) => __all.extend(__rs),\n")
		fmt.Fprintf(e.buf, "                Err(ParseError::Limit(e)) => return Err(ParseError::Limit(e)),\n")
		fmt.Fprintf(e.buf, "                Err(ParseError::Diagnostic(d)) if d.stage == DiagnosticStage::Lex => return Err(ParseError::Diagnostic(d)),\n")
		fmt.Fprintf(e.buf, "                Err(e) => __last_err = Some(e),\n")
		fmt.Fprintf(e.buf, "            }\n")
		fmt.Fprintf(e.buf, "        }\n")
	}

	fmt.Fprintf(e.buf, "        if !__all.is_empty() {\n")
	fmt.Fprintf(e.buf, "            return Ok(pack_anyof_readings(__all));\n")
	fmt.Fprintf(e.buf, "        }\n")
	fmt.Fprintf(e.buf, "        p.restore(__saved);\n")
	fmt.Fprintf(e.buf, "        if let Some(__diag) = p.farthest_diagnostic() {\n")
	fmt.Fprintf(e.buf, "            return Err(ParseError::Diagnostic(__diag));\n")
	fmt.Fprintf(e.buf, "        }\n")
	fmt.Fprintf(e.buf, "        Err(__last_err.unwrap_or_else(|| ParseError::Diagnostic(Diagnostic::parse(\n")
	fmt.Fprintf(e.buf, "            Span::point(p.source().to_string(), __saved.mark.byte),\n")
	fmt.Fprintf(e.buf, "            Vec::new(),\n")
	fmt.Fprintf(e.buf, "            None,\n")
	fmt.Fprintf(e.buf, "            \"no anyof alternative matched\",\n")
	fmt.Fprintf(e.buf, "        ))))\n")
	fmt.Fprintf(e.buf, "    })\n")
	fmt.Fprintf(e.buf, "}\n\n")
	return nil
}

func (e *parserEmitter) emitAnyofReachingRule(idx int, rule *codegenir.Rule) error {
	fmt.Fprintf(e.buf, "fn parse_rule_%d_anyof<R: TokenReader>(p: &mut Parser<R>) -> Result<Vec<Reading<Node>>, ParseError> {\n", idx)
	fmt.Fprintf(e.buf, "    p.enter_rule(|p| {\n")
	fmt.Fprintf(e.buf, "        let __start = p.mark().byte;\n")
	fmt.Fprintf(e.buf, "        let mut __readings = vec![Reading { value: Node::new(%s, Span::point(p.source().to_string(), __start)), end: p.save() }];\n", rustStringLiteral(rule.Symbol.FlatName))
	if err := e.emitAnyofExpr(rule.Body, "__readings", "", 2); err != nil {
		return err
	}
	fmt.Fprintf(e.buf, "        for __r in &mut __readings {\n")
	fmt.Fprintf(e.buf, "            finalize_node_span(&mut __r.value, p.source(), __start);\n")
	fmt.Fprintf(e.buf, "        }\n")
	fmt.Fprintf(e.buf, "        Ok(pack_anyof_readings(__readings))\n")
	fmt.Fprintf(e.buf, "    })\n")
	fmt.Fprintf(e.buf, "}\n\n")
	return nil
}

func (e *parserEmitter) emitAnyofExpr(expr *codegenir.Expr, readingsVar, captureName string, indent int) error {
	pad := strings.Repeat("    ", indent)
	switch expr.Kind {
	case codegenir.ExprSequence:
		for _, child := range expr.Children {
			if err := e.emitAnyofExpr(child, readingsVar, captureName, indent); err != nil {
				return err
			}
		}
		return nil
	case codegenir.ExprCapture:
		return e.emitAnyofExpr(expr.Children[0], readingsVar, expr.CaptureName, indent)
	case codegenir.ExprOptional:
		nextVar := e.nextTemp("opt_next")
		fmt.Fprintf(e.buf, "%slet mut %s: Vec<Reading<Node>> = Vec::new();\n", pad, nextVar)
		fmt.Fprintf(e.buf, "%sfor __r in %s {\n", pad, readingsVar)
		fmt.Fprintf(e.buf, "%s    let __empty = __r.clone();\n", pad)
		fmt.Fprintf(e.buf, "%s    let mut __branch = vec![__r];\n", pad)
		fmt.Fprintf(e.buf, "%s    let __opt_res: Result<Vec<Reading<Node>>, ParseError> = (|p: &mut Parser<R>| {\n", pad)
		if err := e.emitAnyofExpr(expr.Children[0], "__branch", captureName, indent+2); err != nil {
			return err
		}
		fmt.Fprintf(e.buf, "%s        Ok(__branch)\n", pad)
		fmt.Fprintf(e.buf, "%s    })(p);\n", pad)
		fmt.Fprintf(e.buf, "%s    match __opt_res {\n", pad)
		fmt.Fprintf(e.buf, "%s        Ok(__rs) => {\n", pad)
		fmt.Fprintf(e.buf, "%s            %s.extend(__rs);\n", pad, nextVar)
		fmt.Fprintf(e.buf, "%s            %s.push(__empty);\n", pad, nextVar)
		fmt.Fprintf(e.buf, "%s        }\n", pad)
		fmt.Fprintf(e.buf, "%s        Err(ParseError::Limit(e)) => return Err(ParseError::Limit(e)),\n", pad)
		fmt.Fprintf(e.buf, "%s        Err(ParseError::Diagnostic(d)) if d.stage == DiagnosticStage::Lex => return Err(ParseError::Diagnostic(d)),\n", pad)
		fmt.Fprintf(e.buf, "%s        Err(_) => %s.push(__empty),\n", pad, nextVar)
		fmt.Fprintf(e.buf, "%s    }\n", pad)
		fmt.Fprintf(e.buf, "%s}\n", pad)
		fmt.Fprintf(e.buf, "%s%s = %s;\n", pad, readingsVar, nextVar)
		return nil
	case codegenir.ExprChoice:
		nextVar := e.nextTemp("choice_next")
		errVar := e.nextTemp("choice_err")
		policy := codegenir.ChoiceFirst
		lookahead := 0
		unbounded := false
		if expr.Choice != nil {
			policy = expr.Choice.Policy
			lookahead = expr.Choice.Lookahead
			unbounded = expr.Choice.UnboundedLookahead
		}
		fmt.Fprintf(e.buf, "%slet mut %s: Vec<Reading<Node>> = Vec::new();\n", pad, nextVar)
		fmt.Fprintf(e.buf, "%slet mut %s: Option<ParseError> = None;\n", pad, errVar)
		if policy == codegenir.ChoiceLongest {
			fmt.Fprintf(e.buf, "%sfor __r in %s {\n", pad, readingsVar)
			fmt.Fprintf(e.buf, "%s    let __saved = __r.end;\n", pad)
			fmt.Fprintf(e.buf, "%s    let mut __best: Option<(usize, Vec<Reading<Node>>)> = None;\n", pad)
			for _, arm := range expr.Children {
				fmt.Fprintf(e.buf, "%s    {\n", pad)
				fmt.Fprintf(e.buf, "%s        p.step()?;\n", pad)
				fmt.Fprintf(e.buf, "%s        p.restore(__saved);\n", pad)
				fmt.Fprintf(e.buf, "%s        let mut __arm_rs = vec![__r.clone()];\n", pad)
				fmt.Fprintf(e.buf, "%s        let __arm_res: Result<Vec<Reading<Node>>, ParseError> = (|p: &mut Parser<R>| {\n", pad)
				if err := e.emitAnyofExpr(arm, "__arm_rs", captureName, indent+3); err != nil {
					return err
				}
				fmt.Fprintf(e.buf, "%s            Ok(__arm_rs)\n", pad)
				fmt.Fprintf(e.buf, "%s        })(p);\n", pad)
				fmt.Fprintf(e.buf, "%s        match __arm_res {\n", pad)
				fmt.Fprintf(e.buf, "%s            Ok(__rs) => {\n", pad)
				fmt.Fprintf(e.buf, "%s                let __far = __rs.iter().map(|r| r.end.mark.byte).max().unwrap_or(__saved.mark.byte);\n", pad)
				fmt.Fprintf(e.buf, "%s                let __rs: Vec<Reading<Node>> = __rs.into_iter().filter(|r| r.end.mark.byte == __far).take(1).collect();\n", pad)
				fmt.Fprintf(e.buf, "%s                let __replace = match &__best { None => true, Some((b, _)) => __far > *b };\n", pad)
				fmt.Fprintf(e.buf, "%s                if __replace { __best = Some((__far, __rs)); }\n", pad)
				fmt.Fprintf(e.buf, "%s            }\n", pad)
				fmt.Fprintf(e.buf, "%s            Err(ParseError::Limit(e)) => return Err(ParseError::Limit(e)),\n", pad)
				fmt.Fprintf(e.buf, "%s            Err(ParseError::Diagnostic(d)) if d.stage == DiagnosticStage::Lex => return Err(ParseError::Diagnostic(d)),\n", pad)
				fmt.Fprintf(e.buf, "%s            Err(e) => %s = Some(e),\n", pad, errVar)
				fmt.Fprintf(e.buf, "%s        }\n", pad)
				fmt.Fprintf(e.buf, "%s    }\n", pad)
			}
			fmt.Fprintf(e.buf, "%s    if let Some((_, __rs)) = __best {\n", pad)
			fmt.Fprintf(e.buf, "%s        %s.extend(__rs);\n", pad, nextVar)
			fmt.Fprintf(e.buf, "%s    }\n", pad)
			fmt.Fprintf(e.buf, "%s}\n", pad)
		} else {
			hasExplicit := e.currentRule != nil && e.explicitRules[e.currentRule.Symbol.ID]
			if hasExplicit {
				fmt.Fprintf(e.buf, "%slet __budget: usize = if %t { usize::MAX } else if %d == 0 { 1 } else { %d };\n", pad, unbounded, lookahead, lookahead)
			} else {
				fmt.Fprintf(e.buf, "%slet __lim = p.limits();\n", pad)
				fmt.Fprintf(e.buf, "%slet __budget: usize = if __lim.unbounded_lookahead { usize::MAX } else if __lim.lookahead == 0 { 1 } else { __lim.lookahead };\n", pad)
			}
			fmt.Fprintf(e.buf, "%sfor __r in %s {\n", pad, readingsVar)
			fmt.Fprintf(e.buf, "%s    let __saved = __r.end;\n", pad)
			fmt.Fprintf(e.buf, "%s    let mut __arm_matched = false;\n", pad)
			for _, arm := range expr.Children {
				fmt.Fprintf(e.buf, "%s    if !__arm_matched {\n", pad)
				fmt.Fprintf(e.buf, "%s        p.step()?;\n", pad)
				fmt.Fprintf(e.buf, "%s        p.restore(__saved);\n", pad)
				fmt.Fprintf(e.buf, "%s        let mut __arm_rs = vec![__r.clone()];\n", pad)
				fmt.Fprintf(e.buf, "%s        let __arm_res: Result<Vec<Reading<Node>>, ParseError> = (|p: &mut Parser<R>| {\n", pad)
				if err := e.emitAnyofExpr(arm, "__arm_rs", captureName, indent+3); err != nil {
					return err
				}
				fmt.Fprintf(e.buf, "%s            Ok(__arm_rs)\n", pad)
				fmt.Fprintf(e.buf, "%s        })(p);\n", pad)
				fmt.Fprintf(e.buf, "%s        match __arm_res {\n", pad)
				fmt.Fprintf(e.buf, "%s            Ok(__rs) => {\n", pad)
				fmt.Fprintf(e.buf, "%s                %s.extend(__rs);\n", pad, nextVar)
				fmt.Fprintf(e.buf, "%s                __arm_matched = true;\n", pad)
				fmt.Fprintf(e.buf, "%s            }\n", pad)
				fmt.Fprintf(e.buf, "%s            Err(ParseError::Limit(e)) => return Err(ParseError::Limit(e)),\n", pad)
				fmt.Fprintf(e.buf, "%s            Err(ParseError::Diagnostic(d)) if d.stage == DiagnosticStage::Lex => return Err(ParseError::Diagnostic(d)),\n", pad)
				fmt.Fprintf(e.buf, "%s            Err(ParseError::Diagnostic(d)) => {\n", pad)
				fmt.Fprintf(e.buf, "%s                let __consumed = p.save().accepted_tokens.saturating_sub(__saved.accepted_tokens);\n", pad)
				fmt.Fprintf(e.buf, "%s                %s = Some(ParseError::Diagnostic(d));\n", pad, errVar)
				fmt.Fprintf(e.buf, "%s                if __consumed >= __budget {\n", pad)
				fmt.Fprintf(e.buf, "%s                    __arm_matched = true;\n", pad)
				fmt.Fprintf(e.buf, "%s                }\n", pad)
				fmt.Fprintf(e.buf, "%s            }\n", pad)
				fmt.Fprintf(e.buf, "%s        }\n", pad)
				fmt.Fprintf(e.buf, "%s    }\n", pad)
			}
			fmt.Fprintf(e.buf, "%s    if !__arm_matched {\n", pad)
			fmt.Fprintf(e.buf, "%s        p.restore(__saved);\n", pad)
			fmt.Fprintf(e.buf, "%s    }\n", pad)
			fmt.Fprintf(e.buf, "%s}\n", pad)
		}
		fmt.Fprintf(e.buf, "%sif %s.is_empty() {\n", pad, nextVar)
		fmt.Fprintf(e.buf, "%s    return Err(%s.unwrap_or_else(|| ParseError::Diagnostic(Diagnostic::parse(Span::point(p.source().to_string(), p.mark().byte), Vec::new(), None, \"no reading survived\"))));\n", pad, errVar)
		fmt.Fprintf(e.buf, "%s}\n", pad)
		fmt.Fprintf(e.buf, "%s%s = %s;\n", pad, readingsVar, nextVar)
		return nil
	case codegenir.ExprZeroOrMore:
		accVar := e.nextTemp("rep_acc")
		frontVar := e.nextTemp("rep_front")
		fmt.Fprintf(e.buf, "%slet mut %s: Vec<Reading<Node>> = %s.clone();\n", pad, accVar, readingsVar)
		fmt.Fprintf(e.buf, "%slet mut %s: Vec<Reading<Node>> = %s;\n", pad, frontVar, readingsVar)
		fmt.Fprintf(e.buf, "%swhile !%s.is_empty() {\n", pad, frontVar)
		fmt.Fprintf(e.buf, "%s    p.step()?;\n", pad)
		fmt.Fprintf(e.buf, "%s    let mut __next_front: Vec<Reading<Node>> = Vec::new();\n", pad)
		fmt.Fprintf(e.buf, "%s    for __r in %s {\n", pad, frontVar)
		fmt.Fprintf(e.buf, "%s        let __start_mark = __r.end.mark;\n", pad)
		fmt.Fprintf(e.buf, "%s        let mut __step_rs = vec![__r];\n", pad)
		fmt.Fprintf(e.buf, "%s        let __step_res: Result<Vec<Reading<Node>>, ParseError> = (|p: &mut Parser<R>| {\n", pad)
		if err := e.emitAnyofExpr(expr.Children[0], "__step_rs", captureName, indent+3); err != nil {
			return err
		}
		fmt.Fprintf(e.buf, "%s            Ok(__step_rs)\n", pad)
		fmt.Fprintf(e.buf, "%s        })(p);\n", pad)
		fmt.Fprintf(e.buf, "%s        match __step_res {\n", pad)
		fmt.Fprintf(e.buf, "%s            Ok(__rs) => {\n", pad)
		fmt.Fprintf(e.buf, "%s                for __nr in __rs {\n", pad)
		fmt.Fprintf(e.buf, "%s                    if __nr.end.mark != __start_mark {\n", pad)
		fmt.Fprintf(e.buf, "%s                        %s.push(__nr.clone());\n", pad, accVar)
		fmt.Fprintf(e.buf, "%s                        __next_front.push(__nr);\n", pad)
		fmt.Fprintf(e.buf, "%s                    }\n", pad)
		fmt.Fprintf(e.buf, "%s                }\n", pad)
		fmt.Fprintf(e.buf, "%s            }\n", pad)
		fmt.Fprintf(e.buf, "%s            Err(ParseError::Limit(e)) => return Err(ParseError::Limit(e)),\n", pad)
		fmt.Fprintf(e.buf, "%s            Err(ParseError::Diagnostic(d)) if d.stage == DiagnosticStage::Lex => return Err(ParseError::Diagnostic(d)),\n", pad)
		fmt.Fprintf(e.buf, "%s            Err(_) => {}\n", pad)
		fmt.Fprintf(e.buf, "%s        }\n", pad)
		fmt.Fprintf(e.buf, "%s    }\n", pad)
		fmt.Fprintf(e.buf, "%s    %s = __next_front;\n", pad, frontVar)
		fmt.Fprintf(e.buf, "%s}\n", pad)
		fmt.Fprintf(e.buf, "%s%s = %s;\n", pad, readingsVar, accVar)
		return nil
	case codegenir.ExprOneOrMore:
		if err := e.emitAnyofExpr(expr.Children[0], readingsVar, captureName, indent); err != nil {
			return err
		}
		zeroOrMore := &codegenir.Expr{
			Kind:     codegenir.ExprZeroOrMore,
			Span:     expr.Span,
			Children: expr.Children,
		}
		return e.emitAnyofExpr(zeroOrMore, readingsVar, captureName, indent)
	case codegenir.ExprExact:
		for i := 0; i < expr.Count; i++ {
			if err := e.emitAnyofExpr(expr.Children[0], readingsVar, captureName, indent); err != nil {
				return err
			}
		}
		return nil
	case codegenir.ExprRef:
		if expr.Ref.Kind.IsParserRule() {
			targetIdx, ok := e.ruleIndex[expr.Ref.Identity]
			if !ok {
				return fmt.Errorf("rustgen: unknown rule ref %s", expr.Ref.FlatName)
			}
			targetRule := &e.mod.Rules[targetIdx]
			if targetRule.Symbol.ReachesAnyof || targetRule.Symbol.Kind == codegenir.SymbolAnyof {
				nextVar := e.nextTemp("next")
				errVar := e.nextTemp("err")
				fmt.Fprintf(e.buf, "%slet mut %s: Vec<Reading<Node>> = Vec::new();\n", pad, nextVar)
				fmt.Fprintf(e.buf, "%slet mut %s: Option<ParseError> = None;\n", pad, errVar)
				fmt.Fprintf(e.buf, "%sfor __r in %s {\n", pad, readingsVar)
				fmt.Fprintf(e.buf, "%s    p.restore(__r.end);\n", pad)
				fmt.Fprintf(e.buf, "%s    match parse_rule_%d_anyof(p) {\n", pad, targetIdx)
				fmt.Fprintf(e.buf, "%s        Ok(__sub) => {\n", pad)
				fmt.Fprintf(e.buf, "%s            for __sr in __sub {\n", pad)
				fmt.Fprintf(e.buf, "%s                let mut __n = __r.value.clone();\n", pad)
				if captureName != "" {
					fmt.Fprintf(e.buf, "%s                __n.add_field_node(%s, __sr.value.clone());\n", pad, rustStringLiteral(captureName))
				}
				fmt.Fprintf(e.buf, "%s                __n.add_child(__sr.value);\n", pad)
				fmt.Fprintf(e.buf, "%s                %s.push(Reading { value: __n, end: __sr.end });\n", pad, nextVar)
				fmt.Fprintf(e.buf, "%s            }\n", pad)
				fmt.Fprintf(e.buf, "%s        }\n", pad)
				fmt.Fprintf(e.buf, "%s        Err(ParseError::Limit(e)) => return Err(ParseError::Limit(e)),\n", pad)
				fmt.Fprintf(e.buf, "%s        Err(ParseError::Diagnostic(d)) if d.stage == DiagnosticStage::Lex => return Err(ParseError::Diagnostic(d)),\n", pad)
				fmt.Fprintf(e.buf, "%s        Err(e) => %s = Some(e),\n", pad, errVar)
				fmt.Fprintf(e.buf, "%s    }\n", pad)
				fmt.Fprintf(e.buf, "%s}\n", pad)
				fmt.Fprintf(e.buf, "%sif %s.is_empty() {\n", pad, nextVar)
				fmt.Fprintf(e.buf, "%s    return Err(%s.unwrap_or_else(|| ParseError::Diagnostic(Diagnostic::parse(Span::point(p.source().to_string(), p.mark().byte), Vec::new(), None, \"no reading survived\"))));\n", pad, errVar)
				fmt.Fprintf(e.buf, "%s}\n", pad)
				fmt.Fprintf(e.buf, "%s%s = %s;\n", pad, readingsVar, nextVar)
				return nil
			}
		}
		// Non-anyof-reaching ref: apply to each reading.
		return e.emitAnyofStepViaDelta(expr, readingsVar, captureName, indent)
	default:
		return e.emitAnyofStepViaDelta(expr, readingsVar, captureName, indent)
	}
}

func (e *parserEmitter) emitAnyofStepViaDelta(expr *codegenir.Expr, readingsVar, captureName string, indent int) error {
	pad := strings.Repeat("    ", indent)
	nextVar := e.nextTemp("next")
	errVar := e.nextTemp("err")
	fmt.Fprintf(e.buf, "%slet mut %s: Vec<Reading<Node>> = Vec::new();\n", pad, nextVar)
	fmt.Fprintf(e.buf, "%slet mut %s: Option<ParseError> = None;\n", pad, errVar)
	fmt.Fprintf(e.buf, "%sfor mut __r in %s {\n", pad, readingsVar)
	fmt.Fprintf(e.buf, "%s    p.restore(__r.end);\n", pad)
	fmt.Fprintf(e.buf, "%s    let __step: Result<NodeDelta, ParseError> = (|p: &mut Parser<R>| {\n", pad)
	fmt.Fprintf(e.buf, "%s        let mut __d = NodeDelta::new();\n", pad)
	if err := e.emitExpr(expr, "__d", captureName, indent+2); err != nil {
		return err
	}
	fmt.Fprintf(e.buf, "%s        Ok(__d)\n", pad)
	fmt.Fprintf(e.buf, "%s    })(p);\n", pad)
	fmt.Fprintf(e.buf, "%s    match __step {\n", pad)
	fmt.Fprintf(e.buf, "%s        Ok(__d) => {\n", pad)
	fmt.Fprintf(e.buf, "%s            __d.merge_into(&mut __r.value);\n", pad)
	fmt.Fprintf(e.buf, "%s            %s.push(Reading { value: __r.value, end: p.save() });\n", pad, nextVar)
	fmt.Fprintf(e.buf, "%s        }\n", pad)
	fmt.Fprintf(e.buf, "%s        Err(ParseError::Limit(e)) => return Err(ParseError::Limit(e)),\n", pad)
	fmt.Fprintf(e.buf, "%s        Err(ParseError::Diagnostic(d)) if d.stage == DiagnosticStage::Lex => return Err(ParseError::Diagnostic(d)),\n", pad)
	fmt.Fprintf(e.buf, "%s        Err(e) => %s = Some(e),\n", pad, errVar)
	fmt.Fprintf(e.buf, "%s    }\n", pad)
	fmt.Fprintf(e.buf, "%s}\n", pad)
	fmt.Fprintf(e.buf, "%sif %s.is_empty() {\n", pad, nextVar)
	fmt.Fprintf(e.buf, "%s    return Err(%s.unwrap_or_else(|| ParseError::Diagnostic(Diagnostic::parse(Span::point(p.source().to_string(), p.mark().byte), Vec::new(), None, \"no reading survived\"))));\n", pad, errVar)
	fmt.Fprintf(e.buf, "%s}\n", pad)
	fmt.Fprintf(e.buf, "%s%s = %s;\n", pad, readingsVar, nextVar)
	return nil
}

func (e *parserEmitter) emitExprRule(idx int, rule *codegenir.Rule) error {
	er := rule.Expr
	fmt.Fprintf(e.buf, "fn parse_rule_%d<R: TokenReader>(p: &mut Parser<R>) -> Result<Node, ParseError> {\n", idx)
	fmt.Fprintf(e.buf, "    parse_expr_%d_prec(p, 0)\n", idx)
	fmt.Fprintf(e.buf, "}\n\n")

	fmt.Fprintf(e.buf, "fn parse_expr_%d_prec<R: TokenReader>(p: &mut Parser<R>, __min_power: i128) -> Result<Node, ParseError> {\n", idx)
	fmt.Fprintf(e.buf, "    p.enter_rule(|p| {\n")
	fmt.Fprintf(e.buf, "        let mut __lhs: Node = {\n")

	// Prefix operators
	hasPrefix := false
	for _, op := range er.Operators {
		if op.Form == codegenir.OpPrefix {
			hasPrefix = true
			break
		}
	}
	if hasPrefix {
		fmt.Fprintf(e.buf, "            let __peek_tok = match p.peek()?.status {\n")
		fmt.Fprintf(e.buf, "                ReadStatus::TokenReady(t) => Some(t),\n")
		fmt.Fprintf(e.buf, "                ReadStatus::EndOfInput => None,\n")
		fmt.Fprintf(e.buf, "            };\n")
		first := true
		for _, op := range er.Operators {
			if op.Form != codegenir.OpPrefix {
				continue
			}
			kw := "if"
			if !first {
				kw = "} else if"
			}
			first = false
			fmt.Fprintf(e.buf, "            %s __peek_tok.as_ref().map(|t| %s).unwrap_or(false) {\n", kw, predicateMatchExpr("t", op.Match))
			fmt.Fprintf(e.buf, "                let __op_tok = %s?;\n", predicateExpectExpr("p", op.Match))
			fmt.Fprintf(e.buf, "                let __rhs = parse_expr_%d_prec(p, %d)?;\n", idx, op.Power)
			fmt.Fprintf(e.buf, "                let __span = __op_tok.span.merge(&__rhs.span);\n")
			fmt.Fprintf(e.buf, "                let mut __node = Node::new(%s, __span);\n", rustStringLiteral(op.OpKind))
			fmt.Fprintf(e.buf, "                __node.add_token(__op_tok);\n")
			fmt.Fprintf(e.buf, "                __node.add_child(__rhs);\n")
			fmt.Fprintf(e.buf, "                __node\n")
		}
		fmt.Fprintf(e.buf, "            } else {\n")
		if err := e.emitExprAtom(er.Atom, rule.Symbol.FlatName, 4); err != nil {
			return err
		}
		fmt.Fprintf(e.buf, "            }\n")
	} else {
		if err := e.emitExprAtom(er.Atom, rule.Symbol.FlatName, 3); err != nil {
			return err
		}
	}
	fmt.Fprintf(e.buf, "        };\n\n")

	// Postfix and infix climbing loop
	fmt.Fprintf(e.buf, "        let mut __barred_power: Option<i128> = None;\n")
	fmt.Fprintf(e.buf, "        loop {\n")
	fmt.Fprintf(e.buf, "            let __peek_tok = match p.peek()?.status {\n")
	fmt.Fprintf(e.buf, "                ReadStatus::TokenReady(t) => t,\n")
	fmt.Fprintf(e.buf, "                ReadStatus::EndOfInput => break,\n")
	fmt.Fprintf(e.buf, "            };\n")

	hasLoopOp := false
	for _, op := range er.Operators {
		if op.Form == codegenir.OpPostfix || op.Form == codegenir.OpInfix {
			hasLoopOp = true
			break
		}
	}
	if hasLoopOp {
		first := true
		for _, op := range er.Operators {
			if op.Form == codegenir.OpPrefix {
				continue
			}
			kw := "if"
			if !first {
				kw = "} else if"
			}
			first = false
			fmt.Fprintf(e.buf, "            %s %di128 >= __min_power && %s {\n", kw, int64(op.Power), predicateMatchExpr("&__peek_tok", op.Match))
			switch op.Form {
			case codegenir.OpPostfix:
				fmt.Fprintf(e.buf, "                let __op_tok = %s?;\n", predicateExpectExpr("p", op.Match))
				fmt.Fprintf(e.buf, "                let mut __node = Node::new(%s, __lhs.span.merge(&__op_tok.span));\n", rustStringLiteral(op.OpKind))
				fmt.Fprintf(e.buf, "                __node.add_child(__lhs);\n")
				fmt.Fprintf(e.buf, "                __node.add_token(__op_tok);\n")
				if op.Tail != nil {
					fmt.Fprintf(e.buf, "                let mut __tail_delta = NodeDelta::new();\n")
					if err := e.emitExpr(op.Tail, "__tail_delta", "", 4); err != nil {
						return err
					}
					fmt.Fprintf(e.buf, "                __tail_delta.merge_into(&mut __node);\n")
					fmt.Fprintf(e.buf, "                let __start = __node.span.start;\n")
					fmt.Fprintf(e.buf, "                finalize_node_span(&mut __node, p.source(), __start);\n")
				}
				fmt.Fprintf(e.buf, "                __lhs = __node;\n")
			case codegenir.OpInfix:
				nextPowerExpr := fmt.Sprintf("%di128 + 1i128", int64(op.Power))
				if op.Assoc == codegenir.AssocRight {
					nextPowerExpr = fmt.Sprintf("%di128", int64(op.Power))
				}
				fmt.Fprintf(e.buf, "                if __barred_power == Some(%di128) {\n", int64(op.Power))
				fmt.Fprintf(e.buf, "                    return Err(ParseError::Diagnostic(Diagnostic::parse(\n")
				fmt.Fprintf(e.buf, "                        __peek_tok.span.clone(),\n")
				fmt.Fprintf(e.buf, "                        Vec::new(),\n")
				fmt.Fprintf(e.buf, "                        Some(__peek_tok.clone()),\n")
				fmt.Fprintf(e.buf, "                        format!(\"non-associative operator {:?} cannot be chained\", __peek_tok.text),\n")
				fmt.Fprintf(e.buf, "                    )));\n")
				fmt.Fprintf(e.buf, "                }\n")
				fmt.Fprintf(e.buf, "                let __op_tok = %s?;\n", predicateExpectExpr("p", op.Match))
				fmt.Fprintf(e.buf, "                let __rhs = parse_expr_%d_prec(p, %s)?;\n", idx, nextPowerExpr)
				fmt.Fprintf(e.buf, "                let __span = __lhs.span.merge(&__rhs.span);\n")
				fmt.Fprintf(e.buf, "                let mut __node = Node::new(%s, __span);\n", rustStringLiteral(op.OpKind))
				fmt.Fprintf(e.buf, "                __node.add_child(__lhs);\n")
				fmt.Fprintf(e.buf, "                __node.add_token(__op_tok);\n")
				fmt.Fprintf(e.buf, "                __node.add_child(__rhs);\n")
				fmt.Fprintf(e.buf, "                __lhs = __node;\n")
				if op.Assoc == codegenir.AssocNonAssoc {
					fmt.Fprintf(e.buf, "                __barred_power = Some(%di128);\n", int64(op.Power))
				} else {
					fmt.Fprintf(e.buf, "                __barred_power = None;\n")
				}
			}
		}
		fmt.Fprintf(e.buf, "            } else {\n")
		fmt.Fprintf(e.buf, "                break;\n")
		fmt.Fprintf(e.buf, "            }\n")
	} else {
		fmt.Fprintf(e.buf, "            let _ = (&__peek_tok, __barred_power);\n")
		fmt.Fprintf(e.buf, "            break;\n")
	}

	fmt.Fprintf(e.buf, "        }\n")
	fmt.Fprintf(e.buf, "        Ok(__lhs)\n")
	fmt.Fprintf(e.buf, "    })\n")
	fmt.Fprintf(e.buf, "}\n\n")
	return nil
}

func (e *parserEmitter) emitExprAtom(atom *codegenir.Expr, fallbackKind string, indent int) error {
	pad := strings.Repeat("    ", indent)
	if atom.Kind == codegenir.ExprRef && atom.Ref != nil && atom.Ref.Kind.IsParserRule() {
		targetIdx, ok := e.ruleIndex[atom.Ref.Identity]
		if !ok {
			return fmt.Errorf("rustgen: unknown atom rule ref %s", atom.Ref.FlatName)
		}
		fmt.Fprintf(e.buf, "%sparse_rule_%d(p)?\n", pad, targetIdx)
		return nil
	}
	fmt.Fprintf(e.buf, "%slet __atom_start = p.mark().byte;\n", pad)
	fmt.Fprintf(e.buf, "%slet mut __atom_node = Node::new(%s, Span::point(p.source().to_string(), __atom_start));\n", pad, rustStringLiteral(fallbackKind))
	fmt.Fprintf(e.buf, "%slet mut __atom_delta = NodeDelta::new();\n", pad)
	if err := e.emitExpr(atom, "__atom_delta", "", indent); err != nil {
		return err
	}
	fmt.Fprintf(e.buf, "%s__atom_delta.merge_into(&mut __atom_node);\n", pad)
	fmt.Fprintf(e.buf, "%sfinalize_node_span(&mut __atom_node, p.source(), __atom_start);\n", pad)
	fmt.Fprintf(e.buf, "%s__atom_node\n", pad)
	return nil
}

func predicateMatchExpr(tokVar string, pred codegenir.TokenPredicate) string {
	switch pred.Kind {
	case codegenir.PredicateTokenRef:
		return fmt.Sprintf("%s.kind == %s", tokVar, rustStringLiteral(pred.Ref.FlatName))
	case codegenir.PredicateLiteral:
		return fmt.Sprintf("%s.text == %s", tokVar, rustStringLiteral(pred.Literal))
	default:
		return "false"
	}
}

func predicateExpectExpr(pVar string, pred codegenir.TokenPredicate) string {
	switch pred.Kind {
	case codegenir.PredicateTokenRef:
		return fmt.Sprintf("%s.expect_kind(%s)", pVar, rustStringLiteral(pred.Ref.FlatName))
	case codegenir.PredicateLiteral:
		return fmt.Sprintf("%s.expect_literal(%s)", pVar, rustStringLiteral(pred.Literal))
	default:
		return fmt.Sprintf("%s.expect_kind(\"\")", pVar)
	}
}

func (e *parserEmitter) emitExpr(expr *codegenir.Expr, deltaVar, captureName string, indent int) error {
	pad := strings.Repeat("    ", indent)
	capArg := "None"
	if captureName != "" {
		capArg = fmt.Sprintf("Some(%s)", rustStringLiteral(captureName))
	}

	switch expr.Kind {
	case codegenir.ExprRef:
		if expr.Ref == nil {
			return fmt.Errorf("rustgen: nil ref in expression")
		}
		if expr.Ref.Kind == codegenir.SymbolToken {
			fmt.Fprintf(e.buf, "%slet __tok = p.expect_kind(%s)?;\n", pad, rustStringLiteral(expr.Ref.FlatName))
			fmt.Fprintf(e.buf, "%s%s.add_token(__tok, %s);\n", pad, deltaVar, capArg)
			return nil
		}
		if expr.Ref.Kind.IsParserRule() {
			targetIdx, ok := e.ruleIndex[expr.Ref.Identity]
			if !ok {
				return fmt.Errorf("rustgen: unknown rule ref %s", expr.Ref.FlatName)
			}
			targetRule := &e.mod.Rules[targetIdx]
			if targetRule.Symbol.ReachesAnyof || targetRule.Symbol.Kind == codegenir.SymbolAnyof {
				return &f.Diagnostic{
					Span:    expr.Span,
					Message: fmt.Sprintf("rustgen: unsupported anyof-reaching reference %q in non-anyof context", expr.Ref.FlatName),
				}
			}
			fmt.Fprintf(e.buf, "%slet __child = parse_rule_%d(p)?;\n", pad, targetIdx)
			fmt.Fprintf(e.buf, "%s%s.add_child(__child, %s);\n", pad, deltaVar, capArg)
			return nil
		}
		return fmt.Errorf("rustgen: unsupported ref kind %q for %s", expr.Ref.Kind, expr.Ref.FlatName)

	case codegenir.ExprLiteral:
		fmt.Fprintf(e.buf, "%slet __tok = p.expect_literal(%s)?;\n", pad, rustStringLiteral(expr.Literal))
		fmt.Fprintf(e.buf, "%s%s.add_token(__tok, %s);\n", pad, deltaVar, capArg)
		return nil

	case codegenir.ExprSequence:
		for _, child := range expr.Children {
			if err := e.emitExpr(child, deltaVar, captureName, indent); err != nil {
				return err
			}
		}
		return nil

	case codegenir.ExprCapture:
		return e.emitExpr(expr.Children[0], deltaVar, expr.CaptureName, indent)

	case codegenir.ExprChoice:
		armNames := make([]string, len(expr.Children))
		for i, arm := range expr.Children {
			armName := e.nextTemp("arm")
			armNames[i] = armName
			fmt.Fprintf(e.buf, "%slet mut %s = |p: &mut Parser<R>| -> Result<NodeDelta, ParseError> {\n", pad, armName)
			fmt.Fprintf(e.buf, "%s    let mut __d = NodeDelta::new();\n", pad)
			if err := e.emitExpr(arm, "__d", captureName, indent+1); err != nil {
				return err
			}
			fmt.Fprintf(e.buf, "%s    Ok(__d)\n", pad)
			fmt.Fprintf(e.buf, "%s};\n", pad)
		}
		refs := make([]string, len(armNames))
		for i, name := range armNames {
			refs[i] = "&mut " + name
		}
		policy := codegenir.ChoiceFirst
		lookahead := 0
		unbounded := false
		if expr.Choice != nil {
			policy = expr.Choice.Policy
			lookahead = expr.Choice.Lookahead
			unbounded = expr.Choice.UnboundedLookahead
		}
		switch policy {
		case codegenir.ChoiceLongest:
			fmt.Fprintf(e.buf, "%slet __chosen = p.choice_longest(&mut [%s])?;\n", pad, strings.Join(refs, ", "))
		default:
			hasExplicit := e.currentRule != nil && e.explicitRules[e.currentRule.Symbol.ID]
			if hasExplicit {
				fmt.Fprintf(e.buf, "%slet __chosen = p.choice_first(%d, %t, &mut [%s])?;\n", pad, lookahead, unbounded, strings.Join(refs, ", "))
			} else {
				fmt.Fprintf(e.buf, "%slet __lim = p.limits();\n", pad)
				fmt.Fprintf(e.buf, "%slet __chosen = p.choice_first(__lim.lookahead, __lim.unbounded_lookahead, &mut [%s])?;\n", pad, strings.Join(refs, ", "))
			}
		}
		fmt.Fprintf(e.buf, "%s%s.merge_delta(__chosen);\n", pad, deltaVar)
		return nil

	case codegenir.ExprOptional:
		savedVar := e.nextTemp("opt_saved")
		resVar := e.nextTemp("opt_res")
		fmt.Fprintf(e.buf, "%slet %s = p.save();\n", pad, savedVar)
		fmt.Fprintf(e.buf, "%slet %s: Result<NodeDelta, ParseError> = (|p: &mut Parser<R>| {\n", pad, resVar)
		fmt.Fprintf(e.buf, "%s    let mut __d = NodeDelta::new();\n", pad)
		if err := e.emitExpr(expr.Children[0], "__d", captureName, indent+1); err != nil {
			return err
		}
		fmt.Fprintf(e.buf, "%s    Ok(__d)\n", pad)
		fmt.Fprintf(e.buf, "%s})(p);\n", pad)
		fmt.Fprintf(e.buf, "%smatch %s {\n", pad, resVar)
		fmt.Fprintf(e.buf, "%s    Ok(__d) => %s.merge_delta(__d),\n", pad, deltaVar)
		fmt.Fprintf(e.buf, "%s    Err(ParseError::Limit(e)) => return Err(ParseError::Limit(e)),\n", pad)
		fmt.Fprintf(e.buf, "%s    Err(ParseError::Diagnostic(d)) if d.stage == DiagnosticStage::Lex => return Err(ParseError::Diagnostic(d)),\n", pad)
		fmt.Fprintf(e.buf, "%s    Err(_) => p.restore(%s),\n", pad, savedVar)
		fmt.Fprintf(e.buf, "%s}\n", pad)
		return nil

	case codegenir.ExprZeroOrMore:
		savedVar := e.nextTemp("rep_saved")
		resVar := e.nextTemp("rep_res")
		fmt.Fprintf(e.buf, "%sloop {\n", pad)
		fmt.Fprintf(e.buf, "%s    p.step()?;\n", pad)
		fmt.Fprintf(e.buf, "%s    let %s = p.save();\n", pad, savedVar)
		fmt.Fprintf(e.buf, "%s    let %s: Result<NodeDelta, ParseError> = (|p: &mut Parser<R>| {\n", pad, resVar)
		fmt.Fprintf(e.buf, "%s        let mut __d = NodeDelta::new();\n", pad)
		if err := e.emitExpr(expr.Children[0], "__d", captureName, indent+2); err != nil {
			return err
		}
		fmt.Fprintf(e.buf, "%s        Ok(__d)\n", pad)
		fmt.Fprintf(e.buf, "%s    })(p);\n", pad)
		fmt.Fprintf(e.buf, "%s    match %s {\n", pad, resVar)
		fmt.Fprintf(e.buf, "%s        Ok(__d) => {\n", pad)
		fmt.Fprintf(e.buf, "%s            %s.merge_delta(__d);\n", pad, deltaVar)
		fmt.Fprintf(e.buf, "%s            if p.mark() == %s.mark { break; }\n", pad, savedVar)
		fmt.Fprintf(e.buf, "%s        }\n", pad)
		fmt.Fprintf(e.buf, "%s        Err(ParseError::Limit(e)) => return Err(ParseError::Limit(e)),\n", pad)
		fmt.Fprintf(e.buf, "%s        Err(ParseError::Diagnostic(d)) if d.stage == DiagnosticStage::Lex => return Err(ParseError::Diagnostic(d)),\n", pad)
		fmt.Fprintf(e.buf, "%s        Err(_) => { p.restore(%s); break; }\n", pad, savedVar)
		fmt.Fprintf(e.buf, "%s    }\n", pad)
		fmt.Fprintf(e.buf, "%s}\n", pad)
		return nil

	case codegenir.ExprOneOrMore:
		if err := e.emitExpr(expr.Children[0], deltaVar, captureName, indent); err != nil {
			return err
		}
		zeroOrMore := &codegenir.Expr{
			Kind:     codegenir.ExprZeroOrMore,
			Span:     expr.Span,
			Children: expr.Children,
		}
		return e.emitExpr(zeroOrMore, deltaVar, captureName, indent)

	case codegenir.ExprExact:
		fmt.Fprintf(e.buf, "%sfor _ in 0..%d {\n", pad, expr.Count)
		if err := e.emitExpr(expr.Children[0], deltaVar, captureName, indent+1); err != nil {
			return err
		}
		fmt.Fprintf(e.buf, "%s}\n", pad)
		return nil

	case codegenir.ExprLookaheadPos, codegenir.ExprLookaheadNeg:
		var kinds, literals, descs []string
		for _, pred := range expr.Predicates {
			switch pred.Kind {
			case codegenir.PredicateTokenRef:
				kinds = append(kinds, rustStringLiteral(pred.Ref.FlatName))
				descs = append(descs, pred.Ref.FlatName)
			case codegenir.PredicateLiteral:
				literals = append(literals, rustStringLiteral(pred.Literal))
				descs = append(descs, fmt.Sprintf("%q", pred.Literal))
			}
		}
		desc := strings.Join(descs, " or ")
		if expr.Kind == codegenir.ExprLookaheadPos {
			fmt.Fprintf(e.buf, "%sp.lookahead_pos(|p| {\n", pad)
			fmt.Fprintf(e.buf, "%s    match p.peek()?.status {\n", pad)
			fmt.Fprintf(e.buf, "%s        ReadStatus::TokenReady(tok) if token_matches_predicates(&tok, &[%s], &[%s]) => Ok(()),\n", pad, strings.Join(kinds, ", "), strings.Join(literals, ", "))
			fmt.Fprintf(e.buf, "%s        ReadStatus::TokenReady(tok) => {\n", pad)
			fmt.Fprintf(e.buf, "%s            let span = tok.span.clone();\n", pad)
			fmt.Fprintf(e.buf, "%s            p.record_expected(span.clone(), %s, Some(tok.clone()));\n", pad, rustStringLiteral(desc))
			fmt.Fprintf(e.buf, "%s            Err(ParseError::Diagnostic(Diagnostic::parse(span, vec![%s.to_string()], Some(tok), %s.to_string())))\n", pad, rustStringLiteral(desc), rustStringLiteral("expected "+desc))
			fmt.Fprintf(e.buf, "%s        }\n", pad)
			fmt.Fprintf(e.buf, "%s        ReadStatus::EndOfInput => {\n", pad)
			fmt.Fprintf(e.buf, "%s            let span = Span::point(p.source().to_string(), p.mark().byte);\n", pad)
			fmt.Fprintf(e.buf, "%s            p.record_expected(span.clone(), %s, None);\n", pad, rustStringLiteral(desc))
			fmt.Fprintf(e.buf, "%s            Err(ParseError::Diagnostic(Diagnostic::parse(span, vec![%s.to_string()], None, %s.to_string())))\n", pad, rustStringLiteral(desc), rustStringLiteral("expected "+desc+", found end of input"))
			fmt.Fprintf(e.buf, "%s        }\n", pad)
			fmt.Fprintf(e.buf, "%s    }\n", pad)
			fmt.Fprintf(e.buf, "%s})?;\n", pad)
		} else {
			negDesc := "not " + desc
			fmt.Fprintf(e.buf, "%sp.lookahead_neg(|p| {\n", pad)
			fmt.Fprintf(e.buf, "%s    match p.peek()?.status {\n", pad)
			fmt.Fprintf(e.buf, "%s        ReadStatus::TokenReady(tok) if token_matches_predicates(&tok, &[%s], &[%s]) => Ok(()),\n", pad, strings.Join(kinds, ", "), strings.Join(literals, ", "))
			fmt.Fprintf(e.buf, "%s        _ => Err(ParseError::Diagnostic(Diagnostic::parse(Span::point(p.source().to_string(), p.mark().byte), Vec::new(), None, \"predicate did not match\"))),\n", pad)
			fmt.Fprintf(e.buf, "%s    }\n", pad)
			fmt.Fprintf(e.buf, "%s}, %s)?;\n", pad, rustStringLiteral(negDesc))
		}
		return nil

	default:
		return fmt.Errorf("rustgen: unsupported expression kind %q", expr.Kind)
	}
}

func (e *parserEmitter) emitEntrypoints() error {
	entryIdx, ok := e.ruleIndex[e.mod.Entry.ID]
	if !ok {
		return fmt.Errorf("rustgen: entry rule %s not found", e.mod.Entry.FlatName)
	}
	entryRule := &e.mod.Rules[entryIdx]

	lookahead := e.mod.Budgets.DefaultLookahead
	if lookahead == 0 {
		lookahead = 1
	}
	fmt.Fprintf(e.buf, "// --- Public parser entrypoints ---\n\n")
	fmt.Fprintf(e.buf, "pub fn default_limits() -> Limits {\n")
	fmt.Fprintf(e.buf, "    Limits {\n")
	fmt.Fprintf(e.buf, "        max_steps: %d,\n", maxInt(e.mod.Budgets.MaxSteps, 0))
	fmt.Fprintf(e.buf, "        max_depth: %d,\n", maxInt(e.mod.Budgets.MaxDepth, 0))
	fmt.Fprintf(e.buf, "        lookahead: %d,\n", lookahead)
	fmt.Fprintf(e.buf, "        unbounded_lookahead: %t,\n", e.mod.Budgets.UnboundedLookahead)
	fmt.Fprintf(e.buf, "    }\n")
	fmt.Fprintf(e.buf, "}\n\n")

	fmt.Fprintf(e.buf, "pub fn parse_reader<R: TokenReader>(reader: &mut R) -> Result<Node, ParseError> {\n")
	fmt.Fprintf(e.buf, "    parse_reader_with_limits(reader, default_limits())\n")
	fmt.Fprintf(e.buf, "}\n\n")

	fmt.Fprintf(e.buf, "pub fn parse_reader_with_limits<R: TokenReader>(reader: &mut R, limits: Limits) -> Result<Node, ParseError> {\n")
	fmt.Fprintf(e.buf, "    let mut p = Parser::new(reader, limits);\n")
	if entryRule.Symbol.ReachesAnyof {
		fmt.Fprintf(e.buf, "    let __readings = parse_rule_%d_anyof(&mut p)?;\n", entryIdx)
		fmt.Fprintf(e.buf, "    let mut __complete: Vec<Reading<Node>> = Vec::new();\n")
		fmt.Fprintf(e.buf, "    let mut __last_err: Option<ParseError> = None;\n")
		fmt.Fprintf(e.buf, "    for __r in __readings {\n")
		fmt.Fprintf(e.buf, "        p.restore(__r.end);\n")
		fmt.Fprintf(e.buf, "        match p.expect_eof() {\n")
		fmt.Fprintf(e.buf, "            Ok(()) => {\n")
		fmt.Fprintf(e.buf, "                let mut __file = Node::new(KIND_FILE, __r.value.span.clone());\n")
		fmt.Fprintf(e.buf, "                __file.add_child(__r.value);\n")
		fmt.Fprintf(e.buf, "                __complete.push(Reading { value: __file, end: p.save() });\n")
		fmt.Fprintf(e.buf, "            }\n")
		fmt.Fprintf(e.buf, "            Err(ParseError::Limit(e)) => return Err(ParseError::Limit(e)),\n")
		fmt.Fprintf(e.buf, "            Err(ParseError::Diagnostic(d)) if d.stage == DiagnosticStage::Lex => return Err(ParseError::Diagnostic(d)),\n")
		fmt.Fprintf(e.buf, "            Err(e) => __last_err = Some(e),\n")
		fmt.Fprintf(e.buf, "        }\n")
		fmt.Fprintf(e.buf, "    }\n")
		fmt.Fprintf(e.buf, "    if __complete.is_empty() {\n")
		fmt.Fprintf(e.buf, "        if let Some(__diag) = p.farthest_diagnostic() {\n")
		fmt.Fprintf(e.buf, "            return Err(ParseError::Diagnostic(__diag));\n")
		fmt.Fprintf(e.buf, "        }\n")
		fmt.Fprintf(e.buf, "        return Err(__last_err.unwrap_or_else(|| ParseError::Diagnostic(Diagnostic::parse(\n")
		fmt.Fprintf(e.buf, "            Span::point(p.source().to_string(), p.mark().byte),\n")
		fmt.Fprintf(e.buf, "            vec![\"end of input\".to_string()],\n")
		fmt.Fprintf(e.buf, "            None,\n")
		fmt.Fprintf(e.buf, "            \"expected end of input\",\n")
		fmt.Fprintf(e.buf, "        ))));\n")
		fmt.Fprintf(e.buf, "    }\n")
		fmt.Fprintf(e.buf, "    let mut __packed = pack_anyof_readings(__complete);\n")
		fmt.Fprintf(e.buf, "    unwrap_root(__packed.remove(0).value)\n")
	} else {
		fmt.Fprintf(e.buf, "    let __entry = parse_rule_%d(&mut p)?;\n", entryIdx)
		fmt.Fprintf(e.buf, "    p.expect_eof()?;\n")
		fmt.Fprintf(e.buf, "    let mut __file = Node::new(KIND_FILE, __entry.span.clone());\n")
		fmt.Fprintf(e.buf, "    __file.add_child(__entry);\n")
		fmt.Fprintf(e.buf, "    unwrap_root(__file)\n")
	}
	fmt.Fprintf(e.buf, "}\n\n")

	if e.mode == codegenir.ModeStandalone {
		e.buf.WriteString(`pub fn parse_bytes(source: &str, input: &[u8]) -> Result<Node, ParseError> {
    parse_bytes_with_limits(source, input, default_limits())
}

pub fn parse_bytes_with_limits(source: &str, input: &[u8], limits: Limits) -> Result<Node, ParseError> {
    if MAX_INPUT_BYTES > 0 && input.len() > MAX_INPUT_BYTES {
        return Err(ParseError::Limit(LimitError::new(
            LimitStage::Input,
            format!("input size {} exceeds max_input_bytes budget of {}", input.len(), MAX_INPUT_BYTES),
        )));
    }
    let mut reader = DfaTokenReader::new(source, input.to_vec());
    let res = parse_reader_with_limits(&mut reader, limits);
    if let Some(limit_err) = reader.take_limit_error() {
        return Err(ParseError::Limit(limit_err));
    }
    res
}

pub fn parse_str(source: &str, input: &str) -> Result<Node, ParseError> {
    parse_str_with_limits(source, input, default_limits())
}

pub fn parse_str_with_limits(source: &str, input: &str, limits: Limits) -> Result<Node, ParseError> {
    parse_bytes_with_limits(source, input.as_bytes(), limits)
}
`)
	}
	return nil
}
