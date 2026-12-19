# Content and gameplay mods

Games choose the record types, events and actions they expose. A mod ships
editable data and optional scripts and asset packs. The game developer owns
the interface, rendering, interactions and full save format.

## Explore a game

In a generated game, run these commands from the executable directory.

```sh
./mygame mods schema
./mygame mods records
./mygame mods records @game:player
./mygame mods refs courier:bell
./mygame mods conflicts
./mygame mods fingerprint
```

The inspection commands print JSON. The fingerprint is a hex string. `schema` lists
the game contract. `records` shows the effective fields and the ordered
authors of each field. With Courier installed, `refs courier:bell` shows
incoming and outgoing typed links after overrides, including zero-based
indices for lists. It excludes script literals and text. `conflicts` reports asset GUIDs and record fields
written by multiple mods, with the last writer as winner. Changes to different
fields on the same record coexist. A manifest's `conflicts` list instead
declares pairs of incompatible mods. Only the first one can run.

## Create a record and patch an existing one

Create a folder named `trail`. Save the following as `mod.json`.

```json
{"id":"trail","name":"Old trail","load_after":["weather"]}
```

Save this as `records.json` in the same folder.

```json
{
  "records": [
    {"kind":"location","id":"trail:ridge","fields":{
      "name":"High ridge","x":2,"y":0,"z":1,"radius":0.8
    }},
    {"kind":"player","id":"@game:player","fields":{"speed":5}}
  ]
}
```

Install with `./mygame mods install trail` and run `./mygame mods verify`.
The starter spawns the location with a stable entity ID. The player keeps
the original reach field. To move this location, a second folder needs its
own manifest, such as `{"id":"detour","requires":["trail"]}`, and this file.

```json
{"records":[{"kind":"location","id":"trail:ridge","fields":{"z":2}}]}
```

- IDs use `owner:name`. The game owns `@game`. Each other part follows the
  manifest ID rules. A new record uses its own mod's namespace and supplies
  every required field. Patches keep the original kind. Arrays replace
  reference lists. Use `{"add":["trail:ridge"]}` or `{"remove":["trail:ridge"]}`
  to edit one without replacing earlier contributions. Use `extends` to
  copy an existing record into a new ID. See [patch examples](records/README.md).
- Declare each referenced or patched mod in `requires`. References within
  a file can point forward. Missing required mods, cycles, unknown fields,
  invalid types, duplicate records and unresolved references block the
  entire mod, including its scripts and packs. Installation allows missing
  dependencies so authors can install in any order. Verify after installing.
- `load_after` and `load_before` are optional hints. A missing optional mod
  is ignored. Hard requirements win over hints. Ties and hint cycles use
  the first ready candidate in user priority order.
- Each file permits 4,096 changes and 2 MiB. The catalog permits 32,768
  records and 32 MiB of active mod record files. Each record has at most
  64 fields, each text value 4,096 bytes and each reference list 256 IDs.

## Host the runtime

For a headless game, define a contract and register the runtime plugin.
For graphical games also provide the pack opener described in the README.

```go
o := manager.Options{
    Dir: dir,
    Content: &records.Definition{Schema: quests.Schema()},
    API: scripting.API{"quest": {"reach": {Min: 0.25, Max: 5}}},
    Actions: scripting.Actions{
        "give": {Target: "item", Min: 1, Max: 100, Whole: true},
    },
}
plugin := modruntime.NewPlugin(o)
```

The optional quest schema includes locations, NPCs with a home, branching
[dialogue and trades](quests/README.md), items and ordered route quests.
To move NPCs, merge [patrol fields](actors/README.md) into the NPC schema.
Set `Options.ValidateContent` to check the base and every resolved record
batch. A failed check blocks the mod and its dependents. Run `mods verify`
after installation because the installer allows missing dependencies.
Extend the schema with your own fields. For another genre, supply your own
`records.Schema` and `Base` records. Supported types include numbers with inclusive bounds, text, booleans,
asset GUIDs, typed references and lists of typed references.

Get the manager with `app.MustResource[*manager.Manager]()`. Use
`m.Records().Get(id)` and `List(kind)` to instantiate your game content.
The returned entries are detached copies. For developer tools,
`m.List()`, `m.Overrides()`, `o.SetOrder(ids)`, `o.SetEnabled(id, on)`,
`o.SaveProfile(name)`, `o.Profiles()` and `o.UseProfile(name)` work without
a window. `manager.Base(o)` supplies the original game data without mods.

