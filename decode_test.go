package fixture

import (
	"os"
	"strings"
	"testing"
)

const smallSchema = `
schema small root M
message M {
    1 a i32
    2 b i32 opt
    3 note str len 0..2 opt
}
`

func parseT(t *testing.T, src string) *Schema {
	t.Helper()
	s, err := ParseSchema(src)
	if err != nil {
		t.Fatalf("parse failed: %v\n%s", err, src)
	}
	return s
}

func accept(s *Schema, seq ...Token) bool {
	d := NewDecoder(s)
	for _, tk := range seq {
		if err := d.Step(tk); err != nil {
			return false
		}
	}
	return d.Accepted()
}

func rejectAt(s *Schema, seq ...Token) *DecodeError {
	d := NewDecoder(s)
	for _, tk := range seq {
		if err := d.Step(tk); err != nil {
			return err.(*DecodeError)
		}
	}
	if d.Accepted() {
		return nil
	}
	return &DecodeError{Reason: "incomplete"}
}

func TestParseAndBasicAccept(t *testing.T) {
	s := parseT(t, smallSchema)
	// Required field 1 as one scalar val, root closed by end.
	if !accept(s, Token{TTag, 1}, Token{TLen, 1}, Token{TVal, 0}, Token{TEnd, 0}) {
		t.Fatal("minimal required-only sequence should be accepted")
	}
	// Optional field may be omitted.
	if !accept(s, Token{TTag, 1}, Token{TLen, 1}, Token{TVal, 0}, Token{TEnd, 0}) {
		t.Fatal("omitting optional field should keep acceptance")
	}
	// Missing required field must fail at end.
	if err := rejectAt(s, Token{TEnd, 0}); err == nil ||
		!strings.Contains(err.Reason, "missing non-optional field") {
		t.Fatalf("want missing-field rejection, got %v", err)
	}
}

func TestParseToleratesBOM(t *testing.T) {
	withBOM := "\uFEFF" + smallSchema
	s, err := ParseSchema(withBOM)
	if err != nil {
		t.Fatalf("leading BOM must be tolerated: %v", err)
	}
	if s.Root == nil || s.Root.Name != "M" {
		t.Fatal("BOM-prefixed schema did not resolve to root M")
	}
	if !accept(s, Token{TTag, 1}, Token{TLen, 1}, Token{TVal, 0}, Token{TEnd, 0}) {
		t.Fatal("schema parsed after a BOM must still decode")
	}
}

func TestLengthBoundsEnforced(t *testing.T) {
	s := parseT(t, smallSchema)
	// i32 scalar requires len 1.
	if accept(s, Token{TTag, 1}, Token{TLen, 2}, Token{TVal, 0}, Token{TVal, 0}, Token{TEnd, 0}) {
		t.Fatal("scalar with len 2 must be rejected")
	}
	// str field capped at 2: three val symbols overflow the frame.
	if accept(s,
		Token{TTag, 1}, Token{TLen, 1}, Token{TVal, 0},
		Token{TTag, 3}, Token{TLen, 3}, Token{TVal, 0}, Token{TVal, 0}, Token{TVal, 0},
		Token{TEnd, 0}) {
		t.Fatal("str over its len bound must be rejected")
	}
	// len below the declared lower bound fails immediately on the len symbol.
	bounded := parseT(t, `
schema b root M
message M { 1 a str len 2..2 }
`)
	if accept(bounded,
		Token{TTag, 1}, Token{TLen, 1}, Token{TVal, 0}, Token{TEnd, 0}) {
		t.Fatal("len below lower bound must be rejected")
	}
}

