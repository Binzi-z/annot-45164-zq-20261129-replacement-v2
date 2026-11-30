package fixture

import (
	"encoding/json"
	"fmt"
)

// FixtureParams mirrors fixture.json: fully synthetic knobs that parameterize
// two schema versions. No real payloads are ever generated from them.
type FixtureParams struct {
	// Lengths are the len bounds exercised by bounded string fields.
	Lengths []int `json:"lengths"`
	// Branches are [name, label] pairs for the union's enumeration arms; the
	// checked-in fixture mixes string names with integer labels.
	Branches []BranchSpec `json:"branches"`
	// Versions gives, per version, the optionality flags of the two fields.
	Versions [][2]int `json:"versions"`
	// Maximum caps the enumeration length.
	Maximum int `json:"maximum"`
}

// BranchSpec is one [name, label] union arm from the synthetic fixture.
type BranchSpec struct {
	Name  string
	Label int
}

// UnmarshalJSON accepts the compact ["name", label] array form.
func (b *BranchSpec) UnmarshalJSON(raw []byte) error {
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err != nil {
		return err
	}
	if len(arr) != 2 {
		return fmt.Errorf("branch spec wants [name, label], got %d entries", len(arr))
	}
	if err := json.Unmarshal(arr[0], &b.Name); err != nil {
		return err
	}
	return json.Unmarshal(arr[1], &b.Label)
}

// LoadFixtureParams parses the checked-in synthetic fixture.
func LoadFixtureParams(raw []byte) (*FixtureParams, error) {
	var p FixtureParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	if len(p.Lengths) < 2 || len(p.Branches) == 0 || len(p.Versions) != 2 {
		return nil, &SchemaError{Reason: "fixture needs lengths, branches and two versions"}
	}
	return &p, nil
}

// FixtureSchema builds one version of the parameterized field graph. option is
// the version's [headOptional, bodyOptional] flag pair (0 = required).
func FixtureSchema(versionName string, p *FixtureParams, option [2]int) (*Schema, error) {
	lo, hi := p.Lengths[0], p.Lengths[len(p.Lengths)-1]
	src := "schema fixture root M\n"
	src += "message M {\n"
	src += "    1 head i32" + optionalSuffix(option[0]) + "\n"
	src += "    2 body str len " + itoa(lo) + ".." + itoa(hi) + optionalSuffix(option[1]) + "\n"
	src += "    3 choice U len 3..4 opt\n"
	src += "}\n"
	src += "union U {\n"
	for _, br := range p.Branches {
		src += "    branch " + itoa(br.Label) + " " + br.Name + " i32\n"
	}
	src += "}\n"
	s, err := ParseSchema(src)
	if err != nil {
		return nil, err
	}
	s.Name = "fixture-" + versionName
	return s, nil
}

func optionalSuffix(flag int) string {
	if flag != 0 {
		return " opt"
	}
	return ""
}
