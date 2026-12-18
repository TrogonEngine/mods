package manager

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/trogonengine/mods/records"
)

// Reference identifies a single typed link from one record field to another
// record. Index is zero-based for list members and nil for scalar references.
type Reference struct {
	From  string `json:"from"`
	Field string `json:"field"`
	Index *int   `json:"index,omitempty"`
	To    string `json:"to"`
}

// ReferenceReport lists direct links by source ID, field and list position.
// A self-reference appears in both directions.
type ReferenceReport struct {
	ID       string      `json:"id"`
	Incoming []Reference `json:"incoming"`
	Outgoing []Reference `json:"outgoing"`
}

// References scans the effective catalog after all overrides. Only typed
// reference fields count, never IDs embedded in text or script literals.
func (m *Manager) References(id string) (ReferenceReport, error) {
	if m.catalog == nil {
		return ReferenceReport{}, errors.New("game does not expose records")
	}
	if _, ok := m.catalog.Get(id); !ok {
		return ReferenceReport{}, fmt.Errorf("unknown record %q", id)
	}
	report := ReferenceReport{ID: id, Incoming: []Reference{}, Outgoing: []Reference{}}
	schema := m.catalog.Schema()
	for _, entry := range m.catalog.List("") {
		for _, field := range slices.Sorted(maps.Keys(entry.Fields)) {
			switch schema[entry.Kind][field].Type {
			case records.Ref:
				report.add(entry.ID, field, entry.Fields[field].(string), -1)
			case records.Refs:
				for i, target := range entry.Fields[field].([]string) {
					report.add(entry.ID, field, target, i)
				}
			}
		}
	}
	return report, nil
}

func (r *ReferenceReport) add(from, field, to string, index int) {
	link := func() Reference {
		ref := Reference{From: from, Field: field, To: to}
		if index >= 0 {
			ref.Index = new(index)
		}
		return ref
	}
	if from == r.ID {
		r.Outgoing = append(r.Outgoing, link())
	}
	if to == r.ID {
		r.Incoming = append(r.Incoming, link())
	}
}
