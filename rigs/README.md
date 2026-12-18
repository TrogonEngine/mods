# Character rigs and appearance presets

[Scout](examples/scout/records.json) raises and lowers a hand-held lamp.
The example uses the starter's built-in mesh GUIDs as placeholders. Run
`go test -v ./rigs -run ExampleLibrary_Sample` to print the lamp position
at three points in the animation, without a renderer.

## Mod records

- A `joint` gives a local bind transform and an optional `parent` joint.
  Give an identity root an explicit `"x":0`. A `rig` lists `joints` in
  the mesh's palette order. Include every ancestor and exactly one root.
- A `bone_key` gives a `time` in seconds and a transform relative to bind.
  A `channel` references a `joint` and 2–256 ordered `keys`. Begin at zero
  and end within 3,600 seconds. Set `step` to hold values between keys.
  A `motion` references a `rig` and 1–256 `channels`, at most one per joint.
  The longest channel sets the duration. Shorter channels hold their last
  values. Set `loop` to repeat the motion.
- A transform uses `x`, `y`, `z` (±1,000), `pitch`, `yaw`, `roll`
  (±360 degrees) and a positive uniform `scale` (0.5–2). Defaults are zero
  and unit scale. Rotations compose as Y × X × Z. Animated keys add
  translation in parent space, apply a local rotation after the bind
  orientation and multiply scale. Translation and scale interpolate linearly.
  Quaternion rotations use the shortest arc. For a full revolution, insert
  intermediate keys with turns shorter than 180 degrees.
- An `appearance` specifies `rig`, `mesh` (asset GUID), optional `red`,
  `green`, `blue` multipliers (0–1, default white) and optional `attachments`.
  For a deforming body, set `skin` to the GUID of a [baked model](SKIN.md)
  containing the joint binding and vertex weights.
  Each `attachment` has a unique `slot` within the preset, a `joint`, a
  `mesh` GUID and a local transform. Slots use 1–64 bytes. Use one preset
  for several characters and override individual slots in the host.

Each rig supports 256 joints, with up to 32 joints along a parent chain.
A preset can equip 64 parts. Across these seven record kinds a catalog
allows 16,384 records and 32,768 reference-list entries.

## Game integration

Merge `rigs.Schema()` into the game's schema, run `rigs.Validate` in the
content validator and build one `lib, err := rigs.New(m)` after load.
Sample with absolute simulation seconds. An empty motion gives the bind
pose. This example replaces the lamp for one character.

```go
p, err := lib.SampleWith("scout:trail", "scout:wave", seconds,
    map[string]string{"hand": "scout:orb"})
if err != nil {
    return err
}
```

An empty attachment ID clears a slot. Use `lib.Sample` for preset equipment.
Apply the character world transform to each rigid `p.Attachments[i].Model`.
For continuous playback, create one [Player](PLAYER.md) per character.
Use `Play` to blend motions and `Step` to advance the pose. Attachments
and the weighted body share the same animated joints.

Use [CheckSkin and LoadSkin](SKIN.md) to validate the winning assets and
map joint indices to the baked mesh. After scene extraction, `Skin.Apply`
writes one shared palette for all of the character's submeshes. A custom
renderer can use `p.Skin` (model × inverse bind) directly if the vertex
weights index `p.Joints` in the same order. Matrices are column-major.

For Trogon Animation graphs or retargeting, `lib.Skeleton(rigID)` returns
bind transforms, parent indices and inverse bind matrices. Supply parents
before children when targeting that runtime, or remap indices before
building its joints. The game owns retargeting, IK, physics and save data.
Save the selected IDs, equipment overrides and clock in the game.
