package fixture

import "sort"

// EnumerationOptions bounds an offline enumeration run.
type EnumerationOptions struct {
	// MaxLen is the inclusive maximum sequence length (symbol count).
	MaxLen int
	// KeepRejected records one rejecting witness per distinct reason path.
	KeepRejected bool
	// FullAlphabet switches from pruned DFS to an exhaustive brute force over
	// every symbol in Alphabet. It exists to cross-check the pruned engine.
	FullAlphabet bool
	// MaxSequences stops enumeration after this many accepted sequences;
	// zero means unlimited.
	MaxSequences int
}

// EnumerationResult is the finite set of accepted symbol sequences plus a
// sample of rejections and the explored state-space statistics.
type EnumerationResult struct {
	Accepted    [][]Token
	Rejected    []Rejection
	States      int
	Transitions int
	Truncated   bool
}

// Rejection records one rejected witness and the path that explains it.
type Rejection struct {
	Sequence []Token
	Path     string
	Reason   string
}

// Alphabet returns the finite set of symbols worth enumerating for a schema:
// every declared tag/label (plus one unknown each), length values from 0 to
// the highest bound, the declared trust levels, val 0/1 and end.
func Alphabet(s *Schema) []Token {
	seen := map[Token]bool{}
	var out []Token
	add := func(t Token) {
		if !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	add(Token{TEnd, 0})
	add(Token{TVal, 0})
	add(Token{TVal, 1})
	maxTag, maxLabel, maxLen, maxReq := 0, 0, s.MaxLenBound(), s.MaxRequire()
	for _, d := range s.Order {
		if d.Kind == KMessage && d.MaxTag() > maxTag {
			maxTag = d.MaxTag()
		}
		if d.Kind == KUnion && d.MaxLabel() > maxLabel {
			maxLabel = d.MaxLabel()
		}
	}
	// One value past the highest declared number acts as the "unknown" symbol.
	for v := 1; v <= maxTag+1; v++ {
		add(Token{TTag, v})
	}
	for v := 1; v <= maxLabel+1; v++ {
		add(Token{TLabel, v})
	}
	for v := 0; v <= maxLen; v++ {
		add(Token{TLen, v})
	}
	// Every scalar occupies exactly one val symbol, so len 1 must always be
	// enumerable even when no composite field raised the bound above it.
	add(Token{TLen, 1})
	for v := 0; v <= maxReq; v++ {
		add(Token{TSrc, v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Val < out[j].Val
	})
	return out
}

// dfsNode carries the acceptor snapshot together with the exact symbol prefix
// that reached it, so accepted/rejected witnesses stay reconstructable.
type dfsNode struct {
	depth  int
	sn     Snapshot
	prefix []Token
}

// Enumerate explores every symbol sequence the schema can accept up to
// opts.MaxLen. It uses snapshot/restore to branch the acceptor state.
func Enumerate(s *Schema, opts EnumerationOptions) (*EnumerationResult, error) {
	if opts.MaxLen < 0 {
		return nil, &SchemaError{Reason: "negative enumeration length"}
	}
	alpha := Alphabet(s)
	if opts.FullAlphabet {
		return bruteForce(s, alpha, opts), nil
	}
	res := &EnumerationResult{}
	// The pruned engine enumerates the candidate-symbol tree (only symbols
	// legal for the current frame) down to MaxLen. It deliberately does NOT
	// merge equal acceptor states reached through different prefixes: the
	// accepted-set comparison is over concrete symbol sequences, so two
	// distinct prefixes that land on the same state are distinct witnesses and
	// both must be retained. Frame-typed pruning plus the length bound keeps
	// the small-model tree tractable; the FullAlphabet oracle cross-checks it.
	stateKeys := map[string]bool{}
	rejectSeen := map[string]bool{}
	stack := []dfsNode{{sn: NewDecoder(s).Save()}}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		dec := NewDecoder(s)
		dec.Restore(n.sn)
		if key := n.sn.Key(); !stateKeys[key] {
			stateKeys[key] = true
			res.States++
		}
		if dec.Accepted() {
			res.Accepted = append(res.Accepted, append([]Token(nil), n.prefix...))
			if opts.MaxSequences > 0 && len(res.Accepted) >= opts.MaxSequences {
				res.Truncated = true
				return res, nil
			}
			// A closed root rejects every further symbol; no children needed.
			continue
		}
		if n.depth >= opts.MaxLen {
			continue
		}
		for _, t := range candidates(dec, alpha) {
			child := NewDecoder(s)
			child.Restore(n.sn)
			res.Transitions++
			err := child.Step(t)
			witness := append(append([]Token(nil), n.prefix...), t)
			if err != nil {
				if opts.KeepRejected {
					de := err.(*DecodeError)
					rk := de.Path + "|" + de.Reason
					if !rejectSeen[rk] {
						rejectSeen[rk] = true
						res.Rejected = append(res.Rejected, Rejection{
							Sequence: witness, Path: de.Path, Reason: de.Reason,
						})
					}
				}
				continue
			}
			stack = append(stack, dfsNode{
				depth: n.depth + 1, sn: child.Save(), prefix: witness,
			})
		}
	}
	return res, nil
}

// candidates narrows the alphabet to symbols the current frame can consume.
func candidates(dec *Decoder, alpha []Token) []Token {
	top := dec.top()
	if top == nil {
		return nil
	}
	var out []Token
	for _, t := range alpha {
		switch top.kind {
		case fSkip:
			// Every symbol inside a length-skipped unknown field is inert,
			// whatever its kind: a tag or label here must not be interpreted
			// by the enclosing message. This is the truncation rule, so the
			// whole alphabet is a legal filler for the skip region.
			out = append(out, t)
		case fStr, fScalar:
			if t.Kind == TVal {
				out = append(out, t)
			}
		case fLen:
			if t.Kind == TLen {
				out = append(out, t)
			}
		case fUnion:
			// Once the arm is dispatched the frame only carries its content;
			// a second label is trailing data and must be rejected.
			if top.phase == 0 && t.Kind == TLabel {
				out = append(out, t)
			}
		case fMsg:
			if t.Kind == TTag || t.Kind == TEnd || t.Kind == TSrc {
				out = append(out, t)
			}
		}
	}
	return out
}

// bruteForce enumerates the complete Cartesian alphabet^len for every length
// from 0..MaxLen and accepts each sequence independently. It is the small-model
// oracle used to validate the pruned DFS.
func bruteForce(s *Schema, alpha []Token, opts EnumerationOptions) *EnumerationResult {
	res := &EnumerationResult{}
	for n := 0; n <= opts.MaxLen; n++ {
		idx := make([]int, n)
		for {
			seq := make([]Token, n)
			for i, v := range idx {
				seq[i] = alpha[v]
			}
			res.Transitions++
			dec := NewDecoder(s)
			var err error
			for _, t := range seq {
				if err = dec.Step(t); err != nil {
					break
				}
			}
			if err == nil && dec.Accepted() {
				res.Accepted = append(res.Accepted, append([]Token(nil), seq...))
				if opts.MaxSequences > 0 && len(res.Accepted) >= opts.MaxSequences {
					res.Truncated = true
					return res
				}
			}
			// Mixed-radix increment.
			k := n - 1
			for k >= 0 {
				idx[k]++
				if idx[k] < len(alpha) {
					break
				}
				idx[k] = 0
				k--
			}
			if k < 0 {
				break
			}
		}
	}
	res.States = res.Transitions
	return res
}
