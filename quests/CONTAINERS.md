# Persistent containers

A `container` attaches a stored inventory to a location. The host controls
distance checks, interactions and presentation. The journal checks keys,
quest progress and inventory limits.

## Add a reward chest

Install the [port example](testdata/port) in a game with loot and containers
enabled. Add a folder called `cache` with this `mod.json`.

```json
{"id":"cache","requires":["port"]}
```

In `records.json`, give the signal keeper a chest that opens after the player
completes the quest and brings the badge. The chest always contains coins.
From level 2 onward it also contains tea.

```json
{"records":[
  {"id":"cache:tea","kind":"item","fields":{"name":"Tea","value":2,"heal":1}},
  {"id":"cache:pay","kind":"loot_entry","fields":{
    "item":"port:coin","min":3,"max":5,"guaranteed":true
  }},
  {"id":"cache:drink","kind":"loot_entry","fields":{"item":"cache:tea","level":2}},
  {"id":"cache:reward","kind":"loot_table","fields":{
    "entries":["cache:pay","cache:drink"]
  }},
  {"id":"cache:chest","kind":"container","fields":{
    "name":"Keeper's chest","location":"port:pier","table":"cache:reward",
    "completed":"port:signal","key":"port:badge","restock":3600
  }}
]}
```

- `name`, `location` and `table` are required. Use a nonblank name and
  references to a location and a [loot table](../loot/).
- `key` and `completed` are independent optional requirements. Every open
  and transfer checks both. Opening keeps the key. Players can deposit
  spare keys while keeping at least one copy.
- Omit `restock` or set it to zero for permanent storage or one-time loot.
  A positive interval accepts 0.01 through 31,536,000 game seconds. The
  chest must stay empty for the full interval. A deposit resets the timer.
  Unclaimed items and player deposits remain in place indefinitely.
- A world allows 1,024 containers with 256 distinct items each and 32,768
  stacks across all containers. A stack holds up to 1,000,000 units. When
  space runs out, taking entire stacks can free slots for a new roll.

## Integrate a host

Merge the three schemas when building the game's record definition.
`ValidateContainers` already validates all loot tables.

```go
schema := quests.Schema()
maps.Copy(schema, loot.Schema())
maps.Copy(schema, quests.ContainerSchema())
options.Content = &records.Definition{Schema: schema, Base: baseRecords}
options.ValidateContent = func(c *records.Catalog) error {
    if err := quests.Validate(c); err != nil {
        return err
    }
    return quests.ValidateContainers(c)
}
```

Construct the journal and containers with the same manager. Use one instance
per world on the simulation thread.

```go
journal, err := quests.New(m)
if err != nil {
    return err
}
boxes, err := quests.NewContainers(m, journal, worldSeed)
if err != nil {
    return err
}
```

Use `boxes.List()` or `boxes.Get(id)` to find a container's location. Check
that the player can reach it before each interaction. For example, a host
with a `canReach(location)` function can implement a single loot action.

```go
func collect(boxes *quests.Containers, id string, level int) ([]loot.Stack, error) {
    box, ok := boxes.Get(id)
    if !ok || !canReach(box.Location) {
        return nil, errors.New("container out of reach")
    }
    if _, err := boxes.Open(id, level); err != nil {
        return nil, err
    }
    return boxes.TakeAll(id)
}
```

`Open` accepts levels 0 through 1,000. It returns a detached list in item ID
order. The first successful open rolls with
`loot.Seed(worldSeed, "chest/"+id, cycle)` starting at cycle zero. The
original `Level` remains available through `Get` while `Opened` is true.
Reopening returns the current contents even after leveling up or rolling
an empty chest.

After opening, use `Take(id, item, n)`, `Put(id, item, n)` or `TakeAll(id)`.
Each transfer either moves the entire request or leaves both inventories
unchanged. An equipped copy stays with the player. If a full inventory
blocks collection, free space and retry the same chest.

Advance `boxes.Step(dt)` with game seconds between zero and 365 days per
call. When an empty chest reaches its interval, it closes and advances
one cycle. The next open rolls at the player's current level. A long step
never skips ahead through unopened rewards.

Save the journal and `boxes.Save()` together at the same tick. On load,
restore both into a fresh pair before replacing the live world.
`boxes.Restore(data)` rejects snapshots over 8 MiB, different content
fingerprints, different seeds and malformed container state. It checks
the entire snapshot before changing any box. For replay checks, call
`HashState` on both the journal and containers.

## Share tables with NPC drops

`boxes.Tables()` exposes the immutable loot tables. The host owns the NPC
drop counter and advances it only when the full drop succeeds.

```go
seed := loot.Seed(worldSeed, "drop/"+npcID, dropCount)
stacks, err := boxes.Tables().Roll(tableID, level, seed)
if err != nil {
    return err
}
if err := journal.GiveStacks(stacks); err != nil {
    return err
}
dropCount++
```

Keep the original level, table and counter with any pending drop so retries
yield the same items. Include pending drops and counters in the host's save
and replay hash.
