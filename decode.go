package fixture

import (
	"fmt"
	"strings"
)

// Frame kinds tracked on the decoder stack. The machine makes every syntactic
// position explicit so the exhaustive engine can snapshot and branch it.
type frameKind int

const (
	fMsg    frameKind = iota // message body; closed by an explicit end symbol
	fUnion                   // one label, one arm; length-delimited, no end
	fLen                     // open field/branch: exactly one len symbol next
	fStr                     // string body: budget TVal symbols
	fScalar                  // i32/bool body: exactly one TVal
	fSkip                    // skipped unknown field: budget inert symbols
)

// unknownLenCap bounds the length of a skipped, undeclared field. It is large
// enough for any offline witness while keeping the state space finite.
const unknownLenCap = 1 << 20

// Length semantics (fully inclusive): a frame opened with "len n" spans
// exactly n symbols of the enclosing stream, counting every nested frame.
// Every bounded frame on the stack charges each consumed symbol, so a frame
// can never read past its declared len. A root message is unbounded and is
// closed by end.
type frame struct {
	kind   frameKind
	def    *TypeDef // message/union declaration; nil for str/scalar/skip/len
	field  *Field   // owning field for fLen and content frames
	branch *Branch  // selected union arm for branch fLen frames
	// Bounds carried by fLen so the next len symbol can be validated.
	lo, hi int
	budget int // declared frame length; -1 means unbounded (root message)
	used   int
	phase  int // fUnion: 0 = awaiting label, 1 = arm dispatched
	seen   map[int]bool
	path   string
}

// Decoder is a streaming, snapshotable acceptor for abstract symbols.
type Decoder struct {
	schema *Schema
	active int // asserted trusted-source level, monotone non-decreasing
	stack  []*frame
	err    *DecodeError
}

// DecodeError explains why a symbol sequence was rejected.
type DecodeError struct {
	Path   string
	Reason string
}

func (e *DecodeError) Error() string {
	if e.Path == "" {
		return "rejected: " + e.Reason
	}
	return "rejected at " + e.Path + ": " + e.Reason
}

// NewDecoder starts an acceptor for one complete root message.
func NewDecoder(s *Schema) *Decoder {
	d := &Decoder{schema: s, active: 0}
	d.push(&frame{kind: fMsg, def: s.Root, budget: -1, path: s.Root.Name})
	return d
}

func (d *Decoder) push(f *frame) {
	if f.seen == nil && f.kind == fMsg {
		f.seen = map[int]bool{}
	}
	d.stack = append(d.stack, f)
}

func (d *Decoder) top() *frame {
	if len(d.stack) == 0 {
		return nil
	}
	return d.stack[len(d.stack)-1]
}

func (d *Decoder) fail(path, reason string) error {
	d.err = &DecodeError{Path: path, Reason: reason}
	return d.err
}

// Failed reports whether the acceptor has already rejected the sequence.
func (d *Decoder) Failed() bool { return d.err != nil }

// Accepted reports whether the root message closed cleanly, every non-optional
// field was supplied, and no symbol remains.
func (d *Decoder) Accepted() bool {
	return d.err == nil && len(d.stack) == 0
}

// Snapshot is a value copy of the acceptor state.
type Snapshot struct {
	active int
	stack  []frameSnap
	err    string
}

type frameSnap struct {
	kind        frameKind
	defIndex    int
	fieldTag    int
	branchLabel int
	lo, hi      int
	budget      int
	used        int
	phase       int
	seen        []int
	path        string
}

// Save captures the full acceptor state.
func (d *Decoder) Save() Snapshot {
	sn := Snapshot{active: d.active}
	if d.err != nil {
		sn.err = d.err.Error()
	}
	for _, f := range d.stack {
		fs := frameSnap{
			kind: f.kind, lo: f.lo, hi: f.hi, budget: f.budget,
			used: f.used, phase: f.phase, path: f.path,
		}
		if f.def != nil {
			fs.defIndex = f.def.index
		}
		if f.field != nil {
			fs.fieldTag = f.field.Tag
		}
		if f.branch != nil {
			fs.branchLabel = f.branch.Label
		}
		for t := range f.seen {
			fs.seen = append(fs.seen, t)
		}
		sn.stack = append(sn.stack, fs)
	}
	return sn
}

