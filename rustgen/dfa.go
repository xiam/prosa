package rustgen

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/xiam/prosa/codegenir"
	"github.com/xiam/prosa/scannerdfa"
)

func emitDFA(buf *bytes.Buffer, table *scannerdfa.Table, budgets codegenir.Budgets) {
	fmt.Fprintf(buf, "// --- Table-driven UTF-8 byte DFA scanner ---\n\n")
	fmt.Fprintf(buf, "const DFA_CLASS_COUNT: usize = %d;\n", table.ClassCount)
	fmt.Fprintf(buf, "const DFA_NUM_STATES: usize = %d;\n", table.NumStates)
	fmt.Fprintf(buf, "const MAX_INPUT_BYTES: usize = %d;\n", maxInt(budgets.MaxInputBytes, 0))
	fmt.Fprintf(buf, "const MAX_TOKEN_BYTES: usize = %d;\n\n", maxInt(budgets.MaxTokenBytes, 0))

	buf.WriteString("const DFA_BYTE_CLASSES: [u8; 256] = [\n")
	for i := 0; i < 256; i += 16 {
		buf.WriteString("    ")
		for j := 0; j < 16; j++ {
			if j > 0 {
				buf.WriteString(" ")
			}
			fmt.Fprintf(buf, "%d,", table.ByteClasses[i+j])
		}
		buf.WriteString("\n")
	}
	buf.WriteString("];\n\n")

	fmt.Fprintf(buf, "const DFA_TRANSITIONS: [i32; %d] = [\n", len(table.Transitions))
	for i := 0; i < len(table.Transitions); i += 16 {
		buf.WriteString("    ")
		end := i + 16
		if end > len(table.Transitions) {
			end = len(table.Transitions)
		}
		for j := i; j < end; j++ {
			if j > i {
				buf.WriteString(" ")
			}
			fmt.Fprintf(buf, "%d,", table.Transitions[j])
		}
		buf.WriteString("\n")
	}
	buf.WriteString("];\n\n")

	fmt.Fprintf(buf, "const DFA_ACCEPT: [i32; %d] = [\n", len(table.Accept))
	for i := 0; i < len(table.Accept); i += 16 {
		buf.WriteString("    ")
		end := i + 16
		if end > len(table.Accept) {
			end = len(table.Accept)
		}
		for j := i; j < end; j++ {
			if j > i {
				buf.WriteString(" ")
			}
			fmt.Fprintf(buf, "%d,", table.Accept[j])
		}
		buf.WriteString("\n")
	}
	buf.WriteString("];\n\n")

	fmt.Fprintf(buf, "const DFA_MATCHER_KINDS: [&str; %d] = [\n", len(table.Matchers))
	for _, m := range table.Matchers {
		fmt.Fprintf(buf, "    %s,\n", rustStringLiteral(m.Public))
	}
	buf.WriteString("];\n\n")

	fmt.Fprintf(buf, "const DFA_MATCHER_SKIPS: [bool; %d] = [\n", len(table.Matchers))
	for _, m := range table.Matchers {
		fmt.Fprintf(buf, "    %t,\n", m.Skip)
	}
	buf.WriteString("];\n\n")

	buf.WriteString(`/// Deterministic, zero-dependency, table-driven UTF-8 byte DFA token reader.
#[derive(Debug, Clone)]
pub struct DfaTokenReader {
    source: SourceId,
    input: Vec<u8>,
    invalid_utf8_offset: Option<usize>,
    max_token_bytes: usize,
    limit_error: Option<LimitError>,
}

impl DfaTokenReader {
    pub fn new(source: impl Into<SourceId>, input: impl Into<Vec<u8>>) -> Self {
        let bytes = input.into();
        let invalid_utf8_offset = match std::str::from_utf8(&bytes) {
            Ok(_) => None,
            Err(e) => Some(e.valid_up_to()),
        };
        Self {
            source: source.into(),
            input: bytes,
            invalid_utf8_offset,
            max_token_bytes: MAX_TOKEN_BYTES,
            limit_error: None,
        }
    }

    pub fn from_str(source: impl Into<SourceId>, input: &str) -> Self {
        Self {
            source: source.into(),
            input: input.as_bytes().to_vec(),
            invalid_utf8_offset: None,
            max_token_bytes: MAX_TOKEN_BYTES,
            limit_error: None,
        }
    }

    pub fn with_max_token_bytes(mut self, max_token_bytes: usize) -> Self {
        self.max_token_bytes = max_token_bytes;
        self
    }

    pub fn take_limit_error(&mut self) -> Option<LimitError> {
        self.limit_error.take()
    }
}

impl TokenReader for DfaTokenReader {
    fn begin(&mut self) -> (SourceId, Mark) {
        (self.source.clone(), Mark::new(0))
    }

    fn read(&mut self, mark: Mark, _request: &ReadRequest) -> Result<Read, Diagnostic> {
        if let Some(offset) = self.invalid_utf8_offset {
            let end = (offset + 1).min(self.input.len());
            return Err(Diagnostic::lex(
                Span::new(self.source.clone(), offset, end),
                format!("{}: invalid UTF-8", self.source),
            ));
        }
        if DFA_MATCHER_KINDS.is_empty() {
            return Err(Diagnostic::lex(
                Span::point(self.source.clone(), mark.byte),
                "bytescan: no rules defined",
            ));
        }

        let mut pos = mark.byte;
        let len = self.input.len();
        while pos < len {
            let mut state: i32 = 1;
            let mut best_match: i32 = -1;
            let mut best_end: usize = pos;
            let mut cur: usize = pos;

            while cur < len {
                let cls = DFA_BYTE_CLASSES[self.input[cur] as usize] as usize;
                let next = DFA_TRANSITIONS[(state as usize) * DFA_CLASS_COUNT + cls];
                if next == 0 {
                    break;
                }
                state = next;
                cur += 1;
                if self.max_token_bytes > 0 && (cur - pos) > self.max_token_bytes {
                    let msg = format!(
                        "token exceeds max_token_bytes budget of {}",
                        self.max_token_bytes
                    );
                    self.limit_error = Some(LimitError::new(LimitStage::Scanner, msg.clone()));
                    return Err(Diagnostic::lex(
                        Span::new(self.source.clone(), pos, cur),
                        msg,
                    ));
                }
                let acc = DFA_ACCEPT[state as usize];
                if acc >= 0 {
                    best_match = acc;
                    best_end = cur;
                }
            }

            if best_match < 0 || best_end == pos {
                let width = std::str::from_utf8(&self.input[pos..])
                    .ok()
                    .and_then(|s| s.chars().next())
                    .map(|c| c.len_utf8())
                    .unwrap_or(1);
                let end = (pos + width).min(len);
                let text = std::str::from_utf8(&self.input[pos..end]).unwrap_or("");
                return Err(Diagnostic::lex(
                    Span::new(self.source.clone(), pos, end),
                    format!("{}:{}: no token for {:?}", self.source, pos, text),
                ));
            }

            let idx = best_match as usize;
            if DFA_MATCHER_SKIPS[idx] {
                pos = best_end;
                continue;
            }

            let text = std::str::from_utf8(&self.input[pos..best_end])
                .unwrap()
                .to_string();
            let tok = Token::new(
                DFA_MATCHER_KINDS[idx],
                text,
                Span::new(self.source.clone(), pos, best_end),
            );
            return Ok(Read::token(tok, Mark::new(best_end)));
        }

        Ok(Read::eof(Mark::new(len)))
    }
}

`)
}

func rustStringLiteral(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case 0:
			b.WriteString(`\0`)
		default:
			if r >= 0x20 && r <= 0x7e {
				b.WriteRune(r)
			} else {
				fmt.Fprintf(&b, `\u{%x}`, r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
