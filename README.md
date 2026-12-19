# Trogon Mods

Build a mod manager into a game or run gameplay handlers in a headless simulation. The module has no dependency on the SDK, renderer or asset plugin. Use Go 1.27.1.

[Author a data mod, patch another mod, or integrate the developer APIs](AUTHORING.md).

| Package | Responsibility |
| --- | --- |
| [records](records) | Typed content, stable IDs, field-level patches and contributor history |
| [placements](placements) | Cell streaming, model references and object transforms |
| [actors](actors) | Multi-floor patrols, shifts, pursuit, collision grids and checkpoints |
| [encounters](encounters) | Factions, combat, spells and timed status effects |
| [skills](skills) | Experience, perk prerequisites and ranks |
| [loot](loot) | Weighted item tables, guaranteed rewards and level requirements |
| [rigs](rigs) | Appearance presets, [motion blending](rigs/PLAYER.md) and [skinned meshes](rigs/SKIN.md) |
| [distribution](distribution) | Optional signed releases and explicit HTTPS downloads |
| [poses](poses) | Keyframes for placed scenery |
| [timers](timers) | Delayed and repeating events |
| [extensions](extensions) | Game-owned schema, event and action registration |
| [quests](quests) | Branching conversations, quests, [storage and locks](quests/CONTAINERS.md), merchants, crafting and equipment |
| [runtime](runtime) | Trogon plugin lifecycle and manager resource |
| [manager](manager) | Discovery, ordering, asset lookup, profiles, save state, conflict reporting and CLI |
| [scripting](scripting) | Gameplay handlers, local variables, numeric helpers and game-defined actions |
| [menu](menu) | F1 overlay, keyboard and mouse, preferences for the next launch |

Run the standalone tests from this checkout.

```sh
GOWORK=off go test ./...
GOWORK=off go vet ./...
```

## Choose how to host mods

The local runtime loads the manager, records and scripting packages.
A game chooses which gameplay packages and record kinds to expose.
The generated game demonstrates an RPG. A different game can use only
asset overrides, or supply its own record schema and script actions.
Signing and downloads require an explicit import of [distribution](distribution).

Import packages under `github.com/trogonengine/mods`. The examples alias
`runtime` as `modruntime` to distinguish it from Go’s runtime. Use the
matching Trogon Assets checkout for pack support. The game passes
`manager.Options{OpenPack: assets.OpenModPack}` to the CLI and menu.
The runtime also accepts a `runtime.PackProvider` resource from the asset
plugin. A script-only host can omit the decoder. A mod with a pack and
no decoder is rejected as a unit.

- **Asset packs only.** Register the usual `assets.NewPlugin` with a source.
  It discovers mods beside the executable. Set `Config.ModsDir` to change
  the location. The original source can be embedded, on disk or a development
  baker. Registry requests use overrides. Direct file reads do not.
- **Gameplay or headless simulation.** Register `modruntime.NewPlugin(options)`.
  It provides `modruntime.CapMods` and owns the `*manager.Manager` app resource.
  The asset plugin uses this same manager if present. A simulation can run
  the mod plugin alone. A game plugin can declare `OptionalAfter` for
  `modruntime.CapMods` and get the resource during Init.
- **Windowed controls.** Add `menu.New(win, options)` from
  `github.com/trogonengine/mods/menu` to a windowed app with the render
  plugin. The F1 overlay saves keyboard and mouse changes for the next launch.
  Provide the same options to the CLI via `options.Command(os.Stdout, args...)`,
  where args starts with `list`, `install`, `verify`, `enable`, `disable`, `order`,
  `reset`, `profile`, `schema`, `records`, `refs`, `conflicts` or `fingerprint`. See [authoring](AUTHORING.md)
  for `enable-tree`, `patch`, `lock`, `check`, `sync`, `bundle` and `unpack`.
- **Fixed content.** Set `assets.Config.DisableMods` and omit the explicit mod
  and menu plugins. For multiplayer and replays set
  `Options.BuildID` and compare `Manager.Lock()` with `Manager.CheckLock`.
  The host supplies the connection and login protocol.

## Package a mod

