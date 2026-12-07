package terminal

import (
	"crypto/sha256"
	"errors"
	"sync"
)

// Scanner work bounds matching upstream tools/approval_parser_budget.py.
const (
	maxScanUnits     = 4_000_000
	scanUnitsPerChar = 16
	maxRecordedScans = 256
)

// errParserBudgetExceeded signals that one detection call exceeded its scanner budget.
var errParserBudgetExceeded = errors.New("approval parser budget exceeded")

type parserBudget struct {
	remaining int
	memo      map[string]any
}

func newParserBudget(command string) *parserBudget {
	return &parserBudget{
		remaining: maxScanUnits + scanUnitsPerChar*len(command),
		memo:      make(map[string]any),
	}
}

func (b *parserBudget) charge(units int) error {
	if b == nil || units <= 0 {
		return nil
	}
	b.remaining -= units
	if b.remaining < 0 {
		return errParserBudgetExceeded
	}
	return nil
}

// Recorded hardline scan completion cache (LRU of maxRecordedScans entries).
type scanRecordEntry struct {
	key      [32]byte
	complete bool
}

var (
	recordedScansMu    sync.Mutex
	recordedScansMap   = make(map[[32]byte]bool)
	recordedScansOrder [][32]byte
)

func scanCacheKey(command string) [32]byte {
	return sha256.Sum256([]byte(command))
}

// recordScan remembers whether the hardline scan of command read all of it.
func recordScan(command string, complete bool) {
	key := scanCacheKey(command)
	recordedScansMu.Lock()
	defer recordedScansMu.Unlock()
	if _, exists := recordedScansMap[key]; exists {
		recordedScansMap[key] = complete
		return
	}
	if len(recordedScansOrder) >= maxRecordedScans {
		oldest := recordedScansOrder[0]
		recordedScansOrder = recordedScansOrder[1:]
		delete(recordedScansMap, oldest)
	}
	recordedScansMap[key] = complete
	recordedScansOrder = append(recordedScansOrder, key)
}

// recordedScan returns what recordScan last stored for command, or (false, false).
func recordedScan(command string) (complete bool, ok bool) {
	key := scanCacheKey(command)
	recordedScansMu.Lock()
	defer recordedScansMu.Unlock()
	c, exists := recordedScansMap[key]
	return c, exists
}

// shellTokenKind is the kind yielded by scanShell.
type shellTokenKind int

const (
	shellTokChar shellTokenKind = iota
	shellTokQuote
	shellTokEsc
	shellTokSubst
	shellTokComment
)

type shellScanOpts struct {
	subst            string // "", "u", "q", "uq"
	brace            bool
	stopUnterminated bool
	naiveBacktick    bool
	comments         bool
}

type shellStep struct {
	kind  shellTokenKind
	i, j  int
	quote byte // 0, '\'', '"'
}