## Place objects in a world

Merge `placements.Schema()` into the game schema with `maps.Copy`. Provide
base model records for built-in meshes. Use `placements.Compile(m.Records())`
to get cells in stable ID order. Load any subset using `cell.Spawn(store)`
during a structural edit phase. Each returned object has a world entity,
a mesh GUID, a tint and a transform. The host adds any render, collision
or behavior components it needs. A failed spawn rolls back the cell's new
entities. Keep the returned handles so your host can unload them later.

A mod in the starter can reuse the built-in cube with two records.

```json
{"records":[
  {"kind":"cell","id":"trail:camp","fields":{"x":3,"y":0,"z":1}},
  {"kind":"placement","id":"trail:post","fields":{
    "cell":"trail:camp","model":"@game:cube","x":0,"y":0,"z":1,
    "width":0.1,"height":1,"depth":0.1,"yaw":30
  }}
]}
```

Positions are relative to the cell. Width, height and depth multiply the
mesh's original dimensions. Yaw is measured in degrees around the vertical
axis. Set `disabled` on a placement or a cell to omit it. Move a cell's
origin to move all its objects together. Patching a model changes every
instance that uses it. IDs remain stable across moves and load-order changes.

A new model needs a `mesh` field containing a nonzero asset GUID. It can
also set `red`, `green` and `blue` in the range 0 through 1. Asset references
must identify a game asset declared in the base records, an entry in the
same mod's pack, or an entry in a required pack. The loader checks index
membership. The host is responsible for interpreting the asset type.

## Dispatch gameplay events

Call `quests.New(m)` for each playthrough. Spawn the locations and NPCs from
the journal. Your game calls `j.Visit(locationID)` on arrival and
`j.Talk(npcID)` during an interaction. First contact starts offered quests.
After the route, a return visit grants the reward once. Read `j.Status(id)`,
`j.Inventory()` and `j.Item(id)` to present results. The game chooses which
events to dispatch. For each quest ID returned by Talk, it can do the following.

```go
requests, err := j.Session().DispatchAt("quest", questID, values)
if err != nil {
    slog.Warn("mod handler", "error", err)
}
for _, request := range requests {
    if request.Name == "give" {
        if err := j.Give(request.Target, int(request.Value)); err != nil {
            slog.Warn("reward", "mod", request.Mod, "error", err)
        }
    }
}
```

A corresponding `game.tmod` can react to a specific quest and request a tip.

```
var deliveries = 0

func quest() {
    if subject("courier:ring") {
        deliveries = deliveries + 1
        if deliveries == 1 {
            give("courier:coin", 3)
        }
    }
}
```

The example needs the courier records in the starter. An external script
must declare `courier` in `requires`. An unknown action, undeclared target or
wrong target kind blocks the mod. Each handler runs with its own staged
changes. A bad calculation or out-of-range action discards that handler's
requests, writes and private variables. Other successful handlers still
return requests. The host controls their effects. Scripts never receive
Go function pointers.

Without a journal, use `m.NewSession()` per world or character. Call
`Dispatch` for an event without a subject. Pass all numeric fields every
time. Variables declared with `var name = number` are private to a mod and
session. Use `Session.State()` for a detached view. A local declared with
`:=` lasts for one block. [Script examples](scripting/README.md) cover
numeric functions, limits and builtins.

## Save and reproduce a loadout

```sh
./mygame mods profile save adventure
./mygame mods profile list
./mygame mods profile use adventure
```

A profile records active IDs, their resolved order and an exact content
fingerprint. Applying it disables later additions. Changed content or missing
requirements leave the current selection untouched. Saving again under the
same name replaces the profile. Profiles live beside loadout.json and contain
no progress or copied mod files.

Use `Journal.Save()` or `Session.Save()` to embed a JSON chunk in the game's
save. Restore it with `Restore(data)` before resuming. Journal saves include
the session. Save the game's own world, position, exposed field values and
build identifier separately. Add the journal or session's `HashState` to the
simulation hash. Restore rejects a mismatched fingerprint without changing
the live state.

The first fingerprint request streams mounted packs and caches the result.
It includes the host record and scripting contract, mod order, manifest
values, script and record file bytes, and pack contents. Check it separately
from the base game build before replay or multiplayer. This detects different
inputs. It cannot authenticate the author or validate game-specific logic.