Install only trusted content. A mod is either a regular `.pak` named for its
ID or a directory under `mods/` containing `mod.json` and at least one of `assets.pak`,
`game.tmod` and `records.json`. The files must be regular files. Here is an example manifest.

```json
{
  "id": "winter",
  "name": "Winter trail",
  "version": "1.0",
  "description": "Snow on the trail and slippery boots.",
  "requires": ["trail"],
  "conflicts": ["summer"]
}
```

Only `id` is required. IDs are case-sensitive. Manifest IDs start with an
ASCII letter or digit and may include letters, digits, dots, underscores
and hyphens, up to 96 characters. Versions are for display. Dependencies
match exact IDs. The example needs a mod named `trail`.

Keep the original GUID in an asset's source sidecar to replace it. Use a
new GUID to add an asset that another asset or game code can reference.
From the SDK checkout, run
`go run ./cmd/assetbake pak -root ./replacement -out ./winter.pak`.
Place that pack beside other mods or name it `assets.pak` in a mod folder.

## Resolve and verify

1. The manager reads `loadout.json` in the mods directory. For example,
   `{"disabled":["summer"],"order":["trail","winter"]}` puts the listed IDs
   after unlisted mods, which retain lexicographic filename order. Missing
   directories are fine. Invalid settings cause the plugin to log a warning
   and run without mods. Move damaged settings aside before restarting.
2. Requirements must load first. Optional `load_after` and `load_before` hints
   influence order among ready mods.
   When either side declares a conflict the first active mod wins. Missing
   requirements, cycles, duplicate IDs, invalid indexes and script errors
   block the affected mods and their dependents. See `manager.Manager.List()`.
3. Later packs override earlier packs by GUID. Payloads load on demand.
   A damaged winning entry returns an error. Installation and `mods verify`
   check payloads, decoded asset formats and GUIDs. Verification covers
   enabled mods and returns an error for blocked ones.
4. Restart to apply changes in the starter. Hosts can opt into [development reload](manager/RELOAD.md). Exit before modifying any installed files.
   Disable via the manager, move the mod out, or append `.disabled` to its
   filename or directory. Programmatic preferences use `manager.Options.SetEnabled`
   and `SetOrder`. Direct callers of `manager.Open` own `Close`. App resources
   belong to the plugin.

Up to 1,024 installed mods can be active, including up to 128 open packs
and 1,048,576 combined pack entries. A manifest can use 64 KiB. Preferences
and profiles each have 256 KiB. The record limits are in [Authoring](AUTHORING.md).

## Expose gameplay rules

```go
options := manager.Options{API: scripting.API{
    "tick": {
        "speed": {Min: 0.5, Max: 15},
        "shift": {ReadOnly: true},
    },
}}
plugin := modruntime.NewPlugin(options)
```

Include the plugin in the app. From the consuming game plugin's Init, store
`active := app.MustResource[*manager.Manager]()` if the capability is required.
On each simulation tick supply every field as a finite number.

```go
values := scripting.Values{"speed": 4, "shift": shift}
if err := active.Emit("tick", values); err != nil {
    slog.Warn("gameplay mod", "err", err)
}
speed := values["speed"]
```

This `game.tmod` doubles speed while Shift is held.

```
func tick() {
    if shift {
        speed = speed * 2
    }
}
```

Handlers run in load order. They can read fields and write bounded
outputs with `=`. Values are numeric. Zero is false, comparisons yield 0
or 1, and `&&` and `||` short-circuit. Expressions support parentheses,
`+`, `-`, `*`, `/`, `!`, `==`, `!=`, `<`, `<=`, `>` and `>=`. Use `if` and
`else` to branch. An arithmetic fault discards that handler's writes and
reports an error while later handlers still run. The game owns exposed fields.
Use `Session.Save` for private script variables. Include mutable state in
the simulation hash with `Session.HashState` or `Journal.HashState`.

The interpreter accepts at most 16 KiB of source, 512 syntax nodes,
32 nesting levels and 64 slots per event, including up to 16 private
variables. [Pure numeric helpers](scripting/README.md) and locals share the
same slot budget. Each handler may request at most 16 actions. Scripts cannot
import packages, call arbitrary functions, loop, load native libraries,
or access files or the network. A nil
event API disables scripts. If a script fails to compile, its pack also
stays inactive.
