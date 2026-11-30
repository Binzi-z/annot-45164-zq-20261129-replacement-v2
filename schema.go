// Package fixture implements an offline compatibility checker for a fully
// synthetic, in-house message type language. The checker never produces real
// serialized payloads: it runs against locally simulated byte *symbols*
// (see token.go) and compares the sets of symbol sequences accepted by two
// versions of the same schema.
package fixture

// Kind classifies a named declaration.
type Kind int

const (
	KBuiltin Kind = iota
	KMessage
	KUnion
)

// Builtin scalar / primitive type names.
const (
	BuiltinI32  = "i32"  // one Val symbol
	BuiltinBool = "bool" // one Val symbol
	BuiltinStr  = "str"  // Len frame of Val symbols
)

// Field is a length-bounded, possibly optional message field.
type Field struct {
	Name     string
	Tag      int
	Type     string // builtin name or named declaration
	MinLen   int    // inclusive lower bound of the Len symbol
	MaxLen   int    // inclusive upper bound of the Len symbol
	Optional bool

	ref *TypeDef // resolved reference; nil for i32/bool, str resolved to a sentinel
}

// Branch is one enumeration arm of a union. Dispatch is purely label based;
// branch names are documentation and may collide across labels.
type Branch struct {
	Label  int
	Name   string
	Type   string
	MinLen int // inclusive lower bound of the branch frame
	MaxLen int // inclusive upper bound of the branch frame

	ref *TypeDef
}

// TypeDef is a named message or union declaration.
type TypeDef struct {
	Name     string
	Kind     Kind
	Require  int // minimum trusted source level accepted, transitively
	Fields   []*Field
	Branches []*Branch
	Reserve  [][2]int // inclusive reserved ranges, explicit "no extension" zones

	index int
}

// Schema is a resolved field graph: named declarations plus a root message.
type Schema struct {
	Name  string
	Root  *TypeDef
	Defs  map[string]*TypeDef
	Order []*TypeDef // declaration order, stable for fingerprints
}

// IsBuiltin reports whether name is one of the primitive type names.
func IsBuiltin(name string) bool {
	return name == BuiltinI32 || name == BuiltinBool || name == BuiltinStr
}

// FieldByTag returns the field carrying tag, or nil.
func (d *TypeDef) FieldByTag(tag int) *Field {
	for _, f := range d.Fields {
		if f.Tag == tag {
			return f
		}
	}
	return nil
}

// BranchByLabel returns the union arm carrying label, or nil.
func (d *TypeDef) BranchByLabel(label int) *Branch {
	for _, b := range d.Branches {
		if b.Label == label {
			return b
		}
	}
	return nil
}

// InReserve reports whether v falls into an explicitly disallowed range.
func (d *TypeDef) InReserve(v int) bool {
	for _, r := range d.Reserve {
		if r[0] <= v && v <= r[1] {
			return true
		}
	}
	return false
}

// MaxTag is the highest field tag declared on a message.
func (d *TypeDef) MaxTag() int {
	m := 0
	for _, f := range d.Fields {
		if f.Tag > m {
			m = f.Tag
		}
	}
	for _, r := range d.Reserve {
		if r[1] > m {
			m = r[1]
		}
	}
	return m
}

// MaxLabel is the highest union branch label.
func (d *TypeDef) MaxLabel() int {
	m := 0
	for _, b := range d.Branches {
		if b.Label > m {
			m = b.Label
		}
	}
	for _, r := range d.Reserve {
		if r[1] > m {
			m = r[1]
		}
	}
	return m
}

// MaxLenBound returns the largest length upper bound reachable from the
// schema. Lower bounds are considered too so a schema whose only bounded
// fields are fixed-len scalars (lo == hi == 1) still yields a non-empty
// length alphabet.
func (s *Schema) MaxLenBound() int {
	m := 0
	for _, d := range s.Order {
		for _, f := range d.Fields {
			if f.MaxLen > m {
				m = f.MaxLen
			}
			if f.MinLen > m {
				m = f.MinLen
			}
		}
		for _, b := range d.Branches {
			if b.MaxLen > m {
				m = b.MaxLen
			}
			if b.MinLen > m {
				m = b.MinLen
			}
		}
	}
	return m
}

