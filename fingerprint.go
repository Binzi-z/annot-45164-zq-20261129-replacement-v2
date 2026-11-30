package fixture

import (
	"hash/fnv"
	"sort"
	"strconv"
	"strings"
)

// Fingerprint is a canonical semantic hash of one declaration. Two
// declarations with equal fingerprints accept exactly the same symbol
// sequences; the recursion is depth-truncated so cyclic graphs still
// terminate, and structural reordering (field order, branch order) is
// normalized away because members are sorted before hashing.
type Fingerprint struct {
	Name string
	Hash uint64
	Text string // canonical, human-readable rendering behind the hash
}

// maxFingerprintDepth bounds the structural walk. A back-edge seen at this
// depth renders as "CYCLE" rather than expanding, which keeps cyclic
// declarations (e.g. linked-list messages) finite and stable.
const maxFingerprintDepth = 32

type fpState struct {
	visiting map[string]int // declaration name -> current recursion depth
}

// FingerprintAll computes one canonical fingerprint per declaration.
func FingerprintAll(s *Schema) map[string]Fingerprint {
	st := &fpState{visiting: map[string]int{}}
	out := make(map[string]Fingerprint, len(s.Order))
	for _, d := range s.Order {
		text := st.render(d, 0)
		h := fnv.New64a()
		_, _ = h.Write([]byte(text))
		out[d.Name] = Fingerprint{Name: d.Name, Hash: h.Sum64(), Text: text}
	}
	return out
}

func (st *fpState) render(d *TypeDef, depth int) string {
	if depth >= maxFingerprintDepth {
		return "CYCLE(" + d.Name + ")"
	}
	if at, ok := st.visiting[d.Name]; ok && at < depth {
		// Back edge into a declaration already on the current walk.
		return "BACK(" + d.Name + ")"
	}
	st.visiting[d.Name] = depth
	defer delete(st.visiting, d.Name)

	switch d.Kind {
	case KMessage:
		return st.renderMessage(d, depth)
	case KUnion:
		return st.renderUnion(d, depth)
	default:
		return "BUILTIN(" + d.Name + ")"
	}
}

func (st *fpState) renderMessage(d *TypeDef, depth int) string {
	var b strings.Builder
	b.WriteString("msg{req=")
	b.WriteString(strconv.Itoa(d.Require))
	b.WriteString(";fields=[")
	fields := append([]*Field(nil), d.Fields...)
	sort.Slice(fields, func(i, j int) bool { return fields[i].Tag < fields[j].Tag })
	for i, f := range fields {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString("f(tag=")
		b.WriteString(strconv.Itoa(f.Tag))
		b.WriteString(",name=")
		b.WriteString(f.Name)
		b.WriteString(",type=")
		b.WriteString(st.renderType(f.Type, f.ref, depth+1))
		b.WriteString(",len=")
		b.WriteString(strconv.Itoa(f.MinLen))
		b.WriteString("..")
		b.WriteString(strconv.Itoa(f.MaxLen))
		if f.Optional {
			b.WriteString(",opt")
		}
		b.WriteByte(')')
	}
	b.WriteString("];reserve=[")
	writeRanges(&b, d.Reserve)
	b.WriteString("]}")
	return b.String()
}

func (st *fpState) renderUnion(d *TypeDef, depth int) string {
	var b strings.Builder
	b.WriteString("union{req=")
	b.WriteString(strconv.Itoa(d.Require))
	b.WriteString(";branches=[")
	branches := append([]*Branch(nil), d.Branches...)
	// Labels alone dispatch; sorting by label makes the hash independent of
	// the order colliding-name branches happen to be declared in.
	sort.Slice(branches, func(i, j int) bool { return branches[i].Label < branches[j].Label })
	for i, br := range branches {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString("b(label=")
		b.WriteString(strconv.Itoa(br.Label))
		b.WriteString(",name=")
		b.WriteString(br.Name)
		b.WriteString(",type=")
		b.WriteString(st.renderType(br.Type, br.ref, depth+1))
		b.WriteString(",len=")
		b.WriteString(strconv.Itoa(br.MinLen))
		b.WriteString("..")
		b.WriteString(strconv.Itoa(br.MaxLen))
		b.WriteByte(')')
	}
	b.WriteString("];reserve=[")
	writeRanges(&b, d.Reserve)
	b.WriteString("]}")
	return b.String()
}

func (st *fpState) renderType(typeName string, ref *TypeDef, depth int) string {
	if IsBuiltin(typeName) {
		return typeName
	}
	if ref == nil {
		return "unresolved(" + typeName + ")"
	}
	return st.render(ref, depth)
}

func writeRanges(b *strings.Builder, rs [][2]int) {
	sorted := append([][2]int(nil), rs...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i][0] != sorted[j][0] {
			return sorted[i][0] < sorted[j][0]
		}
		return sorted[i][1] < sorted[j][1]
	})
	for i, r := range sorted {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.Itoa(r[0]))
		if r[1] != r[0] {
			b.WriteString("..")
			b.WriteString(strconv.Itoa(r[1]))
		}
	}
}