// scanShell lexes text[start:end] under shell quoting rules while charging budget.
// Matches upstream tools/approval_parser_budget.py:_scan_shell.
func scanShell(text string, start, end int, opts shellScanOpts, budget *parserBudget, yield func(shellStep) bool) error {
	if end < 0 || end > len(text) {
		end = len(text)
	}
	if start < 0 {
		start = 0
	}
	var quote byte
	i := start
	for i < end {
		if err := budget.charge(1); err != nil {
			return err
		}
		ch := text[i]
		if quote == '\'' {
			if ch == '\'' {
				quote = 0
				if !yield(shellStep{kind: shellTokQuote, i: i, j: i + 1, quote: 0}) {
					return nil
				}
			} else {
				if !yield(shellStep{kind: shellTokChar, i: i, j: i + 1, quote: '\''}) {
					return nil
				}
			}
			i++
			continue
		}
		if ch == '\\' && i+1 < end {
			if !yield(shellStep{kind: shellTokEsc, i: i, j: i + 2, quote: quote}) {
				return nil
			}
			i += 2
			continue
		}
		if quote == 0 {
			if ch == '\'' || ch == '"' {
				quote = ch
				if !yield(shellStep{kind: shellTokQuote, i: i, j: i + 1, quote: quote}) {
					return nil
				}
				i++
				continue
			}
			if opts.comments && ch == '#' && isShellCommentStart(text, i) {
				nl := i + 1
				for nl < end && text[nl] != '\n' {
					nl++
				}
				if !yield(shellStep{kind: shellTokComment, i: i, j: nl, quote: 0}) {
					return nil
				}
				i = nl
				continue
			}
		} else if quote == '"' && ch == '"' {
			quote = 0
			if !yield(shellStep{kind: shellTokQuote, i: i, j: i + 1, quote: 0}) {
				return nil
			}
			i++
			continue
		}

		// Command substitutions: $(...), `...`, and optionally ${...}
		wantSubst := (quote == 0 && (opts.subst == "u" || opts.subst == "uq")) ||
			(quote == '"' && (opts.subst == "q" || opts.subst == "uq"))
		if wantSubst {
			if ch == '$' && i+1 < end && text[i+1] == '(' {
				subEnd, ok, err := scanDollarParenEndBudgeted(text, i, end, budget)
				if err != nil {
					return err
				}
				if ok {
					if !yield(shellStep{kind: shellTokSubst, i: i, j: subEnd, quote: quote}) {
						return nil
					}
					i = subEnd
					continue
				}
				if opts.stopUnterminated {
					return nil
				}
			} else if opts.brace && ch == '$' && i+1 < end && text[i+1] == '{' {
				subEnd, ok, err := scanBraceExpansionEndBudgeted(text, i, end, budget)
				if err != nil {
					return err
				}
				if ok {
					if !yield(shellStep{kind: shellTokSubst, i: i, j: subEnd, quote: quote}) {
						return nil
					}
					i = subEnd
					continue
				}
				if opts.stopUnterminated {
					return nil
				}
			} else if ch == '`' {
				subEnd, ok, err := scanBacktickEndBudgeted(text, i, end, budget)
				if err != nil {
					return err
				}
				if ok {
					if !yield(shellStep{kind: shellTokSubst, i: i, j: subEnd, quote: quote}) {
						return nil
					}
					i = subEnd
					continue
				}
				if opts.stopUnterminated {
					return nil
				}
			}
		}

		if !yield(shellStep{kind: shellTokChar, i: i, j: i + 1, quote: quote}) {
			return nil
		}
		i++
	}
	return nil
}

func scanDollarParenEndBudgeted(s string, start, limit int, budget *parserBudget) (int, bool, error) {
	depth := 1
	i := start + 2
	var inSingle, inDouble bool
	for i < limit {
		if err := budget.charge(1); err != nil {
			return 0, false, err
		}
		ch := s[i]
		if !inSingle && ch == '\\' && i+1 < limit {
			i += 2
			continue
		}
		if !inDouble && ch == '\'' {
			inSingle = !inSingle
			i++
			continue
		}
		if !inSingle && ch == '"' {
			inDouble = !inDouble
			i++
			continue
		}
		if !inSingle && !inDouble {
			if ch == '$' && i+1 < limit && s[i+1] == '(' {
				depth++
				i += 2
				continue
			}
			if ch == '(' {
				depth++
				i++
				continue
			}
			if ch == ')' {
				depth--
				i++
				if depth == 0 {
					return i, true, nil
				}
				continue
			}
		}
		i++
	}
	return 0, false, nil
}

func scanBraceExpansionEndBudgeted(s string, start, limit int, budget *parserBudget) (int, bool, error) {
	depth := 1
	i := start + 2
	var inSingle, inDouble bool
	for i < limit {
		if err := budget.charge(1); err != nil {
			return 0, false, err
		}
		ch := s[i]
		if !inSingle && ch == '\\' && i+1 < limit {
			i += 2
			continue
		}
		if !inDouble && ch == '\'' {
			inSingle = !inSingle
			i++
			continue
		}
		if !inSingle && ch == '"' {
			inDouble = !inDouble
			i++
			continue
		}
		if !inSingle && !inDouble {
			if ch == '$' && i+1 < limit && s[i+1] == '{' {
				depth++
				i += 2
				continue
			}
			if ch == '{' {
				depth++
				i++
				continue
			}
			if ch == '}' {
				depth--
				i++
				if depth == 0 {
					return i, true, nil
				}
				continue
			}
		}
		i++
	}
	return 0, false, nil
}

func scanBacktickEndBudgeted(s string, start, limit int, budget *parserBudget) (int, bool, error) {
	i := start + 1
	for i < limit {
		if err := budget.charge(1); err != nil {
			return 0, false, err
		}
		if s[i] == '\\' && i+1 < limit {
			i += 2
			continue
		}
		if s[i] == '`' {
			return i + 1, true, nil
		}
		i++
	}
	return 0, false, nil
}