// Key renders a canonical state key: equal keys mean identical continuations.
func (s Snapshot) Key() string {
	var b strings.Builder
	fmt.Fprintf(&b, "a%d|", s.active)
	if s.err != "" {
		b.WriteByte('E')
		return b.String()
	}
	for i, f := range s.stack {
		if i > 0 {
			b.WriteByte(';')
		}
		fmt.Fprintf(&b, "%d:d%d:t%d:b%d:%d-%d:%d/%d:ph%d:%s", f.kind, f.defIndex,
			f.fieldTag, f.branchLabel, f.lo, f.hi, f.used, f.budget, f.phase, f.path)
		seen := append([]int(nil), f.seen...)
		for x := 0; x < len(seen); x++ {
			for y := x + 1; y < len(seen); y++ {
				if seen[y] < seen[x] {
					seen[x], seen[y] = seen[y], seen[x]
				}
			}
		}
		for _, t := range seen {
			fmt.Fprintf(&b, ",%d", t)
		}
	}
	return b.String()
}

// Restore puts the acceptor back into a previously saved state.
func (d *Decoder) Restore(sn Snapshot) {
	d.active = sn.active
	d.stack = d.stack[:0]
	if sn.err != "" {
		d.err = &DecodeError{Reason: sn.err}
		return
	}
	d.err = nil
	for _, fs := range sn.stack {
		f := &frame{kind: fs.kind, lo: fs.lo, hi: fs.hi, budget: fs.budget,
			used: fs.used, phase: fs.phase, path: fs.path, seen: map[int]bool{}}
		if fs.defIndex >= 0 && fs.defIndex < len(d.schema.Order) {
			f.def = d.schema.Order[fs.defIndex]
		}
		if f.def != nil && fs.fieldTag != 0 {
			f.field = f.def.FieldByTag(fs.fieldTag)
			if f.field == nil {
				f.field = d.findField(fs.fieldTag)
			}
		}
		if f.def != nil && fs.branchLabel != 0 {
			f.branch = f.def.BranchByLabel(fs.branchLabel)
		}
		for _, t := range fs.seen {
			f.seen[t] = true
		}
		d.stack = append(d.stack, f)
	}
}

func (d *Decoder) findField(tag int) *Field {
	for _, def := range d.schema.Order {
		if f := def.FieldByTag(tag); f != nil {
			return f
		}
	}
	return nil
}

// Step feeds one abstract symbol. An error permanently rejects the sequence.
func (d *Decoder) Step(t Token) error {
	if d.err != nil {
		return d.err
	}
	top := d.top()
	if top == nil {
		return d.fail("", "symbol after closed message")
	}
	var err error
	switch top.kind {
	case fSkip:
		// Every symbol inside a skipped unknown field is inert, and the frame
		// closes at its declared budget. A tag appearing here can never be
		// inherited by the enclosing message: this is the truncation rule.
	case fScalar:
		if t.Kind != TVal {
			return d.fail(top.path, "scalar frame accepts only val symbols")
		}
	case fStr:
		if t.Kind != TVal {
			return d.fail(top.path, "string frame accepts only val symbols")
		}
	case fLen:
		// stepLen counts the len symbol against its ancestors before it
		// replaces the open frame with the announced content frame.
		if err = d.stepLen(top, t); err != nil {
			return err
		}
		d.normalize()
		return nil
	case fUnion:
		// stepUnion counts the label before arming the branch.
		if err = d.stepUnion(top, t); err != nil {
			return err
		}
		d.normalize()
		return nil
	case fMsg:
		// stepMessage counts tag/src/end before pushing or closing.
		if err = d.stepMessage(top, t); err != nil {
			return err
		}
		d.normalize()
		return nil
	default:
		return d.fail(top.path, "unknown frame state")
	}
	if err := d.count(top); err != nil {
		return err
	}
	d.normalize()
	return nil
}

