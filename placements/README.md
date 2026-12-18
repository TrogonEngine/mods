# Streaming world cells

Compile once against the resolved catalog and bind one stream to each world.
The game chooses which cells belong in memory. For example, combine nearby
cells, connected rooms and any areas required by active quests.

```go
cells, err := placements.Compile(m.Records())
if err != nil { return err }
stream, err := placements.NewStream(store, cells)
if err != nil { return err }

// During a structural edit phase, outside store.Each
diff, err := stream.Sync([]string{"town:port", "town:mill"})
for _, obj := range diff.Removed {
    detach(obj.ID)
}
for _, obj := range diff.Added {
    attach(obj.ID, obj.Entity, obj.Mesh, obj.Color)
}
if err != nil { return err }
```

The game supplies `attach` and `detach` for render resources, colliders or
other components. Removed handles are already dead. Use the stable record
ID for cleanup. The store owns live transforms. `stream.Objects(cellID)`
returns a detached list of spawn data and runtime handles.

- `Sync` treats its input as a set. Unknown or disabled cell IDs fail before
  any changes. Each diff list is ordered by cell ID and then placement ID.
  Cells in both sets retain their handles, transforms and gameplay components.
- `Load(id)` adds one cell. `Unload(id)` releases one. Both return the same
  diff type as `Sync` and can be repeated. `Loaded()` lists active IDs in
  stable order. Call `Sync(nil)` to release everything.
- The stream spawns all additions before removing any prior cell. A failed
  spawn rolls back the incoming cells and preserves the previous set.
  Reserve room for both sets during the transition. If a custom store
  refuses to destroy a live entity, consume the partial diff and retry the
  unload. The stream keeps the failed handle for that retry.
- Let the stream manage the lifetime of its entities. Reloading a cell
  recreates its placements from the original records with the same
  `placements.EntityID(obj.ID)` and new runtime handles. Persist gameplay
  changes separately by stable ID, then apply them to newly loaded objects.
  Call stream methods from the world thread.
