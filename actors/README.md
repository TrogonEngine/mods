# NPC patrols

An NPC with a nonempty `patrol` walks from its home to each location in
order. It returns home automatically and repeats. An empty list restores
the game's stationary NPC behavior. Each NPC has a stable ID and a separate
position, route, speed, wait timer and hold state.

## Author a patrol

In a generated game, install Courier. Create a new folder with this `mod.json`.

```json
{"id":"guard","requires":["courier"]}
```

Add this `records.json`.

```json
{"records":[
  {"kind":"npc","id":"guard:sol","fields":{
    "name":"Sol","home":"courier:dock","greeting":"Mind the ropes.","thanks":"All clear.",
    "patrol":["courier:bell"],"walk_speed":1.5,"walk_radius":0.2,"pause":1
  }}
]}
```

The speed is in world units per second (0.05–12). Radius is the clearance
from other actors (0.05–2). Pause is in seconds at each stop (0–3600).
The example shows the defaults. To change an existing route, another mod
can [append or remove a stop](../records/README.md).

The starter exposes these optional script hooks. This `game.tmod` keeps
Sol at the dock until the player rings the bell. It then counts visits to
the first stop. Each arrival has an NPC subject and a zero-based `stop`.
The return home counts as a stop.

```go
var visits = 0
func start() { hold("guard:sol", 1) }
func visit() {
    if subject("courier:bell") {
        hold("guard:sol", 0)
        walk_speed("guard:sol", 2)
    }
}
func arrive() {
    if subject("guard:sol") && stop == 0 { visits = visits + 1 }
}
```

## Integrate with a game

Merge `actors.Fields()` into the NPC schema. Supply a navigation grid for
one elevation. A cell is one world unit and `Origin` gives the world X,Z
of the centre of cell (0,0). Bake walls with the clearance needed by the
largest actor. The crowd handles other actors. It knows nothing about
meshes, the player or world collision outside this grid.

```go
schema := quests.Schema()
maps.Copy(schema["npc"], actors.Fields())
plane := actors.Plane{Grid: grid, Origin: nav.Point{X: -64, Z: -64}}
o := manager.Options{
    Dir: "mods",
    Content: &records.Definition{Schema: schema},
    ValidateContent: func(c *records.Catalog) error {
        if err := quests.Validate(c); err != nil {
            return err
        }
        return plane.Validate(c)
    },
}
m, err := manager.Open(o)
if err != nil { return err }
defer m.Close()
crowd, err := plane.New(m)
if err != nil { return err }
```

1. Create an entity for each `crowd.At(i)` with `placements.EntityID(a.ID)`.
   Use `placements.NewInstance` to share model records with scenery.
   Remove moving NPCs from static contact lists. Use their actual positions.
2. Call `crowd.Step(dt)` once per fixed tick (seconds, 0.000001–1).
   All agents steer against the same snapshot. Process the returned arrivals
   in order, then synchronize entity transforms from `At`. A blocked queue
   at a shared destination can count as an arrival under Navigation's crowd rules.
3. Bind approved commands to `crowd.Hold(id, bool)` and
   `crowd.SetSpeed(id, speed)`. A held agent remains an obstacle. Its timer
   and motion resume on release. Check errors for unknown or static NPCs.
4. Save `crowd.Save()` alongside the journal, game build and map identity.
   Restore on the same map and content via `crowd.Restore(data)`. A failed
   restore leaves live state unchanged. Add `crowd.HashState(h)` to the world hash.

A plane supports up to 256 moving NPCs, 4,096 total legs including returns
and 131,072 path search expansions per compilation. Clear segments skip
the search. Unreachable destinations, changes in floor height and routes
requiring traversal links fail validation. The starter's open grid runs from
cell centres −64 through 63 on both axes, at Y = 0.