// count charges one consumed symbol to every bounded frame on the stack.
func (d *Decoder) count(_ *frame) error {
	for _, f := range d.stack {
		if f.budget < 0 {
			continue
		}
		f.used++
		if f.used > f.budget {
			return d.fail(f.path, "frame exceeds declared len "+itoa(f.budget))
		}
	}
	return nil
}

// countAncestors charges one symbol to every bounded frame strictly above the
// top. The len prefix announcing a frame belongs to the enclosing stream, so
// it must never be counted toward the content frame it introduces.
func (d *Decoder) countAncestors() error {
	for i := 0; i < len(d.stack)-1; i++ {
		f := d.stack[i]
		if f.budget < 0 {
			continue
		}
		f.used++
		if f.used > f.budget {
			return d.fail(f.path, "frame exceeds declared len "+itoa(f.budget))
		}
	}
	return nil
}

// normalize auto-closes length-delimited frames that reached their budget.
// Messages are excluded: they always require an explicit end symbol.
func (d *Decoder) normalize() {
	for len(d.stack) > 0 {
		top := d.top()
		if top.budget < 0 || top.used < top.budget {
			return
		}
		if top.kind == fMsg || top.kind == fLen {
			return
		}
		d.stack = d.stack[:len(d.stack)-1]
	}
}

func (d *Decoder) stepMessage(m *frame, t Token) error {
	switch t.Kind {
	case TEnd:
		if m.budget >= 0 && m.used+1 != m.budget {
			return d.fail(m.path, fmt.Sprintf("end at len %d, frame declared %d", m.used+1, m.budget))
		}
		// The declaration's own minimum source must be met. The level is
		// monotone, so the value at close is the strongest level asserted.
		if d.active < m.def.Require {
			return d.fail(m.path, fmt.Sprintf("source level %d below required %d for %s",
				d.active, m.def.Require, m.def.Name))
		}
		if miss := d.requiredPresent(m); miss != nil {
			return d.fail(miss.path, "missing non-optional field "+miss.field.Name)
		}
		if err := d.count(m); err != nil {
			return err
		}
		d.stack = d.stack[:len(d.stack)-1]
		return nil
	case TSrc:
		if t.Val < d.active {
			return d.fail(m.path, fmt.Sprintf("trust level downgraded %d -> %d", d.active, t.Val))
		}
		d.active = t.Val
		return d.count(m)
	case TTag:
		if err := d.count(m); err != nil {
			return err
		}
		return d.openField(m, t.Val)
	default:
		return d.fail(m.path, "unexpected "+t.String()+" in message body")
	}
}

func (d *Decoder) openField(m *frame, tag int) error {
	def := m.def
	if def.InReserve(tag) {
		return d.fail(m.path, "tag "+itoa(tag)+" hits explicitly disallowed extension zone")
	}
	if m.seen[tag] {
		return d.fail(m.path, "duplicate tag "+itoa(tag))
	}
	f := def.FieldByTag(tag)
	if f == nil {
		// Unknown field: len next, then an inert skip region of that size.
		// An undeclared tag carries no schema bound, so its len is accepted up
		// to a large offline cap rather than the largest declared field bound.
		d.push(&frame{kind: fLen, lo: 0, hi: unknownLenCap,
			path: m.path + ".tag" + itoa(tag) + "(unknown).len"})
		return nil
	}
	m.seen[tag] = true
	path := m.path + "." + f.Name
	if f.ref != nil {
		if err := d.checkTrust(path, f.ref); err != nil {
			return err
		}
	}
	d.push(&frame{kind: fLen, field: f, lo: f.MinLen, hi: f.MaxLen, path: path + ".len"})
	return nil
}

// checkTrust enforces the transitive minimum trusted-source requirement: the
// level asserted before opening the frame must cover the declaration's
// require level wherever that declaration sits in the type graph.
func (d *Decoder) checkTrust(path string, def *TypeDef) error {
	if d.active < def.Require {
		return d.fail(path, fmt.Sprintf("source level %d below required %d", d.active, def.Require))
	}
	return nil
}

