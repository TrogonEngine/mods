# Skinned character meshes

An `appearance` can set `skin` to a baked model GUID in addition to its
`mesh` GUID. The model supplies the joint binding and four influence lanes
per vertex. A rigid appearance omits `skin` and can still use sockets.

## Asset requirements

- Bake the body mesh with positions and normals, optionally with UVs and
  tangents in the standard layout. Each vertex must have valid joint
  indices, finite weights in [0, 1] and a total weight of one. Use the
  built-in PBR material pipeline.
- Exactly one binding in the model must target the declared mesh GUID.
  Use an identity root for the mesh node. Model nodes list parents before
  children. Use full record IDs, such as `scout:hand`, as joint node names.
- Bind every rig joint exactly once. The model hierarchy, local bind
  transforms and inverse bind matrices must agree with the authored rig.
  Node, binding and rig orders may differ. The adapter keeps baked vertex
  indices and reorders the sampled palette to match.
- A skinned mesh can use up to `gfx.MaxPaletteJoints` (128) joints. The
  frame shares `gfx.MaxFrameJoints` (65,536) across all characters.

## Connect the renderer

Call `rigs.CheckSkin` in the game's asset validator for the selected
appearance. For a mounted catalog, supply a reader that resolves mod
overrides before built-in assets. Load once and upload on the render thread.

```go
skin, err := lib.LoadSkin(appearanceID, read)
if err != nil {
    return err
}
if skin == nil {
    return nil // The ordinary rigid drawing path remains active.
}
uploaded, err := renderer.CreateMesh(skin.MeshData())
if err != nil {
    return err
}
```

When the host already owns decoded assets, `lib.Bind(appearanceID, model,
mesh)` performs the binding step directly. The caller is responsible for
verifying decoded GUIDs and material compatibility in that case. Treat the
returned mesh data as read-only. Rigid meshlet culling bounds are removed
at every level, while index ranges and LOD geometry remain available.

After extraction and before submitting a frame, apply one sampled pose
per character entity. Use the entity's stable UUID. The same call also
accepts a borrowed pose from [Player](PLAYER.md).

```go
pose, err := lib.Sample(appearanceID, motionID, seconds)
if err != nil {
    return err
}
count, err := skin.Apply(packet, entityID, uploaded, pose)
```

`Apply` replaces the mesh and assigns a single shared palette to every
matching instance. It keeps each instance's transform, submesh, material
and tint. An absent entity returns zero without reserving a palette.
Invalid handles, incompatible poses, missing submeshes or insufficient
joint capacity leave the entire packet unchanged. The renderer performs
vertex deformation. The game still owns collision, culling bounds, motion
selection and the lifetime of the uploaded mesh.

[The weighted vertex test](skin_test.go) checks a remapped two-joint
blend, multiple submeshes, frame capacity and malformed assets.
