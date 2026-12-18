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
