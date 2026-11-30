package fixture

import (
	"hash/fnv"
	"sort"
)

func fnv64(text string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(text))
	return h.Sum64()
}

// DependencyGraph returns the forward reference relation: each declaration
// name maps to the named types its fields or branches refer to.
func DependencyGraph(s *Schema) map[string][]string {
	out := make(map[string][]string, len(s.Order))
	for _, d := range s.Order {
		set := map[string]bool{}
		for _, f := range d.Fields {
			if !IsBuiltin(f.Type) {
				set[f.Type] = true
			}
		}
		for _, b := range d.Branches {
			if !IsBuiltin(b.Type) {
				set[b.Type] = true
			}
		}
		names := make([]string, 0, len(set))
		for n := range set {
			names = append(names, n)
		}
		sort.Strings(names)
		out[d.Name] = names
	}
	return out
}

// ReverseDeps inverts DependencyGraph: name -> declarations that refer to it.
func ReverseDeps(s *Schema) map[string][]string {
	rev := map[string]map[string]bool{}
	for _, d := range s.Order {
		for _, target := range DependencyGraph(s)[d.Name] {
			if rev[target] == nil {
				rev[target] = map[string]bool{}
			}
			rev[target][d.Name] = true
		}
	}
	out := make(map[string][]string, len(rev))
	for target, set := range rev {
		names := make([]string, 0, len(set))
		for n := range set {
			names = append(names, n)
		}
		sort.Strings(names)
		out[target] = names
	}
	return out
}

// AffectedClosure returns every declaration whose accepted set can change
// when changedDecl moves: the declaration itself plus its transitive reverse
// dependencies. Everything outside the closure is provably untouched.
func AffectedClosure(s *Schema, changedDecl string) []string {
	rev := ReverseDeps(s)
	seen := map[string]bool{changedDecl: true}
	queue := []string{changedDecl}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, parent := range rev[cur] {
			if !seen[parent] {
				seen[parent] = true
				queue = append(queue, parent)
			}
		}
	}
	names := make([]string, 0, len(seen))
	for n := range seen {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// IncrementalReport compares a subgraph-only recheck against a full-graph
// recomputation after exactly one declaration is replaced.
type IncrementalReport struct {
	Changed              string
	Affected             []string
	SubgraphFingerprints map[string]Fingerprint
	FullFingerprints     map[string]Fingerprint
	// Consistent is true when (1) every closure fingerprint computed on the
	// subgraph matches the full recomputation, and (2) no fingerprint outside
	// the closure changed relative to the base graph.
	Consistent bool
	Mismatches []string
}

// CloneSchema deep-copies a resolved schema so a declaration replacement can
// be tried without mutating the base graph.
func CloneSchema(s *Schema) *Schema {
	cp := &Schema{Name: s.Name, Defs: map[string]*TypeDef{}}
	for _, d := range s.Order {
		nd := &TypeDef{
			Name: d.Name, Kind: d.Kind, Require: d.Require, index: d.index,
			Reserve: append([][2]int(nil), d.Reserve...),
		}
		for _, f := range d.Fields {
			nf := *f
			nd.Fields = append(nd.Fields, &nf)
		}
		for _, b := range d.Branches {
			nb := *b
			nd.Branches = append(nd.Branches, &nb)
		}
		cp.Defs[nd.Name] = nd
		cp.Order = append(cp.Order, nd)
	}
	if s.Root != nil {
		cp.Root = cp.Defs[s.Root.Name]
	}
	// Re-wire references inside the copy.
	if err := cp.Resolve(); err != nil {
		panic("clone of a resolved schema must resolve: " + err.Error())
	}
	return cp
}

// RecomputeIncremental replaces one declaration on a private copy of base,
// then verifies that the affected-subgraph recheck equals the full recompute.
func RecomputeIncremental(base *Schema, replacement *TypeDef) (*IncrementalReport, error) {
	if _, ok := base.Defs[replacement.Name]; !ok {
		return nil, &SchemaError{Reason: "cannot replace unknown declaration " + replacement.Name}
	}
	before := FingerprintAll(base)
	closure := AffectedClosure(base, replacement.Name)

	next := CloneSchema(base)
	next.Defs[replacement.Name] = replacement
	// Keep declaration order stable; swap the slot in place.
	for i, d := range next.Order {
		if d.Name == replacement.Name {
			next.Order[i] = replacement
			break
		}
	}
	if err := next.Resolve(); err != nil {
		return nil, err
	}

	full := FingerprintAll(next)
	sub := fingerprintSubset(next, closure)

	rep := &IncrementalReport{
		Changed: replacement.Name, Affected: closure,
		SubgraphFingerprints: sub, FullFingerprints: full,
		Consistent: true,
	}
	for _, name := range closure {
		if sub[name].Hash != full[name].Hash {
			rep.Consistent = false
			rep.Mismatches = append(rep.Mismatches,
				"subgraph/full fingerprint diverged at "+name)
		}
	}
	for _, d := range next.Order {
		if contains(closure, d.Name) {
			continue
		}
		if got, ok := before[d.Name]; ok && got.Hash != full[d.Name].Hash {
			rep.Consistent = false
			rep.Mismatches = append(rep.Mismatches,
				"declaration outside closure changed: "+d.Name)
		}
	}
	return rep, nil
}

// fingerprintSubset computes fingerprints only for the requested declaration
// names; their structural walk may still visit shared dependencies, which are
// read from the same resolved graph.
func fingerprintSubset(s *Schema, names []string) map[string]Fingerprint {
	st := &fpState{visiting: map[string]int{}}
	out := make(map[string]Fingerprint, len(names))
	for _, name := range names {
		d, ok := s.Defs[name]
		if !ok {
			continue
		}
		text := st.render(d, 0)
		h := fnv64(text)
		out[name] = Fingerprint{Name: name, Hash: h, Text: text}
	}
	return out
}

func contains(names []string, want string) bool {
	for _, n := range names {
		if n == want {
			return true
		}
	}
	return false
}