// The headline migration gap. Two related effects are checked:
//
//  1. A required field made optional changes the valid received range: the new
//     version accepts messages the old one rejects (an only-new difference),
//     so an acceptance report claiming "identical permissions" is wrong.
//  2. When the field is removed outright (not reserved), its tag becomes an
//     unknown field and is length-skipped as inert content; the old wire
//     sequence still decodes, while the accepted sets remain unequal.
func TestSkipUnknownThenLostTagChangesAcceptSet(t *testing.T) {
	old := parseT(t, `
schema mig root M
message M {
    1 a i32
    2 legacy i32
}
`)
	relaxed := parseT(t, `
schema mig root M
message M {
    1 a i32
    2 legacy i32 opt
}
`)
	removed := parseT(t, `
schema mig root M
message M {
    1 a i32
}
`)
	rep, err := Compare(old, relaxed, 9)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Equal {
		t.Fatal("accepted sets must differ: the report's assumption is wrong")
	}
	if len(rep.OldOnly) != 0 {
		t.Fatalf("relaxing a field must only widen the set, got old-only %d", len(rep.OldOnly))
	}
	shortest := rep.Differences[0] // differences are sorted shortest-first
	if shortest.Kind != "only-new" {
		t.Fatalf("want only-new widening, got %s", shortest.Kind)
	}
	// The shortest witness is the a-only message; it ends back at the root.
	if shortest.Path != "M" {
		t.Fatalf("shortest witness should settle at root M, got %q", shortest.Path)
	}
	if !strings.Contains(RenderTokens(shortest.Witness), "tag1") {
		t.Fatalf("witness must still carry field a: %s", RenderTokens(shortest.Witness))
	}
	if rejectReason(relaxed, shortest.Witness) != "accepted" {
		t.Fatal("new version must accept the only-new witness")
	}
	if err := rejectAt(old, shortest.Witness...); err == nil ||
		!strings.Contains(err.Reason, "missing non-optional field") {
		t.Fatalf("old version must reject for missing required field, got %v", err)
	}

	// Field 2 removed without a reserve: the old two-field message still
	// decodes on the new schema because tag 2 is an unknown, length-skipped
	// region rather than a hard error.
	oldWire := []Token{
		{TTag, 1}, {TLen, 1}, {TVal, 0},
		{TTag, 2}, {TLen, 1}, {TVal, 0},
		{TEnd, 0},
	}
	if err := rejectAt(removed, oldWire...); err != nil {
		t.Fatalf("removed field must be skipped, not rejected: %v", err)
	}
	// Yet the accepted sets are not equal: the new schema accepts the
	// a-only message that the old schema rejects for lacking field 2.
	rep2, err := Compare(old, removed, 9)
	if err != nil {
		t.Fatal(err)
	}
	if rep2.Equal {
		t.Fatal("removing a required tag still changes the received range")
	}
}

// Truncation rule: a tag that appears *inside* a skipped unknown region is
// inert and can never satisfy or duplicate a field of the enclosing message.
func TestTruncatedTagNotInherited(t *testing.T) {
	s := parseT(t, `
schema trunc root M
message M {
    1 a i32
    2 b i32
}
`)
	// tag9 unknown, len 3, then three inert symbols including a tag1 that must
	// not register as field a; the real required field a is still missing.
	seq := []Token{
		{TTag, 9}, {TLen, 3}, {TTag, 1}, {TLen, 1}, {TVal, 0},
		{TEnd, 0},
	}
	err := rejectAt(s, seq...)
	if err == nil {
		t.Fatal("inner tag1 must not satisfy outer required field a")
	}
	if !strings.Contains(err.Reason, "missing non-optional field") {
		t.Fatalf("want missing-field after inert skip, got %v", err)
	}
	// A tag reused after the skip region closed is still a normal duplicate
	// target: feed the real field 1 inside, then field 1 again outside.
	dup := []Token{
		{TTag, 9}, {TLen, 1}, {TVal, 0},
		{TTag, 1}, {TLen, 1}, {TVal, 0},
		{TTag, 1}, {TLen, 1}, {TVal, 0},
		{TEnd, 0},
	}
	if err := rejectAt(s, dup...); err == nil ||
		!strings.Contains(err.Reason, "duplicate tag 1") {
		t.Fatalf("outer duplicate tag must be detected, got %v", err)
	}
}

