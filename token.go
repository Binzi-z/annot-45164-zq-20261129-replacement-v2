package fixture

import "strings"

// TokKind enumerates the locally simulated byte symbols. Nothing here maps to
// real wire bytes; the checker manipulates these symbols only.
type TokKind int

const (
	TTag   TokKind = iota // field/extension tag, carried in Val
	TLen                  // declared length of the following frame, in Val
	TLabel                // union discriminator label, in Val
	TVal                  // one abstract scalar symbol (i32/bool/string content)
	TSrc                  // trusted-source marker, level in Val
	TEnd                  // frame terminator
)

// Token is one abstract byte symbol.
type Token struct {
	Kind TokKind
	Val  int
}

// String renders the symbol in the short form used in witnesses, e.g. "tag3",
// "len2", "label1", "val0", "src2", "end".
func (t Token) String() string {
	switch t.Kind {
	case TTag:
		return "tag" + itoa(t.Val)
	case TLen:
		return "len" + itoa(t.Val)
	case TLabel:
		return "label" + itoa(t.Val)
	case TVal:
		return "val" + itoa(t.Val)
	case TSrc:
		return "src" + itoa(t.Val)
	case TEnd:
		return "end"
	default:
		return "?"
	}
}

// RenderTokens joins a symbol sequence into one readable string.
func RenderTokens(seq []Token) string {
	parts := make([]string, len(seq))
	for i, t := range seq {
		parts[i] = t.String()
	}
	return strings.Join(parts, " ")
}
