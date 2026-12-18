package quests

import (
	"encoding/json/v2"
	"errors"
	"fmt"

	"github.com/trogonengine/core"
)

// Pointers distinguish omitted or null counts from a legitimately empty till.
type savedProduct struct {
	ID    string `json:"id"`
	Stock *int   `json:"stock"`
}
type savedShop struct {
	ID      string         `json:"id"`
	Funds   *int           `json:"funds"`
	Elapsed *float64       `json:"elapsed"`
	Offers  []savedProduct `json:"offers"`
}
type marketSnapshot struct {
	Fingerprint string      `json:"fingerprint"`
	Shops       []savedShop `json:"merchants"`
}

// Save stores only merchant state. Save the journal alongside it.
func (m *Market) Save() ([]byte, error) {
	key, err := m.manager.Fingerprint()
	if err != nil {
		return nil, err
	}
	snap := marketSnapshot{key, make([]savedShop, len(m.shops))}
	for i, s := range m.shops {
		v := savedShop{s.ID, &s.Funds, &s.elapsed, make([]savedProduct, len(s.offers))}
		for k, o := range s.offers {
			v.Offers[k] = savedProduct{o.ID, &o.Stock}
		}
		snap.Shops[i] = v
	}
	return json.Marshal(snap)
}

// Restore validates the entire snapshot before publishing any changes.
func (m *Market) Restore(data []byte) error {
	if len(data) > 4<<20 {
		return errors.New("market save exceeds 4 MiB")
	}
	var snap marketSnapshot
	if err := json.Unmarshal(data, &snap, json.RejectUnknownMembers(true)); err != nil {
		return err
	}
	key, err := m.manager.Fingerprint()
	if err != nil {
		return err
	}
	if snap.Fingerprint != key || snap.Shops == nil || len(snap.Shops) != len(m.shops) {
		return errors.New("market save does not match content")
	}
	for i, v := range snap.Shops {
		s := m.shops[i]
		if v.ID != s.ID || v.Funds == nil || *v.Funds < 0 || *v.Funds > maxStack ||
			v.Elapsed == nil || *v.Elapsed < 0 || (*v.Elapsed != 0 && *v.Elapsed >= s.Restock) ||
			v.Offers == nil || len(v.Offers) != len(s.offers) {
			return fmt.Errorf("invalid merchant state for %q", s.ID)
		}
		for k, offer := range v.Offers {
			if offer.ID != s.offers[k].ID || offer.Stock == nil || *offer.Stock < 0 || *offer.Stock > maxStack {
				return fmt.Errorf("invalid stock for %q", s.offers[k].ID)
			}
		}
	}
	for i, v := range snap.Shops {
		s := m.shops[i]
		s.Funds, s.elapsed = *v.Funds, *v.Elapsed
		for k, o := range v.Offers {
			s.offers[k].Stock = *o.Stock
		}
	}
	return nil
}

// HashState contributes merchant state in stable record order. Hash the
// journal separately to include player inventory and equipped items.
func (m *Market) HashState(h *core.StateHasher) {
	h.Int64(int64(len(m.shops)))
	for _, s := range m.shops {
		h.String(s.ID)
		h.Int64(int64(s.Funds))
		h.Float64(s.elapsed)
		h.Int64(int64(len(s.offers)))
		for _, o := range s.offers {
			h.String(o.ID)
			h.Int64(int64(o.Stock))
		}
	}
}
