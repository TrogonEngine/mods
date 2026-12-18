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

## Add a night shift and a second floor

Use this alternative `records.json` in Guard. Sol walks upstairs to the watch
post and back, working from 10 PM to 6 AM.

```json
{"records":[
  {"kind":"location","id":"guard:lower","fields":{
    "name":"Foot of stairs","x":1,"y":0,"z":2,"radius":0.5
  }},
  {"kind":"location","id":"guard:upper","fields":{
    "name":"Landing","x":1,"y":3,"z":2,"radius":0.5
  }},
  {"kind":"location","id":"guard:watch","fields":{
    "name":"Watch post","x":4,"y":3,"z":2,"radius":0.5
  }},
  {"kind":"door","id":"guard:stairs","fields":{
    "from":"guard:lower","to":"guard:upper","cost":2
  }},
  {"kind":"npc","id":"guard:sol","fields":{
    "name":"Sol","home":"courier:dock","greeting":"All quiet.","thanks":"Thanks.",
    "patrol":["guard:watch"],"shift_start":1320,"shift_end":360
  }}
]}
```

- Use whole minutes after midnight, 0–1439. The start is inclusive, the
  end exclusive. Set both fields or neither. Equal times or omitted times
  give all-day service. Off duty freezes motion and the wait timer in place.
  A script hold is independent and persists across shift changes.
- Each door joins two walkable locations on distinct host floors. Doors
  work in both directions by default. Set `one_way` for a directed door
  or `disabled` to close one. Every patrol needs a return path home.
  `cost` counts plain ground steps for route planning and defaults to 1.
- Actors walk to the threshold, then cross instantly if the exit is clear.
  Opposite travelers can swap floors together. Competing landings resolve
  in NPC ID order. Each floor has its own crowd. Only authored stops emit
  arrivals, even when the route crosses several doors.
- The starter supplies grids at Y = 0 and 3 with cell centres −64
  through 63 on each horizontal axis. It advances one game minute per
  second from midnight.

## Add walls to a floor

Insert this record into Guard's list to make Sol walk around a wall
between the upper landing and watch post.

```json
{"kind":"barrier","id":"guard:wall","fields":{
  "x":2,"z":1,"end_x":2,"end_z":3,"y":3
}}
```

This blocks three cells on the upper floor. Both corners are inclusive.
Use the same start and end for a single cell. A patch with `"disabled":true`
opens the wall, except where other barriers overlap it. The record defines
collision and line of sight. Add a separate placement for a visible wall.

Choose cell centres in world coordinates relative to the grid origin. Each
end coordinate must be at least its start coordinate. Disabled rectangles
must also be valid and fit on a known floor. Leave clearance around door
landings, stops and spawn points.

## Integrate with a game

Merge `actors.Fields()` into the NPC schema and `actors.Schema()` into the
catalog to expose doors. A cell is one world unit. `Origin` places the
centre of cell (0,0) in world X,Z. Bake walls and clearance for the largest
actor into each grid. Give each floor a unique Y, matching location records
exactly. Single-floor games may still call `Plane.Validate` and `Plane.New`
and omit the door schema.

```go
schema := quests.Schema()
maps.Copy(schema["npc"], actors.Fields())
maps.Copy(schema, actors.Schema())
world := actors.World{Planes: []actors.Plane{
    {Grid: ground, Origin: nav.Point{X: -64, Z: -64}},
    {Grid: upstairs, Origin: nav.Point{X: -8, Z: -8}, Y: 3},
}}
o := manager.Options{
    Dir: "mods",
    Content: &records.Definition{Schema: schema},
    ValidateContent: func(c *records.Catalog) error {
        if err := quests.Validate(c); err != nil {
            return err
        }
        return world.Validate(c)
    },
}
m, err := manager.Open(o)
if err != nil { return err }
defer m.Close()
crowd, err := world.New(m)
if err != nil { return err }
```

1. Create an entity for each `crowd.At(i)` with `placements.EntityID(a.ID)`.
   Use `placements.NewInstance` to share model records with scenery.
   Remove moving NPCs from static contact lists. Use their actual positions.
2. Set game time with `crowd.SetMinute(minute)`. Read it with `crowd.Minute()`.
   The clock stays fixed until the host updates it. Call `crowd.Step(dt)`
   once per fixed tick (seconds, 0.000001–1). Process arrivals in order,
   then synchronize entity transforms from `At`. A queue at a shared stop
   can count as an arrival under Navigation's crowd rules.
3. Bind approved commands to `crowd.Hold(id, bool)` and
   `crowd.SetSpeed(id, speed)`. Held and off-duty actors remain obstacles.
   Inspect `Held` and `OnDuty` independently. Check errors for unknown actors.
4. For a temporary detour, call `crowd.Pursue(id, x, y, z)` with a walkable
   target on the actor's current floor. Reissue as the target moves.
   `crowd.ResumePatrol(id)` routes the actor back to the interruption,
   preserving its waypoint and pause. Neither detour emits a patrol event.
   Check `Pursuing` and `Returning` for progress. Rejected routes preserve
   the current intent.
5. Save `crowd.Save()` alongside the journal, game build and map identity.
   It includes the clock, floor transitions, holds and detours. Restore on
   the same map and content via `crowd.Restore(data)`. A failed restore
   leaves live state unchanged. Add `crowd.HashState(h)` to the world hash.

One world supports 16 floors, 64 doors, 256 moving NPCs, 4,096 stops including
automatic returns and 8,192 walking segments. Compilation allows 131,072 grid
search expansions total. Direct unobstructed walks on one floor skip search.
Each detour search allows 4,096 expansions. Use door records for crossings.
Routes requiring traversal links embedded in a floor grid fail validation.

### Bake grids from the catalog

To expose barriers, also merge `actors.ObstacleSchema()` into the schema.
Build the world below for each candidate catalog in `ValidateContent`,
then call `world.Validate(c)` to reject blocked patrols or doors. Build
the final world from `m.Records()` and call `world.New(m)` to start.

```go
world, err := actors.BakeWorld(c, 128, 128, nav.Point{X: -64, Z: -64}, []float64{0, 3})
if err != nil { return err }
if !world.Clear(-4, 0, 0, -4, 0, 0) {
    return errors.New("player spawn is blocked")
}
```

`world.Clear(fromX, fromY, fromZ, toX, toY, toZ)` checks continuous
movement or sight on one floor. It rejects blocked cells, corner clipping,
unknown floors, cross-floor segments and points outside the grid.

The helper accepts dimensions from 1 through 4,096 cells, with at most
4,194,304 cells across all floors. It permits 4,096 barrier records.
Active rectangles can cover a combined 8,388,608 cells, counting overlaps
separately. Games supplying their own grids can omit this schema and helper.