func (d *Decoder) stepLen(lf *frame, t Token) error {
	if t.Kind != TLen {
		return d.fail(lf.path, "expected len symbol, got "+t.String())
	}
	n := t.Val
	if n < lf.lo || n > lf.hi {
		return d.fail(lf.path, fmt.Sprintf("len %d outside bounds %d..%d", n, lf.lo, lf.hi))
	}
	// The len symbol lives in the enclosing stream, never in the new frame.
	if err := d.countAncestors(); err != nil {
		return err
	}
	d.stack = d.stack[:len(d.stack)-1]
	path := strings.TrimSuffix(lf.path, ".len")
	if lf.branch != nil {
		return d.pushBranchContent(lf, n, path)
	}
	if lf.field == nil {
		d.push(&frame{kind: fSkip, budget: n, used: 0, path: path})
		return nil
	}
	return d.pushFieldContent(lf.field, n, path)
}

func (d *Decoder) pushFieldContent(f *Field, n int, path string) error {
	switch f.Type {
	case BuiltinI32, BuiltinBool:
		if n != 1 {
			return d.fail(path, "scalar field len must be 1")
		}
		d.push(&frame{kind: fScalar, field: f, budget: 1, path: path + ".val"})
	case BuiltinStr:
		d.push(&frame{kind: fStr, field: f, budget: n, path: path})
	default:
		ref := f.ref
		if ref.Kind == KUnion {
			d.push(&frame{kind: fUnion, def: ref, field: f, budget: n, path: path})
		} else {
			d.push(&frame{kind: fMsg, def: ref, field: f, budget: n, path: path})
		}
	}
	return nil
}

func (d *Decoder) pushBranchContent(lf *frame, n int, path string) error {
	b := lf.branch
	switch b.Type {
	case BuiltinI32, BuiltinBool:
		if n != 1 {
			return d.fail(path, "scalar branch len must be 1")
		}
		d.push(&frame{kind: fScalar, field: lf.field, branch: b, budget: 1, path: path + ".val"})
	case BuiltinStr:
		d.push(&frame{kind: fStr, field: lf.field, branch: b, budget: n, path: path})
	default:
		ref := b.ref
		if ref.Kind == KUnion {
			d.push(&frame{kind: fUnion, def: ref, field: lf.field, branch: b, budget: n, path: path})
		} else {
			d.push(&frame{kind: fMsg, def: ref, field: lf.field, branch: b, budget: n, path: path})
		}
	}
	return nil
}

func (d *Decoder) stepUnion(u *frame, t Token) error {
	if u.phase == 1 {
		// The arm already finished but the frame still has budget left: the
		// remaining symbols would be trailing content, not a second branch.
		return d.fail(u.path, "trailing symbols inside union frame")
	}
	if t.Kind != TLabel {
		return d.fail(u.path, "union wants label, got "+t.String())
	}
	def := u.def
	if def.InReserve(t.Val) {
		return d.fail(u.path, "label "+itoa(t.Val)+" hits explicitly disallowed extension zone")
	}
	b := def.BranchByLabel(t.Val)
	if b == nil {
		return d.fail(u.path, "unknown union label "+itoa(t.Val))
	}
	if b.ref != nil {
		if err := d.checkTrust(u.path+"#"+b.Name, b.ref); err != nil {
			return err
		}
	}
	// Same label dispatches purely by number; colliding branch names on
	// other labels do not affect this choice. The arm now reads its len.
	u.phase = 1
	if err := d.count(u); err != nil {
		return err
	}
	d.push(&frame{kind: fLen, branch: b, field: u.field,
		lo: b.MinLen, hi: b.MaxLen, path: u.path + "#" + b.Name + ".len"})
	return nil
}

func (d *Decoder) requiredPresent(m *frame) *missingField {
	for _, f := range m.def.Fields {
		if !f.Optional && !m.seen[f.Tag] {
			return &missingField{field: f, path: m.path + "." + f.Name}
		}
	}
	return nil
}

type missingField struct {
	field *Field
	path  string
}
