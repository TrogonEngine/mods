# Loot tables

Reuse a table across treasure chests, enemy drops and quest rewards. The game
decides when to roll it and when to put the resulting stacks in an inventory.

## Author a table

This example assumes a mod named `port` and three game-provided items.
Each roll awards either 2–5 coins (75%) or one apple (25%). At level 2 and
above the player also receives a ring. Reaching that level leaves the
weighted result unchanged for the same seed.

```json
{"records":[
  {"kind":"loot_entry","id":"port:ring","fields":{"item":"@game:ring","guaranteed":true,"level":2}},
  {"kind":"loot_entry","id":"port:coins","fields":{"item":"@game:coin","weight":3,"min":2,"max":5}},
  {"kind":"loot_entry","id":"port:fruit","fields":{"item":"@game:apple"}},
  {"kind":"loot_table","id":"port:chest","fields":{"entries":["port:ring","port:coins","port:fruit"]}}
]}
```

- A `loot_entry` references an `item`. Its minimum `level` is inclusive,
  from 0 (default) to 1,000. `weight` and `min` default to 1. `max`
  defaults to `min`. Counts include both endpoints. Weights and counts
  are whole numbers from 1 to 1,000,000.
- A `guaranteed` entry pays once when eligible. Its weight is ignored.
  Guaranteed counts use a separate random stream from the weighted draws.
- A `loot_table` lists 1–256 distinct entry IDs in draw order. `rolls`
  requests 1–256 weighted draws (default 1). `unique: true` removes each
  winning entry from the remaining draws. Drawing stops when no candidates
  remain. Different entries for the same item combine into one stack.
- Validation rejects any table that could award more than 1,000,000 total
  items in one call, including guaranteed rewards at the highest level.
  The catalog supports 16,384 entries, 4,096 tables and 65,536 table links.
- A second mod can declare `port` in `requires` and patch the list with
  `"entries":{"add":["bonus:extra"],"remove":["port:fruit"]}`. Define
  `bonus:extra` in the same batch. See the [patch test](loot_test.go).

## Host integration

Merge `loot.Schema()` into a schema that defines `item`. Include
`loot.Validate` in the manager's content validator. Compile once from the
resolved catalog and share the resulting immutable tables.

```go
tables, err := loot.Compile(m.Records())
if err != nil {
    return err
}
seed := loot.Seed(worldSeed, "chest/"+chestID, refillNumber)
stacks, err := tables.Roll("port:chest", level, seed)
if err != nil {
    return err
}
```

Use a different stable source for each reward, such as `"drop/"+npcID`
with a death counter. Each draw depends on the resolved table, level
and seed. Results are sorted by item ID. No eligible entries produce an
empty result. The caller should save the source's cycle and level or the
generated contents, check remaining inventory capacity and advance the
cycle only when the game intends to grant a fresh reward.