// MaxRequire returns the strongest trust requirement in the graph.
func (s *Schema) MaxRequire() int {
	m := 0
	for _, d := range s.Order {
		if d.Require > m {
			m = d.Require
		}
	}
	return m
}

// Resolve wires textual type references to declarations and validates the
// graph. Cycles are legal and left as pointer cycles.
func (s *Schema) Resolve() error {
	if s.Root == nil {
		if len(s.Order) == 0 {
			return &SchemaError{Reason: "schema declares no root message"}
		}
		s.Root = s.Order[0]
	}
	if s.Root.Kind != KMessage {
		return &SchemaError{Reason: "root " + s.Root.Name + " must be a message"}
	}
	seen := map[string]bool{}
	for i, d := range s.Order {
		if d.Name == "" {
			return &SchemaError{Reason: "anonymous declaration"}
		}
		if seen[d.Name] {
			return &SchemaError{Reason: "duplicate declaration " + d.Name}
		}
		seen[d.Name] = true
		d.index = i
		if err := d.validate(s); err != nil {
			return err
		}
	}
	for _, d := range s.Order {
		for _, f := range d.Fields {
			if IsBuiltin(f.Type) {
				if f.Type == BuiltinStr && f.MaxLen == 0 && f.MinLen == 0 {
					return &SchemaError{Path: d.Name + "." + f.Name, Reason: "str field needs len bounds"}
				}
				continue
			}
			ref, ok := s.Defs[f.Type]
			if !ok {
				return &SchemaError{Path: d.Name + "." + f.Name, Reason: "unknown type " + f.Type}
			}
			f.ref = ref
		}
		for _, b := range d.Branches {
			if IsBuiltin(b.Type) {
				continue
			}
			ref, ok := s.Defs[b.Type]
			if !ok {
				return &SchemaError{Path: d.Name + "#" + b.Name, Reason: "unknown type " + b.Type}
			}
			b.ref = ref
		}
	}
	return nil
}

func (d *TypeDef) validate(s *Schema) error {
	switch d.Kind {
	case KMessage:
		tags := map[int]string{}
		for _, f := range d.Fields {
			if f.Tag <= 0 {
				return &SchemaError{Path: d.Name, Reason: "field tag must be positive"}
			}
			if prev, ok := tags[f.Tag]; ok {
				return &SchemaError{Path: d.Name, Reason: "duplicate tag " + itoa(f.Tag) + " (" + prev + ", " + f.Name + ")"}
			}
			tags[f.Tag] = f.Name
			if d.InReserve(f.Tag) {
				return &SchemaError{Path: d.Name + "." + f.Name, Reason: "tag sits in disallowed extension zone"}
			}
			if f.Type != BuiltinI32 && f.Type != BuiltinBool {
				if f.MinLen < 0 || f.MaxLen < f.MinLen {
					return &SchemaError{Path: d.Name + "." + f.Name, Reason: "bad len bounds"}
				}
			}
		}
	case KUnion:
		if len(d.Branches) == 0 {
			return &SchemaError{Path: d.Name, Reason: "union declares no branches"}
		}
		labels := map[int]bool{}
		names := map[string]int{}
		for _, b := range d.Branches {
			if b.Label <= 0 {
				return &SchemaError{Path: d.Name, Reason: "branch label must be positive"}
			}
			if labels[b.Label] {
				return &SchemaError{Path: d.Name, Reason: "duplicate label " + itoa(b.Label)}
			}
			labels[b.Label] = true
			if d.InReserve(b.Label) {
				return &SchemaError{Path: d.Name + "#" + b.Name, Reason: "label sits in disallowed extension zone"}
			}
			names[b.Name]++ // colliding names are legal; labels alone dispatch
		}
	default:
		return &SchemaError{Reason: "declaration " + d.Name + " has unsupported kind"}
	}
	for _, r := range d.Reserve {
		if r[0] <= 0 || r[1] < r[0] {
			return &SchemaError{Path: d.Name, Reason: "bad reserve range"}
		}
	}
	if d.Require < 0 {
		return &SchemaError{Path: d.Name, Reason: "negative require level"}
	}
	return nil
}

// SchemaError describes a malformed schema rather than a rejected sequence.
type SchemaError struct {
	Path   string
	Reason string
}

func (e *SchemaError) Error() string {
	if e.Path == "" {
		return "schema error: " + e.Reason
	}
	return "schema error at " + e.Path + ": " + e.Reason
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