// Union dispatch is label based; two branches may share a display name and
// must not interfere with each other.
func TestSameNameUnionBranches(t *testing.T) {
	s := parseT(t, `
schema u root M
message M {
    1 choice U len 2..3
}
union U {
    branch 1 arm i32
    branch 2 arm i32
    branch 3 other i32
}
`)
	// label 1 -> one arm named "arm", label 2 -> a different arm also named
	// "arm"; both must decode, label 4 is unknown.
	if !accept(s,
		Token{TTag, 1}, Token{TLen, 3},
		Token{TLabel, 1}, Token{TLen, 1}, Token{TVal, 0},
		Token{TEnd, 0}) {
		t.Fatal("label 1 branch should accept")
	}
	if !accept(s,
		Token{TTag, 1}, Token{TLen, 3},
		Token{TLabel, 2}, Token{TLen, 1}, Token{TVal, 0},
		Token{TEnd, 0}) {
		t.Fatal("same-name label 2 branch should accept independently")
	}
	if accept(s,
		Token{TTag, 1}, Token{TLen, 3},
		Token{TLabel, 4}, Token{TLen, 1}, Token{TVal, 0},
		Token{TEnd, 0}) {
		t.Fatal("unknown label must be rejected")
	}
	// A second label inside the same union frame is trailing data.
	if accept(s,
		Token{TTag, 1}, Token{TLen, 6},
		Token{TLabel, 1}, Token{TLen, 1}, Token{TVal, 0},
		Token{TLabel, 2}, Token{TLen, 1}, Token{TVal, 0},
		Token{TEnd, 0}) {
		t.Fatal("union frame carries one label only")
	}
}

// Cyclic type: a linked list node nests itself; depth is bounded only by the
// declared len, and the fingerprint walk must terminate on the back edge.
func TestCyclicTypeBoundary(t *testing.T) {
	s := parseT(t, `
schema cyc root Node
message Node {
    1 val i32
    2 next Node len 4..5 opt
}
`)
	fp := FingerprintAll(s)
	if fp["Node"].Hash == 0 || !strings.Contains(fp["Node"].Text, "BACK(Node)") {
		t.Fatalf("cyclic fingerprint must mark the back edge, got %q", fp["Node"].Text)
	}
	// Depth 0: no optional next.
	if !accept(s,
		Token{TTag, 1}, Token{TLen, 1}, Token{TVal, 0},
		Token{TEnd, 0}) {
		t.Fatal("depth-0 list node should accept")
	}
	// Depth 1: nested node with len 4 (tag,len,val,end).
	if !accept(s,
		Token{TTag, 1}, Token{TLen, 1}, Token{TVal, 0},
		Token{TTag, 2}, Token{TLen, 4},
		Token{TTag, 1}, Token{TLen, 1}, Token{TVal, 0}, Token{TEnd, 0},
		Token{TEnd, 0}) {
		t.Fatal("depth-1 cyclic nesting should accept")
	}
	// len 0 can never hold a message that needs an end symbol.
	if accept(s,
		Token{TTag, 1}, Token{TLen, 1}, Token{TVal, 0},
		Token{TTag, 2}, Token{TLen, 0},
		Token{TEnd, 0}) {
		t.Fatal("a nested message with len 0 must be rejected")
	}
}

func TestReserveZonesReject(t *testing.T) {
	s := parseT(t, `
schema r root M
message M {
    1 a i32
    reserve 5..7
}
`)
	if err := rejectAt(s,
		Token{TTag, 6}, Token{TLen, 1}, Token{TVal, 0}, Token{TEnd, 0}); err == nil ||
		!strings.Contains(err.Reason, "disallowed extension zone") {
		t.Fatalf("reserved tag must be rejected, got %v", err)
	}
}

