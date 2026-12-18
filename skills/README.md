# Skills and perks

[Harbour watch training](testdata/watch/records.json) adds two skills.
Counterattack requires both Precise strike and Brace. It spends two
Swordsmanship points even though Brace belongs to Guard training.

## Host a tree

Merge `skills.Schema()` into the game's record schema. Run `skills.Validate`
in `manager.Options.ValidateContent` along with any other game validators.
This catches invalid patches before their data, packs or scripts become
active. Use one tree per character and access it on the simulation thread.

```go
o := manager.Options{
    Dir: "mods",
    Content: &records.Definition{Schema: skills.Schema()},
    ValidateContent: skills.Validate,
}
m, err := manager.Open(o)
if err != nil {
    return err
}
defer m.Close()
tree, err := skills.New(m)
if err != nil {
    return err
}
```

Install the [watch folder](testdata/watch) before opening the manager.
For this example, award XP and learn three perks.

```go
if err := tree.Gain("watch:blade", 30); err != nil {
    return err
}
if err := tree.Gain("watch:guard", 20); err != nil {
    return err
}
for _, perk := range []string{"watch:strike", "watch:brace", "watch:counter"} {
    if err := tree.Learn(perk); err != nil {
        return err
    }
}
damage, armor := tree.Bonuses() // 7 damage, 3 armor
```

The game chooses how players earn XP. Each complete level gives one point
in that skill. XP stays earned after a purchase. Excess XP at the level cap
is discarded. Each `Learn` buys a single rank and checks its prerequisites,
level, rank cap and cost again before charging points.

Read `XP`, `Level` and `Points` for a skill and `Rank` and `CanLearn` for a
perk. Unknown IDs return zero or false. `Gain` and `Learn` reject unknown IDs.
For character sheets, get names and authored values from `m.Records()`.

## Record fields

All numeric fields require whole numbers. Each record needs a nonblank
`name` and an ID in its owner's namespace.

| Kind | Field | Meaning |
| --- | --- | --- |
| skill | `xp_per_level` | Required. Between 1 and 1,000,000 XP per level. |
| skill | `max_level` | From 1 to 1,000. Defaults to 100. Characters start at zero. |
| perk | `skill` | Required. The skill that pays the cost. |
| perk | `level` | Minimum skill level for any rank. Defaults to 1. |
| perk | `cost` | Skill points per rank. Defaults to 1. |
| perk | `ranks` | Maximum purchases, from 1 to 100. Defaults to 1. |
| perk | `requires` | Up to 32 distinct perk IDs. Each must have at least one rank. |
| perk | `damage`, `armor` | Additive bonuses per rank from 0 to 10,000. Both default to zero. |

The active catalog allows 256 skills and 2,048 perks. Prerequisites can
cross skills and mods. Declare external owners in the mod manifest's
`requires` list. Cycles are invalid. Each perk must be individually
affordable at its maximum rank, including one rank of every prerequisite.
Shared ancestors count once. Competing branches can still force a choice.

## Combat and saves

`Bonuses` returns damage and armor capped at one million each. Combine
the values with equipped gear before calling `encounters.SetBonuses`.
Clamp the combined values to `encounters.MaxBonus`.

Store `tree.Save()` alongside the character's inventory and world state.
`Restore` verifies the content fingerprint, ID set, XP, ranks, costs and
prerequisite order before committing. Levels, points and bonuses are
derived from XP and ranks. Reapply combat bonuses after restoring. Feed
`tree.HashState` into the game hash and compare manager fingerprints
separately before replay.
