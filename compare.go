package fixture

import "sort"

// Difference is one accepted-set discrepancy between two schema versions.
type Difference struct {
	Kind    string  // "only-old" or "only-new"
	Witness []Token // shortest symbol sequence accepted by one version only
	Path    string  // field path reached by the witness
	Length  int     // symbol count of the witness
	Accept  string  // accepting version ("old" / "new")
	Reject  string  // rejecting version, with its reason
}

// ComparisonReport is the offline compatibility verdict.
type ComparisonReport struct {
	Equal       bool
	OldAccepted int
	NewAccepted int
	Differences []Difference
	OldOnly     [][]Token
	NewOnly     [][]Token
}

// AcceptSet runs one enumeration and returns accepted sequences keyed by
// their canonical symbol rendering.
func AcceptSet(s *Schema, maxLen int) (map[string][]Token, *EnumerationResult, error) {
	res, err := Enumerate(s, EnumerationOptions{MaxLen: maxLen, KeepRejected: true})
	if err != nil {
		return nil, nil, err
	}
	set := make(map[string][]Token, len(res.Accepted))
	for _, seq := range res.Accepted {
		set[RenderTokens(seq)] = append([]Token(nil), seq...)
	}
	return set, res, nil
}

// Compare enumerates both versions up to maxLen and decides whether their
// finite accepted collections coincide. When they do not, it returns the
// shortest semantic differences with the traversed field path for each.
func Compare(old, new *Schema, maxLen int) (*ComparisonReport, error) {
	oldSet, _, err := AcceptSet(old, maxLen)
	if err != nil {
		return nil, err
	}
	newSet, _, err := AcceptSet(new, maxLen)
	if err != nil {
		return nil, err
	}
	rep := &ComparisonReport{
		OldAccepted: len(oldSet),
		NewAccepted: len(newSet),
	}
	for key, seq := range oldSet {
		if _, ok := newSet[key]; !ok {
			rep.OldOnly = append(rep.OldOnly, seq)
		}
	}
	for key, seq := range newSet {
		if _, ok := oldSet[key]; !ok {
			rep.NewOnly = append(rep.NewOnly, seq)
		}
	}
	rep.Equal = len(rep.OldOnly) == 0 && len(rep.NewOnly) == 0
	if !rep.Equal {
		rep.Differences = buildDifferences(old, new, rep.OldOnly, rep.NewOnly, maxLen)
	}
	return rep, nil
}

func buildDifferences(old, new *Schema, oldOnly, newOnly [][]Token, maxLen int) []Difference {
	var diffs []Difference
	add := func(seq []Token, acceptVersion string, acceptor, rejector *Schema) {
		path := WitnessPath(acceptor, seq)
		reason := rejectReason(rejector, seq)
		diffs = append(diffs, Difference{
			Kind:    map[string]string{"old": "only-old", "new": "only-new"}[acceptVersion],
			Witness: append([]Token(nil), seq...),
			Path:    path,
			Length:  len(seq),
			Accept:  acceptVersion,
			Reject:  rejectVersion(acceptVersion) + ": " + reason,
		})
	}
	for _, seq := range oldOnly {
		add(seq, "old", old, new)
	}
	for _, seq := range newOnly {
		add(seq, "new", new, old)
	}
	sort.SliceStable(diffs, func(i, j int) bool {
		if diffs[i].Length != diffs[j].Length {
			return diffs[i].Length < diffs[j].Length
		}
		return RenderTokens(diffs[i].Witness) < RenderTokens(diffs[j].Witness)
	})
	_ = maxLen
	return diffs
}

func rejectVersion(accept string) string {
	if accept == "old" {
		return "new"
	}
	return "old"
}

// rejectReason replays a sequence against a schema and returns the rejection
// reason, or "accepted" if the schema takes it.
func rejectReason(s *Schema, seq []Token) string {
	dec := NewDecoder(s)
	for _, t := range seq {
		if err := dec.Step(t); err != nil {
			return err.Error()
		}
	}
	if dec.Accepted() {
		return "accepted"
	}
	return "sequence ended before a complete message"
}

// RejectReason is the exported replay helper used by the CLI.
func RejectReason(s *Schema, seq []Token) string { return rejectReason(s, seq) }

// WitnessPath replays a sequence and returns the deepest field path reached,
// including unknown-field markers, so a difference can be located in the graph.
func WitnessPath(s *Schema, seq []Token) string {
	dec := NewDecoder(s)
	deepest := s.Root.Name
	for _, t := range seq {
		if err := dec.Step(t); err != nil {
			break
		}
		if top := dec.top(); top != nil && top.path != "" {
			deepest = top.path
		}
	}
	return deepest
}
