package quests

import (
	"fmt"
	"maps"
	"regexp"
	"slices"

	"github.com/trogonengine/mods/records"
)

// Stats are additive equipment bonuses capped at one million each, matching
// encounters.SetBonuses. The game owns base stats and damage mitigation.
type Stats struct {
	Damage, Armor int
}

type Ingredient struct {
	Item  string
	Count int
}

// Recipe describes a single batch. Completed is an optional quest gate.
type Recipe struct {
	ID, Output, Completed string
	Count                 int
	Ingredients           []Ingredient
}

var slotName = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9._-]{0,95}$")

// The catalog has already checked numeric bounds and normalized to float64.
func whole(e records.Entry, key string, fallback int) (int, error) {
	n, ok := e.Fields[key].(float64)
	if !ok {
		return fallback, nil
	}
	if n != float64(int(n)) {
		return 0, fmt.Errorf("%s.%s: expected a whole number", e.ID, key)
	}
	return int(n), nil
}

func readItem(e records.Entry) (Item, error) {
	v := e.Fields
	it := Item{ID: e.ID, Name: v["name"].(string), Value: v["value"].(float64)}
	if slot, ok := v["slot"].(string); ok {
		if !slotName.MatchString(slot) {
			return Item{}, fmt.Errorf("%s: invalid equipment slot %q", e.ID, slot)
		}
		if v["heal"] != nil {
			return Item{}, fmt.Errorf("%s: equipment cannot also be a consumable", e.ID)
		}
		it.Slot = slot
	} else if v["damage"] != nil || v["armor"] != nil {
		return Item{}, fmt.Errorf("%s: damage and armor require a slot", e.ID)
	}
	var err error
	if it.Damage, err = whole(e, "damage", 0); err != nil {
		return Item{}, err
	}
	if it.Armor, err = whole(e, "armor", 0); err != nil {
		return Item{}, err
	}
	if it.Heal, err = whole(e, "heal", 0); err != nil {
		return Item{}, err
	}
	return it, nil
}

func readRecipe(e records.Entry, ingredients map[string]Ingredient) (Recipe, error) {
	count, err := whole(e, "count", 1)
	if err != nil {
		return Recipe{}, err
	}
	r := Recipe{ID: e.ID, Output: e.Fields["output"].(string), Count: count}
	r.Completed, _ = e.Fields["completed"].(string)
	seen := map[string]bool{}
	for _, id := range e.Fields["ingredients"].([]string) {
		in := ingredients[id]
		if seen[in.Item] {
			return Recipe{}, fmt.Errorf("%s: repeated ingredient item %q", e.ID, in.Item)
		}
		seen[in.Item] = true
		r.Ingredients = append(r.Ingredients, in)
	}
	if len(r.Ingredients) == 0 {
		return Recipe{}, fmt.Errorf("%s: expected at least one ingredient", e.ID)
	}
	return r, nil
}

// Equipment returns a detached slot-to-item map.
func (j *Journal) Equipment() map[string]string { return maps.Clone(j.equipment) }

// Equip reserves one owned unit. Replacing gear releases the previous unit.
func (j *Journal) Equip(id string) error {
	it := j.items[id]
	if it.Slot == "" || j.inventory[id] < 1 {
		return fmt.Errorf("cannot equip %q", id)
	}
	j.equipment[it.Slot] = id
	return nil
}

// Unequip frees a slot. The item stays in the inventory.
func (j *Journal) Unequip(slot string) error {
	if j.equipment[slot] == "" {
		return fmt.Errorf("empty equipment slot %q", slot)
	}
	delete(j.equipment, slot)
	return nil
}

func (j *Journal) Stats() Stats {
	var stats Stats
	for _, id := range j.equipment {
		it := j.items[id]
		stats.Damage = min(1_000_000, stats.Damage+it.Damage)
		stats.Armor = min(1_000_000, stats.Armor+it.Armor)
	}
	return stats
}

// Available excludes the unit reserved by equipment. Count includes it.
func (j *Journal) Available(id string) int {
	n := j.Count(id)
	if slot := j.items[id].Slot; slot != "" && j.equipment[slot] == id {
		n--
	}
	return n
}

// spend is called only after checking all costs and the resulting stack sizes.
func (j *Journal) spend(id string, n int) {
	j.inventory[id] -= n
	if j.inventory[id] == 0 {
		delete(j.inventory, id)
	}
}

// Take removes unreserved units without disturbing equipped items.
func (j *Journal) Take(id string, n int) error {
	if n < 1 || n > j.Available(id) {
		return fmt.Errorf("cannot take %d of %q", n, id)
	}
	j.spend(id, n)
	return nil
}

// Use consumes one healing item. Apply the returned points to the game's
// health component. Check for full health before calling to avoid waste.
func (j *Journal) Use(id string) (int, error) {
	heal := j.items[id].Heal
	if heal == 0 {
		return 0, fmt.Errorf("cannot consume %q", id)
	}
	if err := j.Take(id, 1); err != nil {
		return 0, err
	}
	return heal, nil
}

// Recipes returns a detached copy in stable ID order.
func (j *Journal) Recipes() []Recipe {
	out := make([]Recipe, 0, len(j.recipes))
	for _, id := range slices.Sorted(maps.Keys(j.recipes)) {
		r := j.recipes[id]
		r.Ingredients = slices.Clone(r.Ingredients)
		out = append(out, r)
	}
	return out
}

func (j *Journal) checkCraft(id string, batches int) (Recipe, error) {
	r, ok := j.recipes[id]
	if !ok || batches < 1 || batches > maxStack {
		return Recipe{}, fmt.Errorf("invalid craft request for %q, %d batches", id, batches)
	}
	if r.Completed != "" {
		if progress, _ := j.Status(r.Completed); !progress.Complete {
			return Recipe{}, fmt.Errorf("%s: complete %q first", id, r.Completed)
		}
	}
	// Divide before multiplying to bound every product, even on 32-bit hosts.
	room := maxStack - j.Count(r.Output)
	for _, in := range r.Ingredients {
		if in.Count > j.Available(in.Item)/batches {
			return Recipe{}, fmt.Errorf("%s: insufficient %q", id, in.Item)
		}
		if in.Item == r.Output {
			room += in.Count * batches
		}
	}
	if r.Count > room/batches {
		return Recipe{}, fmt.Errorf("%s: output %q exceeds stack limit", id, r.Output)
	}
	return r, nil
}

// CanCraft checks the same conditions as Craft without committing the trade.
func (j *Journal) CanCraft(id string, batches int) bool {
	_, err := j.checkCraft(id, batches)
	return err == nil
}

// Craft consumes all inputs up front and produces all batches together.
// Failure leaves the journal unchanged. Outputs cannot fund later batches.
func (j *Journal) Craft(id string, batches int) error {
	r, err := j.checkCraft(id, batches)
	if err != nil {
		return err
	}
	for _, in := range r.Ingredients {
		j.spend(in.Item, in.Count*batches)
	}
	j.inventory[r.Output] += r.Count * batches
	return nil
}