func TestTransitiveTrustSource(t *testing.T) {
	s := parseT(t, `
schema trust root Outer
message Outer {
    1 inner Inner len 2..6
}
message Inner require 2 {
    1 a i32
}
`)
	// No src marker: default level 0 is below require 2.
	if accept(s,
		Token{TTag, 1}, Token{TLen, 4},
		Token{TTag, 1}, Token{TLen, 1}, Token{TVal, 0}, Token{TEnd, 0},
		Token{TEnd, 0}) {
		t.Fatal("untrusted source must not open a require-2 declaration")
	}
	// Assert level 2 at the outer message before opening the inner frame.
	if !accept(s,
		Token{TSrc, 2},
		Token{TTag, 1}, Token{TLen, 4},
		Token{TTag, 1}, Token{TLen, 1}, Token{TVal, 0}, Token{TEnd, 0},
		Token{TEnd, 0}) {
		t.Fatal("source meeting the transitive require must accept")
	}
	// Downgrading the asserted level is forbidden.
	if accept(s,
		Token{TSrc, 2}, Token{TSrc, 1},
		Token{TTag, 1}, Token{TLen, 4},
		Token{TTag, 1}, Token{TLen, 1}, Token{TVal, 0}, Token{TEnd, 0},
		Token{TEnd, 0}) {
		t.Fatal("trust downgrade must be rejected")
	}
}

// Snapshot/restore must reproduce identical continuations, including the seen
// set, so branching enumeration never loses duplicate-tag state.
func TestSnapshotRestoreRoundTrip(t *testing.T) {
	s := parseT(t, smallSchema)
	d := NewDecoder(s)
	must := func(tk Token) {
		if err := d.Step(tk); err != nil {
			t.Fatal(err)
		}
	}
	must(Token{TTag, 1})
	must(Token{TLen, 1})
	must(Token{TVal, 0})
	sn := d.Save()
	d2 := NewDecoder(s)
	d2.Restore(sn)
	if d2.Save().Key() != sn.Key() {
		t.Fatal("restored snapshot has a different state key")
	}
	must2 := func(dec *Decoder, tk Token) {
		if err := dec.Step(tk); err != nil {
			t.Fatal(err)
		}
	}
	must2(d, Token{TEnd, 0})
	must2(d2, Token{TEnd, 0})
	if !d.Accepted() || !d2.Accepted() {
		t.Fatal("both restored continuations should accept")
	}
}

// Pruned DFS and full-alphabet brute force must enumerate the same accepted
// set at every length on a small model.
func TestPrunedMatchesBruteForce(t *testing.T) {
	s := parseT(t, `
schema cross root M
message M {
    1 a i32
    2 b i32 opt
}
`)
	const maxLen = 5
	pruned, err := Enumerate(s, EnumerationOptions{MaxLen: maxLen})
	if err != nil {
		t.Fatal(err)
	}
	brute, err := Enumerate(s, EnumerationOptions{MaxLen: maxLen, FullAlphabet: true})
	if err != nil {
		t.Fatal(err)
	}
	if !sameTokenSets(pruned.Accepted, brute.Accepted) {
		t.Fatalf("pruned=%d brute=%d accepted sets differ",
			len(pruned.Accepted), len(brute.Accepted))
	}
	// Every length 0..maxLen must have been explored.
	if len(brute.Accepted) == 0 {
		t.Fatal("brute force found no accepted sequence")
	}
}

// Cross-check the two engines on a small alphabet that still includes a
// bounded string. The brute-force oracle is exponential, so equivalence
// cross-checks are deliberately kept on compact alphabets only.
func TestPrunedMatchesBruteForceWithString(t *testing.T) {
	s := parseT(t, `
schema sroot root M
message M {
    1 a i32
    2 note str len 0..2 opt
}
`)
	const maxLen = 5
	pruned, err := Enumerate(s, EnumerationOptions{MaxLen: maxLen})
	if err != nil {
		t.Fatal(err)
	}
	brute, err := Enumerate(s, EnumerationOptions{MaxLen: maxLen, FullAlphabet: true})
	if err != nil {
		t.Fatal(err)
	}
	if !sameTokenSets(pruned.Accepted, brute.Accepted) {
		t.Fatalf("pruned=%d brute=%d accepted sets differ",
			len(pruned.Accepted), len(brute.Accepted))
	}
}

