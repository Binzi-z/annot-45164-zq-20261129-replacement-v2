package fixture

import (
	"fmt"
	"strings"
)

// ParseSchema reads the line-oriented synthetic type language.
//
//	schema <name> root <Root>
//	message <Name> [require <N>] {
//	    <tag> <field> <type> [len <lo>..<hi>] [opt]
//	    reserve <lo>..<hi> | reserve <n>
//	}
//	union <Name> [require <N>] {
//	    branch <label> <name> <type> [len <lo>..<hi>]
//	    reserve <lo>..<hi>
//	}
//
// Braces may also appear inline, e.g. "message M { 1 a i32 }". Type
// references resolve by name; cyclic references are allowed. Blank lines and
// # comments are ignored.
func ParseSchema(src string) (*Schema, error) {
	// Tolerate a leading UTF-8 BOM produced by Windows text editors.
	src = strings.TrimPrefix(src, "\uFEFF") // BOM U+FEFF
	s := &Schema{Defs: map[string]*TypeDef{}}
	var cur *TypeDef
	lineNo := 0
	for _, raw := range strings.Split(src, "\n") {
		lineNo++
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if i := strings.Index(line, "#"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		// Make braces standalone tokens so inline and block forms parse alike.
		line = strings.ReplaceAll(line, "{", " { ")
		line = strings.ReplaceAll(line, "}", " } ")
		toks := strings.Fields(line)
		for len(toks) > 0 {
			consumed, err := parseLine(toks, lineNo, s, &cur)
			if err != nil {
				return nil, err
			}
			if consumed <= 0 {
				return nil, parseErr(lineNo, "parser made no progress: "+strings.Join(toks, " "))
			}
			toks = toks[consumed:]
		}
	}
	if cur != nil {
		return nil, parseErr(lineNo, "unterminated declaration "+cur.Name)
	}
	if s.Root == nil {
		return nil, parseErr(lineNo, "schema header missing")
	}
	if err := s.Resolve(); err != nil {
		return nil, err
	}
	return s, nil
}

// parseLine consumes one logical statement from toks and returns how many
// tokens it used. cur tracks the declaration currently open.
func parseLine(toks []string, lineNo int, s *Schema, cur **TypeDef) (int, error) {
	switch {
	case toks[0] == "schema":
		if len(toks) < 4 || toks[2] != "root" {
			return 0, parseErr(lineNo, "want: schema <name> root <Root>")
		}
		s.Name = toks[1]
		if root, ok := s.Defs[toks[3]]; ok {
			s.Root = root
		} else {
			s.Root = &TypeDef{Name: toks[3], Kind: KMessage}
			s.Defs[toks[3]] = s.Root
			s.Order = append(s.Order, s.Root)
		}
		return 4, nil
	case toks[0] == "message" || toks[0] == "union":
		d, used, err := parseDecl(toks, lineNo)
		if err != nil {
			return 0, err
		}
		if existing, ok := s.Defs[d.Name]; ok {
			if existing.Kind != d.Kind || len(existing.Fields) != 0 || len(existing.Branches) != 0 {
				return 0, parseErr(lineNo, "redeclaration of "+d.Name)
			}
			*cur = existing
			existing.Kind = d.Kind
			existing.Require = d.Require
		} else {
			*cur = d
			s.Defs[d.Name] = d
			s.Order = append(s.Order, d)
		}
		return used, nil
	case toks[0] == "{":
		// Opening brace already accounted for by parseDecl; tolerate a stray.
		return 1, nil
	case toks[0] == "}":
		*cur = nil
		return 1, nil
	case *cur == nil:
		return 0, parseErr(lineNo, "statement outside declaration: "+strings.Join(toks, " "))
	case toks[0] == "reserve":
		stmt, used := trimClose(toks)
		r, err := parseRange(stmt)
		if err != nil {
			return 0, parseErr(lineNo, err.Error())
		}
		(*cur).Reserve = append((*cur).Reserve, r)
		return used, nil
	case (*cur).Kind == KUnion && toks[0] == "branch":
		stmt, used := trimClose(toks)
		if err := parseBranch(*cur, stmt); err != nil {
			return 0, parseErr(lineNo, err.Error())
		}
		return used, nil
	case (*cur).Kind == KMessage:
		stmt, used := trimClose(toks)
		if err := parseField(*cur, stmt); err != nil {
			return 0, parseErr(lineNo, err.Error())
		}
		return used, nil
	default:
		return 0, parseErr(lineNo, "unexpected statement: "+strings.Join(toks, " "))
	}
}

// trimClose removes a trailing "}" from a statement, returning the shortened
// token slice and the count consumed (the brace is left for the outer loop).
func trimClose(toks []string) ([]string, int) {
	if n := len(toks); n > 0 && toks[n-1] == "}" {
		return toks[:n-1], n - 1
	}
	return toks, len(toks)
}

func parseDecl(toks []string, lineNo int) (*TypeDef, int, error) {
	d := &TypeDef{Name: toks[1]}
	if toks[0] == "message" {
		d.Kind = KMessage
	} else {
		d.Kind = KUnion
	}
	i := 2
	for i < len(toks) && toks[i] != "{" {
		if toks[i] == "require" {
			if i+1 >= len(toks) {
				return nil, 0, parseErr(lineNo, "require needs a level")
			}
			n, err := parseDecimal(toks[i+1])
			if err != nil {
				return nil, 0, parseErr(lineNo, "require level: "+err.Error())
			}
			d.Require = n
			i += 2
			continue
		}
		return nil, 0, parseErr(lineNo, "unexpected token "+toks[i])
	}
	if i >= len(toks) || toks[i] != "{" {
		return nil, 0, parseErr(lineNo, "declaration body missing {")
	}
	// Consume through the opening brace only; any "}" stays for the outer loop.
	return d, i + 1, nil
}

func parseField(d *TypeDef, toks []string) error {
	if len(toks) < 3 {
		return fmt.Errorf("field wants: <tag> <name> <type> [len lo..hi] [opt]")
	}
	tag, err := parseDecimal(toks[0])
	if err != nil {
		return fmt.Errorf("field tag: %v", err)
	}
	f := &Field{Name: toks[1], Type: toks[2], Tag: tag}
	rest := toks[3:]
	for len(rest) > 0 {
		switch rest[0] {
		case "len":
			if len(rest) < 2 {
				return fmt.Errorf("len needs lo..hi")
			}
			lo, hi, err := parseLoHi(rest[1])
			if err != nil {
				return err
			}
			f.MinLen, f.MaxLen = lo, hi
			rest = rest[2:]
		case "opt":
			f.Optional = true
			rest = rest[1:]
		default:
			return fmt.Errorf("unexpected field token %q", rest[0])
		}
	}
	if f.Type != BuiltinI32 && f.Type != BuiltinBool && (f.MaxLen == 0 && f.MinLen == 0) {
		return fmt.Errorf("field %s: non-scalar type %s needs len bounds", f.Name, f.Type)
	}
	if (f.Type == BuiltinI32 || f.Type == BuiltinBool) && f.MaxLen == 0 && f.MinLen == 0 {
		// A scalar occupies exactly one val symbol.
		f.MinLen, f.MaxLen = 1, 1
	}
	d.Fields = append(d.Fields, f)
	return nil
}

func parseBranch(d *TypeDef, toks []string) error {
	if len(toks) < 4 {
		return fmt.Errorf("branch wants: branch <label> <name> <type> [len lo..hi]")
	}
	label, err := parseDecimal(toks[1])
	if err != nil {
		return fmt.Errorf("branch label: %v", err)
	}
	b := &Branch{Label: label, Name: toks[2], Type: toks[3]}
	rest := toks[4:]
	for len(rest) > 0 {
		switch rest[0] {
		case "len":
			if len(rest) < 2 {
				return fmt.Errorf("len needs lo..hi")
			}
			lo, hi, err := parseLoHi(rest[1])
			if err != nil {
				return err
			}
			b.MinLen, b.MaxLen = lo, hi
			rest = rest[2:]
		default:
			return fmt.Errorf("unexpected branch token %q", rest[0])
		}
	}
	if b.Type != BuiltinI32 && b.Type != BuiltinBool && b.MaxLen == 0 && b.MinLen == 0 {
		return fmt.Errorf("branch %s: non-scalar type %s needs len bounds", b.Name, b.Type)
	}
	if (b.Type == BuiltinI32 || b.Type == BuiltinBool) && b.MaxLen == 0 && b.MinLen == 0 {
		b.MinLen, b.MaxLen = 1, 1
	}
	d.Branches = append(d.Branches, b)
	return nil
}

// parseLoHi parses "lo..hi" or a single number (lo == hi).
func parseLoHi(s string) (int, int, error) {
	if i := strings.Index(s, ".."); i >= 0 {
		lo, err1 := parseDecimal(s[:i])
		hi, err2 := parseDecimal(s[i+2:])
		if err1 != nil || err2 != nil {
			return 0, 0, fmt.Errorf("bad len range %q", s)
		}
		if hi < lo {
			return 0, 0, fmt.Errorf("len range inverted %q", s)
		}
		return lo, hi, nil
	}
	n, err := parseDecimal(s)
	if err != nil {
		return 0, 0, fmt.Errorf("bad len %q", s)
	}
	return n, n, nil
}

func parseRange(toks []string) ([2]int, error) {
	if len(toks) != 2 {
		return [2]int{}, fmt.Errorf("reserve wants one range")
	}
	if i := strings.Index(toks[1], ".."); i >= 0 {
		lo, hi, err := parseLoHi(toks[1])
		if err != nil {
			return [2]int{}, err
		}
		return [2]int{lo, hi}, nil
	}
	n, err := parseDecimal(toks[1])
	if err != nil {
		return [2]int{}, err
	}
	return [2]int{n, n}, nil
}

func parseDecimal(s string) (int, error) {
	if s == "" {
		return 0, fmt.Errorf("empty number")
	}
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("not a decimal: %q", s)
		}
		n = n*10 + int(c-'0')
	}
	return n, nil
}

func parseErr(line int, msg string) error {
	return &SchemaError{Reason: fmt.Sprintf("line %d: %s", line, msg)}
}
