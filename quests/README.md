# Branching conversations

Use [The signal light](testdata/port/records.json) to try two NPCs, a trade
and a quest. Install the [port folder](testdata/port) as a mod in a game
that uses `quests.Schema()`. The game decides when to talk and how to show
the lines. No window or menu is required.

## Game integration

Use the same options for the game and its verification command. Include
`quests.Validate` in your content checks to block a bad patch before its
scripts and assets load. If you already have other checks, call them in
the same callback and return the first error.

```go
o := manager.Options{
    Dir: "mods",
    Content: &records.Definition{Schema: quests.Schema()},
    ValidateContent: quests.Validate,
}
m, err := manager.Open(o)
if err != nil {
    return err
}
defer m.Close()
j, err := quests.New(m)
if err != nil {
    return err
}
```

Give the player a coin in this example. A game could award it during play.

```go
if err := j.Give("port:coin", 1); err != nil {
    return err
}
d, ok := j.Dialogue("port:keeper")
if ok {
    fmt.Println(d.Line)
    for _, c := range d.Choices {
        fmt.Println(c.ID, c.Text)
    }
}
// In a game, pass back the ID the player picked.
next, err := j.Choose("port:keeper", "port:trade")
if err != nil {
    return err
}
fmt.Println(next.Line)
```

Choosing `port:accept` starts the quest. On arrival, call
`j.Visit("port:lantern")`. Back at the pier, call `j.Talk("port:keeper")`
to turn it in and receive the badge. The player can now collect the deposit
from either NPC. Claiming it removes that option from both conversations.

## Mod authoring

Set an NPC's optional `dialogue` to its opening record. A dialogue has
a required `line` and an optional ordered list of unique choice IDs.
The following records come from the complete example linked above.

```json
{
  "kind": "choice", "id": "port:trade",
  "fields": {
    "text": "Buy a pass for one coin.",
    "take": "port:coin", "give": "port:pass",
    "once": true, "next": "port:ready"
  }
}
```

```json
{
  "kind": "dialogue", "id": "port:ready",
  "fields": {
    "line": "The light is east of here. Will you check it?",
    "choices": ["port:accept", "port:back"]
  }
}
```

Only `text` is required on a choice. All specified conditions must hold
when the game lists the reply and again when the player selects it.

| Choice field | Effect |
| --- | --- |
| `requires` | Check the player holds an item. The player keeps it. |
| `take` | Require and consume one item. |
| `give` | Give one item if it fits after the cost. |
| `completed` | Require a quest that has already been turned in. |
| `start` | Require an unstarted quest and activate its route. |
| `once` | If true, allow this choice ID only once across the whole journal. |
| `next` | Show another dialogue. Omit to finish and reset to the opening line. |

Set `manual` to true on a quest to wait for a player's choice. Otherwise
`Talk` starts the quest automatically on first contact. A choice cannot
require and start the same quest. Always connect a manual quest to a
reachable reply.

## State and failure handling

- `Dialogue` gives a detached view. A missing dialogue returns false.
  `Talk` handles greetings and quest turn-ins independently.
- `Choose` advances one step, including in a cycle. On error it leaves
  inventory, quests and dialogue untouched. On success an empty dialogue
  ID ends the exchange. A line without replies stays visible until the
  host calls `EndDialogue(npcID)`.
- Each NPC has its own position. `EndDialogue` resets only that position.
  It preserves trades, quest progress and one-time choices.
- `Journal.Save`, `Restore` and `HashState` include dialogue progress.
  Restore checks the content fingerprint, one-time flags and whether each
  saved line is reachable from that NPC's opening line before changing
  live state. The host owns the rest of the game save.

## Equipment, healing and crafting

Install [The guard's forge](examples/forge/records.json) with
[The signal light](testdata/port/records.json). The forge adds recipes,
two weapons, a coat, a tonic and an alternative quest. Run the
[example tests](items_test.go) with `go test ./quests` from the module root.

A gear item has a `slot` such as `hand` or `body`. Slot names use the
manifest ID character and length rules. Optional `damage` and `armor`
bonuses are whole numbers from 0 to 10,000. A consumable instead sets
`heal` to a whole number from 1 to 1,000,000.

```json
{
  "records": [
    {"id":"smith:ore","kind":"item","fields":{"name":"Ore","value":1}},
    {"id":"smith:blade","kind":"item","fields":{"name":"Blade","value":4,"slot":"hand","damage":6}},
    {"id":"smith:metal","kind":"ingredient","fields":{"item":"smith:ore","count":2}},
    {"id":"smith:make","kind":"recipe","fields":{"ingredients":["smith:metal"],"output":"smith:blade"}}
  ]
}
```

Give the example mod the ID `smith`. Use one ingredient per input item.
Ingredient counts and the optional recipe output `count` are whole numbers
from 1 to 1,000,000. Output defaults to one item per batch. An optional
`completed` quest ID locks a recipe until its quest is turned in.

```go
if err := j.Give("smith:ore", 4); err != nil {
    return err
}
if err := j.Craft("smith:make", 2); err != nil {
    return err
}
if err := j.Equip("smith:blade"); err != nil {
    return err
}
// One blade is equipped. The other can still be sold or used for crafting.
fmt.Println(j.Count("smith:blade"), j.Available("smith:blade")) // 2 1
```

- `Recipes()` returns detached recipes in ID order. `CanCraft(id, batches)`
  previews the action. `Craft` checks the full cost and the final stack
  size before changing any inventory. A batch cannot use its own outputs.
- `Equipment()` returns a detached slot-to-item map. `Equip` replaces
  whatever occupied the slot. `Unequip("hand")` releases the reserved
  unit. `Take(id, n)`, trades and recipes can only spend available units.
- `Stats()` sums the equipped bonuses and caps each at 1,000,000.
  `Use(id)` consumes a healing item and returns its healing points.
  The game chooses the recipient, checks its health and applies the effect.

For a game using [encounters](../encounters), update the fighter's bonuses
after changing equipment and after restoring a journal. Use the same
simulation thread for the health check and the effect.

```go
stats := j.Stats()
if err := combat.SetBonuses(fighterID, stats.Damage, stats.Armor); err != nil {
    return err
}
if f, ok := combat.Lookup(fighterID); ok && f.HP > 0 && f.HP < f.MaxHP {
    points, err := j.Use("forge:tonic")
    if err != nil {
        return err
    }
    return combat.Heal(fighterID, float64(points))
}
```

## Alternate objectives and failure

A reply can check an `active` or `failed` quest. The `fail` effect ends an
active quest with no reward. Combine it with `start` on a different quest
to change the player's objectives. The journal checks every condition,
item and quest before applying any part of the choice.

```json
{
  "kind":"choice","id":"forge:divert",
  "fields":{
    "text":"Leave the signal to the crew. I'll fetch parts instead.",
    "active":"port:signal","fail":"port:signal","start":"forge:repair","once":true
  }
}
```

In the forge example, use the harbour pass to accept the keeper's quest
and visit the signal light. Pick this reply with the guard before turning
the first quest in. Fetch the parts from the pier and return to the guard
for a coat and access to the tonic recipe.

The game can also call `Fail(questID)` directly, for example when a
deadline passes. Failed quests keep `Started` and the visited count,
set `Failed` and clear `Next`. They cannot restart or pay out.
Saved journals and simulation hashes include quest outcomes and equipment.
Save combat health separately in the game.