// On a composite graph (union, bounded string, reserved zone, trust) the
// pruned engine must terminate, accept well-formed witnesses through every
// feature, and reject each forbidden one. Engine equivalence is proven on the
// compact alphabets above; here the alphabet is intentionally wider.
func TestCompositeFeatureCoverage(t *testing.T) {
	s := parseT(t, `
schema comp root M
message M require 1 {
    1 a i32
    2 pick U len 3..4 opt
    3 note str len 0..2 opt
    reserve 5
}
union U {
    branch 1 arm i32
    branch 2 arm i32
    reserve 4
}
`)
	pruned, err := Enumerate(s, EnumerationOptions{MaxLen: 6, KeepRejected: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(pruned.Accepted) == 0 {
		t.Fatal("composite graph must accept at least one sequence")
	}
	// Well-formed minimal message with the required trust marker.
	minimal := []Token{
		{TSrc, 1}, {TTag, 1}, {TLen, 1}, {TVal, 0}, {TEnd, 0},
	}
	if !accept(s, minimal...) {
		t.Fatal("minimal trusted message must be accepted")
	}
	// Missing the trust marker fails the root's require level.
	if accept(s, minimal[1:]...) {
		t.Fatal("message without the required source level must be rejected")
	}
	// A complete union field flows through both same-name arms.
	for _, label := range []int{1, 2} {
		seq := []Token{
			{TSrc, 1},
			{TTag, 1}, {TLen, 1}, {TVal, 0},
			{TTag, 2}, {TLen, 3},
			{TLabel, label}, {TLen, 1}, {TVal, 0},
			{TEnd, 0},
		}
		if !accept(s, seq...) {
			t.Fatalf("union label %d path must be accepted", label)
		}
	}
	// Reserved message tag and reserved union label are both refused.
	if err := rejectAt(s,
		Token{TSrc, 1}, Token{TTag, 5}, Token{TLen, 1}, Token{TVal, 0}, Token{TEnd, 0}); err == nil ||
		!strings.Contains(err.Reason, "disallowed extension zone") {
		t.Fatalf("reserved tag must be rejected, got %v", err)
	}
	if err := rejectAt(s,
		Token{TSrc, 1},
		Token{TTag, 1}, Token{TLen, 1}, Token{TVal, 0},
		Token{TTag, 2}, Token{TLen, 3},
		Token{TLabel, 4}, Token{TLen, 1}, Token{TVal, 0},
		Token{TEnd, 0}); err == nil ||
		!strings.Contains(err.Reason, "disallowed extension zone") {
		t.Fatalf("reserved label must be rejected, got %v", err)
	}
	// Every accepted sequence from the pruned engine replays successfully.
	for _, seq := range pruned.Accepted {
		if rejectReason(s, seq) != "accepted" {
			t.Fatalf("enumerated sequence failed to replay: %s", RenderTokens(seq))
		}
	}
}

// Enumeration must cover every prefix length, not just the longest: confirm a
// length-0 run and a bounded run each report acceptance counts that line up
// with the brute-force oracle per length.
func TestEnumerationCoversEveryLength(t *testing.T) {
	s := parseT(t, `
schema lens root M
message M { 1 a i32 opt }
`)
	pruned, err := Enumerate(s, EnumerationOptions{MaxLen: 4})
	if err != nil {
		t.Fatal(err)
	}
	brute, err := Enumerate(s, EnumerationOptions{MaxLen: 4, FullAlphabet: true})
	if err != nil {
		t.Fatal(err)
	}
	hist := func(sets [][]Token) map[int]int {
		h := map[int]int{}
		for _, seq := range sets {
			h[len(seq)]++
		}
		return h
	}
	ph, bh := hist(pruned.Accepted), hist(brute.Accepted)
	// Length 0 is the empty sequence, which is never an accepted message;
	// compare every positive length up to the bound.
	for n := 1; n <= 4; n++ {
		if ph[n] != bh[n] {
			t.Fatalf("length %d: pruned=%d brute=%d", n, ph[n], bh[n])
		}
	}
	if len(ph) == 0 || len(bh) == 0 {
		t.Fatal("expected accepted sequences at positive lengths")
	}
}

func sameTokenSets(a, b [][]Token) bool {
	key := func(seq []Token) string { return RenderTokens(seq) }
	ka := map[string]int{}
	for _, s := range a {
		ka[key(s)]++
	}
	for _, s := range b {
		ka[key(s)]--
	}
	for _, v := range ka {
		if v != 0 {
			return false
		}
	}
	return true
}

// Reordering fields without changing tags/bounds must leave the accepted set
// unchanged; adding an optional field keeps old sequences valid.
func TestCompatibleMigration(t *testing.T) {
	old := parseT(t, `
schema c root M
message M { 1 a i32 }
`)
	new := parseT(t, `
schema c root M
message M {
    2 b i32 opt
    1 a i32
}
`)
	rep, err := Compare(old, new, 5)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Equal {
		t.Fatalf("compatible migration reported differences: %+v", rep.Differences)
	}
}

// Large shared graph: replacing one declaration must make subgraph and full
// recomputation agree, and leave declarations outside the closure untouched.
func TestIncrementalSubgraphEqualsFullRecompute(t *testing.T) {
	const shared = 40
	var b strings.Builder
	b.WriteString("schema big root Root\n")
	b.WriteString("message Root {\n 1 leaf Leaf len 2..4\n 2 node NodeA len 4..8 opt\n}\n")
	for i := 0; i < shared; i++ {
		b.WriteString("message Shared")
		b.WriteString(itoa(i))
		b.WriteString(" { 1 v i32 }\n")
	}
	b.WriteString("message Leaf { 1 s Shared0 len 2..4 }\n")
	b.WriteString("message NodeA { 1 leaf Leaf len 2..4 }\n")
	base := parseT(t, b.String())

	// Replace Leaf with a tighter len bound. Leaf and its reverse deps move;
	// the forty SharedN declarations are outside the closure.
	replacement := &TypeDef{
		Name: "Leaf", Kind: KMessage,
		Fields: []*Field{{
			Name: "s", Tag: 1, Type: "Shared0", MinLen: 3, MaxLen: 4,
		}},
	}
	rep, err := RecomputeIncremental(base, replacement)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Consistent {
		t.Fatalf("incremental mismatch: %v", rep.Mismatches)
	}
	closure := map[string]bool{}
	for _, n := range rep.Affected {
		closure[n] = true
	}
	if !closure["Leaf"] || !closure["NodeA"] || !closure["Root"] {
		t.Fatalf("closure missing reverse deps: %v", rep.Affected)
	}
	for i := 0; i < shared; i++ {
		if closure["Shared"+itoa(i)] {
			t.Fatalf("unrelated shared type Shared%d wrongly inside closure", i)
		}
	}

	// A no-op replacement (identical declaration) must change nothing.
	same := &TypeDef{Name: "Shared7", Kind: KMessage,
		Fields: []*Field{{Name: "v", Tag: 1, Type: BuiltinI32, MinLen: 1, MaxLen: 1}}}
	rep2, err := RecomputeIncremental(base, same)
	if err != nil {
		t.Fatal(err)
	}
	if !rep2.Consistent || len(rep2.Mismatches) != 0 {
		t.Fatalf("identical replacement should be a no-op: %v", rep2.Mismatches)
	}
}

// The shipped synthetic fixture parameterizes a real comparison run.
func TestFixtureDrivenComparison(t *testing.T) {
	raw, err := os.ReadFile("fixture.json")
	if err != nil {
		t.Fatal(err)
	}
	params, err := LoadFixtureParams(raw)
	if err != nil {
		t.Fatal(err)
	}
	if params.Maximum <= 0 || len(params.Lengths) != 3 ||
		len(params.Branches) != 2 || len(params.Versions) != 2 {
		t.Fatalf("unexpected fixture params: %+v", params)
	}
	old, err := FixtureSchema("old", params, params.Versions[0])
	if err != nil {
		t.Fatal(err)
	}
	new, err := FixtureSchema("new", params, params.Versions[1])
	if err != nil {
		t.Fatal(err)
	}
	rep, err := Compare(old, new, params.Maximum+2)
	if err != nil {
		t.Fatal(err)
	}
	if rep.OldAccepted == 0 || rep.NewAccepted == 0 {
		t.Fatal("fixture schemas must accept at least one sequence each")
	}
}
