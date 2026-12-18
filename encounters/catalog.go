// Package encounters adds optional factions and deterministic combat to a
// game's records. The host owns positioning, navigation and presentation.
package encounters

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/records"
)

const (
	MaxFactions = 64
	MaxFighters = 256
	MaxBonus    = 1_000_000
)

// Schema supplies a faction kind. Declarations are symmetric. Direct allies
// share declared enemies, without propagating through chains of alliances.
func Schema() records.Schema {
	link := records.Field{Type: records.Refs, Target: "faction", Optional: true}
	optional := func(min, max float64) records.Field {
		return records.Field{Type: records.Number, Min: min, Max: max, Optional: true}
	}
	return records.Schema{
		"effect": {
			"duration": {Type: records.Number, Min: .05, Max: 3600},
			"pulse":    optional(-1e6, 1e6), "interval": optional(.05, 3600),
			"damage": optional(-1e6, 1e6), "armor": optional(-1e6, 1e6), "stun": {Type: records.Flag, Optional: true},
		},
		"spell": {
			"name": {Type: records.Text}, "target": {Type: records.Text}, "cost": optional(0, 1e6),
			"cooldown": optional(.05, 3600), "range": optional(.05, 1000), "impact": optional(-1e6, 1e6),
			"effect": {Type: records.Ref, Target: "effect", Optional: true},
		},
		"faction": {
			"name": {Type: records.Text}, "allies": link, "enemies": link,
		}}
}

// Fields extends an npc or player kind. Only faction members participate.
func Fields() records.Kind {
	number := func(lo, hi float64) records.Field {
		return records.Field{Type: records.Number, Min: lo, Max: hi, Optional: true}
	}
	return records.Kind{
		"mana": number(0, 1e6), "regen": number(0, 1e6), "spells": {Type: records.Refs, Target: "spell", Optional: true},
		"faction": {Type: records.Ref, Target: "faction", Optional: true},
		"health":  number(1, 1e6), "damage": number(0, 1e6), "armor": number(0, 1e6),
		"attack_range": number(.05, 1000), "sight": number(.05, 1000), "cooldown": number(.05, 3600),
	}
}

// Validate can be used as manager.Options.ValidateContent to reject a mod's
// entire batch before its records, assets or scripts become active.
func Validate(c *records.Catalog) error {
	_, err := compile(c)
	return err
}

// New starts a playthrough with all participants at full health.
func New(m *manager.Manager) (*Simulation, error) {
	if m == nil {
		return nil, errors.New("encounters: missing manager")
	}
	s, err := compile(m.Records())
	if err != nil {
		return nil, err
	}
	s.manager = m
	return s, nil
}

func compile(c *records.Catalog) (*Simulation, error) {
	if c == nil {
		return nil, errors.New("encounters: missing catalog")
	}
	schema := c.Schema()
	required := Schema()
	for _, kind := range []string{"npc", "player"} {
		if _, ok := schema[kind]["faction"]; ok {
			required[kind] = Fields()
		}
	}
	if len(required) == 1 {
		return nil, errors.New("encounters: add Fields to the npc or player kind")
	}
	for _, kind := range slices.Sorted(maps.Keys(required)) {
		for _, key := range slices.Sorted(maps.Keys(required[kind])) {
			if schema[kind][key] != required[kind][key] {
				return nil, fmt.Errorf("encounters: missing or incompatible %s.%s", kind, key)
			}
		}
	}
	s := &Simulation{index: map[string]int{}, factions: map[string]int{}}
	if err := s.loadMagic(c); err != nil {
		return nil, err
	}
	if err := s.loadFactions(c.List("faction")); err != nil {
		return nil, err
	}
	for _, entry := range c.List("") {
		if (entry.Kind != "npc" && entry.Kind != "player") || required[entry.Kind] == nil {
			continue
		}
		faction, ok := entry.Fields["faction"].(string)
		if !ok {
			for _, key := range slices.Sorted(maps.Keys(required[entry.Kind])) {
				if _, set := entry.Fields[key]; set {
					return nil, fmt.Errorf("encounters: %s.%s requires faction membership", entry.ID, key)
				}
			}
			continue
		}
		if len(s.fighters) >= MaxFighters {
			return nil, fmt.Errorf("encounters: more than %d fighters", MaxFighters)
		}
		num := func(key string, fallback float64) float64 {
			if v, ok := entry.Fields[key].(float64); ok {
				return v
			}
			return fallback
		}
		team, ok := s.factions[faction]
		if !ok {
			return nil, fmt.Errorf("encounters: unknown faction %q on %s", faction, entry.ID)
		}
		hp, reach, sight := num("health", 100), num("attack_range", 1), num("sight", 8)
		if reach > sight {
			return nil, fmt.Errorf("encounters: %s.attack_range exceeds sight", entry.ID)
		}
		s.index[entry.ID] = len(s.fighters)
		s.fighters = append(s.fighters, fighter{
			Status: Status{ID: entry.ID, Faction: faction, Mode: Idle, HP: hp, MaxHP: hp},
			team:   team, damage: num("damage", 10), armor: num("armor", 0),
			reach2: reach * reach, sight2: sight * sight, interval: num("cooldown", 1),
		})
		if err := s.teach(&s.fighters[len(s.fighters)-1], entry); err != nil {
			return nil, err
		}
	}
	s.steps = make([]intent, len(s.fighters))
	return s, nil
}

const (
	Ally    = "ally"
	Enemy   = "enemy"
	Neutral = "neutral"
)

// Relation returns Ally, Enemy or Neutral for two faction IDs, or an empty
// string if either faction is unknown. Each faction is its own ally.
func (s *Simulation) Relation(a, b string) string {
	i, first := s.factions[a]
	j, second := s.factions[b]
	if !first || !second {
		return ""
	}
	if s.friends[i]&(1<<j) != 0 {
		return Ally
	}
	if s.enemies[i]&(1<<j) != 0 {
		return Enemy
	}
	return Neutral
}

func (s *Simulation) loadFactions(teams []records.Entry) error {
	if len(teams) > MaxFactions {
		return fmt.Errorf("encounters: more than %d factions", MaxFactions)
	}
	for i, team := range teams {
		name, _ := team.Fields["name"].(string)
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("encounters: %s needs a faction name", team.ID)
		}
		s.factions[team.ID] = i
		s.friends[i] = 1 << i
	}
	for i, team := range teams {
		for _, key := range []string{"allies", "enemies"} {
			var seen uint64
			links, _ := team.Fields[key].([]string)
			for _, other := range links {
				j, ok := s.factions[other]
				if !ok {
					return fmt.Errorf("encounters: unknown faction %q on %s", other, team.ID)
				}
				if i == j || seen&(1<<j) != 0 {
					return fmt.Errorf("encounters: %s.%s repeats a faction or refers to itself (%s)", team.ID, key, other)
				}
				seen |= 1 << j
				relations := &s.friends
				if key == "enemies" {
					relations = &s.enemies
				}
				relations[i] |= 1 << j
				relations[j] |= 1 << i
			}
		}
	}
	explicit := s.enemies
	for i, team := range teams {
		if explicit[i]&s.friends[i] != 0 {
			return fmt.Errorf("encounters: %s has a faction marked as both ally and enemy", team.ID)
		}
		// Use only explicit declarations as inputs. This makes relationship
		// resolution independent of processing order. Friendship takes priority
		// over hostility inherited from an ally.
		for j := range teams {
			if s.friends[i]&(1<<j) == 0 && s.friends[i]&explicit[j] != 0 {
				s.enemies[i] |= 1 << j
				s.enemies[j] |= 1 << i
			}
		}
	}
	return nil
}