## Build a gameplay mod

The Signal Tower starter example combines scripts and data. Each subsystem
can also be integrated independently. Start with these guides.

| Goal | Guide |
|---|---|
| Build skill trees with prerequisites and ranks | [Skills](skills/README.md) |
| Set up finite shops with variable prices | [Markets](quests/MARKET.md) |
| Roll weighted enemy drops or guarantee a quest item | [Loot tables](loot/README.md) |
| Lock chests, deposit gear and refill empty containers | [Containers](quests/CONTAINERS.md) |
| Add a skeleton, appearance or animated attachment | [Rigs](rigs/README.md) |
| Bind a weighted character mesh and blend movements | [Skins](rigs/SKIN.md) and [playback](rigs/PLAYER.md) |
| Sign and install a bundle over HTTPS | [Distribution](distribution/README.md) |
| Define spells, effects, factions, health, damage or defense | [Encounters](encounters/README.md) |
| Cross floors, work shifts, chase a target or avoid walls | [Navigation and schedules](actors/README.md) |
| Trade, equip gear, craft, consume items or fail a quest | [Journal](quests/README.md) |
| Run a delayed or repeating event | [Timers](timers/README.md) |
| Animate a placement's translation, scale or yaw | [Animation clips](poses/README.md) |
| Stream in world cells on demand | [Cell streaming](placements/README.md) |
| Add your own record types, events and game commands | [Developer extensions](extensions/README.md) |
| Verify and swap a development loadout | [Development reload](manager/RELOAD.md) |

A save for these features includes each simulation's state. Verify the
game build, base world, content and map before resuming. Load all chunks
into temporary simulations and commit them together. The starter's
`Game.SaveMods` and `Game.RestoreMods` do this for the journal, combat,
patrols, progression, shops, containers, pending enemy drops, spell effects,
animation and the mod clock.
The starter's optional `-save FILE` also persists player position and beacon
state. Choose a different file for each game build and loadout.

## Resolve a conflict and share the result

```sh
./mygame mods enable-tree signal
./mygame mods verify
./mygame mods conflicts
./mygame mods patch harbor-fixes
```

`enable-tree` enables a mod and the hard requirements already installed on
disk. An unresolved dependency, conflict or broken enabled mod cancels the
change. Optional ordering hints do not enable additional mods.

`patch` creates a new folder with the winning values of contested record
fields. Its basename becomes the new mod ID. Review and edit the generated
`records.json` before installing it. Lists become explicit arrays. The patch
requires the contributing mods, owners of referenced records and applicable
pack providers. It includes no compiled scripts or pack payloads. Only
asset conflicts present means there is no data patch to write.

```sh
./mygame mods install harbor-fixes
./mygame mods verify
./mygame mods lock > harbor.json
./mygame mods bundle harbor.tmods
```

A bundle is an uncompressed ZIP with a lock and the active mod files.
Only distribute content you have permission to share. Bare packs become
folder mods, so portable manifest IDs are required. The export omits
disabled mods, profiles, personal settings and saves. The combined budget
for packaged mod files is 8 GiB. Archive paths use fixed, numbered folder
names. The manifest gives each mod its identity.

On another copy of the same game, unpack into a **new** directory.

```sh
./mygame mods unpack harbor.tmods harbor-mods
./mygame -mods-dir harbor-mods mods check harbor.json
./mygame -mods-dir harbor-mods
```

Unpacking stages files, validates contents and compares the lock before
publishing the directory. Use a fresh directory for updates. Switch the
`-mods-dir` argument back to keep using a previous setup. If the files are
already installed, `./mygame mods sync harbor.json` changes the next launch's
order and enabled set only after testing an exact match. It does not fetch
or replace any files.

## Check multiplayer and replay compatibility

Set `Options.BuildID` to a stable identifier for your simulation, map and
base assets. Change it when those change. Use the same options for the
game and management commands. Exchange a JSON-encoded `m.Lock()` through
your game's authenticated lobby protocol. Read one framed message with
`manager.ReadLock`, then call `m.CheckLock(remote)` on the running manager
before starting the match. A lock covers order, mod contents and the
game contract. The first mismatch identifies the build, mod, order or
fingerprint that differs. ReadLock accepts up to 1 MiB.

Checking a lock never enables packages. Use Sync explicitly with trusted
files before the next launch. A digest cannot establish who published a
bundle. The game owns player authentication, transport and network policy.
