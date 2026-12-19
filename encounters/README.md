# Factions and combat

The game provides world positions. Encounters chooses targets, tracks
health and returns events. The game decides how to move, react and render.

## Author a skirmish

A game exposing these fields can assign an existing NPC and player to
opposing factions. This example assumes an NPC named `village:scout` and
a manifest with `"id":"raid","requires":["village"]`.

```json
{"records":[
  {"kind":"faction","id":"raid:town","fields":{"name":"Harbor","enemies":["raid:band"]}},
  {"kind":"faction","id":"raid:band","fields":{"name":"Raiders"}},
  {"kind":"player","id":"@game:player","fields":{"faction":"raid:town","health":80,"damage":12}},
  {"kind":"npc","id":"village:scout","fields":{
    "faction":"raid:band","health":35,"damage":6,"attack_range":1.5,"sight":10,"cooldown":1.2
  }}
]}
```

- `allies` and `enemies` are optional faction reference lists. A declaration
  works both ways. Members of the same faction are allies. Direct allies
  share declared enemies, one step only. A direct alliance takes priority
  over inherited hostility. Explicit ally and enemy declarations for the
  same pair conflict. Other pairs stay neutral.
- Only records with a `faction` participate. These fighters can set `health`
  (1–1,000,000, default 100), `damage` and `armor` (0–1,000,000, defaults
  10 and 0), `attack_range` and `sight` (0.05–1,000, defaults 1 and 8), and
  `cooldown` in seconds (0.05–3,600, default 1). Sight must cover attack range.
  Fighters with zero total damage remain passive targets.
- The roster supports up to 64 factions and 256 fighters, including players.

## Connect the game

```go
maps.Copy(schema, encounters.Schema())
maps.Copy(schema["npc"], encounters.Fields())
maps.Copy(schema["player"], encounters.Fields()) // optional
options.ValidateContent = encounters.Validate
```

Use the merged schema in `options.Content`. If you already validate other
systems, run each check in the callback and return any error. Create one
`s, err := encounters.New(m)` per playthrough. On each fixed tick call
`events, err := s.Step(dt, positions)`. Supply a map from stable record IDs
to `encounters.Position{X: x, Y: y, Z: z}` for all participants on duty.
Coordinates must be finite within ±1,000,000 and dt must be between 0.000001
and 1 second. Omitted actors drop their targets, cannot attack or be targeted,
and still recover their cooldowns. Extra IDs are ignored.

Use `s.StepVisible(dt, positions, visible)` when geometry can block attacks.
The optional `visible(from, to string) bool` must be deterministic and must
leave combat state unchanged. The nearest visible enemy in 3D wins. The
lexically first record ID breaks distance ties. Read `s.Lookup(id)` or
iterate `s.At(i)` for `0 <= i < s.Len()` and use `Mode` to drive movement.
Use `Target` for chase steering, pause during attacks, resume on idle and
retire dead actors. Players use the same automatic attacks. Player movement
remains under game control.

Process events after the step. `alert`, `chase` and `lost` report transitions.
`attack` fires at most once per actor per step. `damage` reports positive
health loss and `death` identifies a lethal strike once. Each event has an
`Actor` and a `Target`. For combat hits, `Amount` is the actual health lost
after armor and overkill limits. Simultaneous strikes land even if both
participants die. Attacker ID order apportions damage among multiple hits
on one target. Call `s.Heal(id, amount)` with a positive amount up to
1,000,000 for a living fighter. Use `s.SetBonuses(id, damage, armor)` for
additive integer equipment bonuses from 0 to 1,000,000.

Save `s.Save()` alongside the game's positions, world and build identity.
`s.Restore(data)` verifies the active content fingerprint, all fighter IDs,
targets and values before replacing any state. Include `s.HashState(h)`
with the host's position and world hashes when checking a replay.

## Spells and timed effects

A caster is a fighter with a list of learned spells. The example below
extends the player from the skirmish above. Add these records to Raid.

```json
{"records":[
  {"kind":"effect","id":"raid:burn","fields":{"duration":2,"interval":0.5,"pulse":-2,"armor":-1}},
  {"kind":"spell","id":"raid:ember","fields":{"name":"Ember","target":"enemy","cost":8,"impact":-4,"effect":"raid:burn","range":5}},
  {"kind":"player","id":"@game:player","fields":{"mana":20,"regen":2,"spells":["raid:ember"]}}
]}
```

Use the same position snapshot and line-of-sight function as for combat.

```go
events, err := s.Cast("@game:player", "village:scout", "raid:ember", positions, visible)
```

- A spell targets `self`, a different `ally`, or an `enemy`. Supply the
  exact target ID. The game chooses when a player or NPC attempts a cast.
  Invalid casts leave the simulation unchanged. Fighters start with full
  mana (default 100) and recover `regen` per second (default 1). Spells
  default to range 8, zero cost and a one-second cooldown.
- `impact` and `pulse` directly change health. Negative values deal damage
  through armor and positive values heal. The immediate impact lands once.
  Pulses begin after the first interval and include the expiry boundary.
  `damage` and `armor` modify ordinary attacks. `stun` prevents new attacks
  and casts. Movement, including player controls, belongs to the host.
- Each fighter knows up to 64 spells and can have 16 active effects.
  Reapplying an effect ID replaces its source and resets its timer.
  Different effect IDs combine. Step advances timers before resolving
  melee, including on off-duty fighters. Death clears statuses.
- Handle the events from both Cast and Step. Healing reports actual
  restored HP. Lethal effects identify the original caster. Use
  `Spell(caster, spell)`, `Remaining(target, effect)` and
  `Dispel(target, effect)` to inspect or cancel effects.
- Save, Restore and HashState include mana, spell cooldowns, effect order,
  source and elapsed time. Save the host's pending casts separately.
