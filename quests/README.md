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
