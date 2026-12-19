# Reload mods during development

Use `manager.NewLive` for a development preview that can discard its
simulation and restart on a changed loadout. Keep the normal startup path
for games that apply changes on the next launch.

The game owns the refresh trigger. For example, call this from a developer
command between simulation steps. The example uses a quest journal as the
host. A real game can build a struct containing all its simulation systems.

```go
o := manager.Options{
    Dir: "mods",
    Content: &records.Definition{Schema: quests.Schema()},
    ValidateContent: quests.Validate,
}
live, err := manager.NewLive(o, quests.New)
if err != nil {
    return err
}
defer live.Close()

// Borrow both objects for one operation. Use the same pattern for a frame.
err = live.Read(func(m *manager.Manager, j *quests.Journal) error {
    fmt.Println("installed", len(m.List()), "quests", len(j.Quests()))
    return nil
})
if err != nil {
    return err
}

// After edits have finished, outside Read.
changed, err := live.Reload()
if changed {
    fmt.Println("The preview restarted with new content.")
}
if err != nil {
    slog.Warn("reload", "changed", changed, "err", err)
}
```

## What happens on refresh

| Result | Active loadout |
| --- | --- |
| `false, nil` | Same fingerprint. The current host keeps its state. |
| `false, err` | Opening, checking or building failed, or closing an unused candidate reported an error. The current host stays active. |
| `true, nil` | The new manager and host are active. |
| `true, err` | The new pair is active. Retiring the old host or manager reported an error. |

Every refresh opens a new manager and verifies enabled mods, including
pack payloads. An unchanged fingerprint skips rebuilding. Changes to
disabled mods alone will not refresh the preview's discovery list.
A changed fingerprint starts a fresh host. There is no save migration.

## Ownership and updates

- Keep the options and their referenced maps and definitions immutable.
  The constructor must build independent state and clean up partial host
  resources if it returns an error. Live owns all managers and calls
  `Close()` on successful hosts that implement `io.Closer`.
- `Read` keeps its pair alive until the callback returns. Do not retain
  either object afterward. Coordinate concurrent writes to mutable game
  state yourself. Do not call back into the same Live from a reader,
  constructor or cleanup function.
- A rebuild can overlap readers of the old host. Publication waits for
  those readers to finish, then swaps the pair and closes the old host
  before closing its packs. Reload and Close serialize. Close is idempotent.
- Write replacement packs to new files and replace the originals only
  when complete. In-place writes can change bytes under an open file
  handle. If the platform cannot replace a mounted pack, close the preview
  first. Finish all file edits before calling Reload. An absent mods
  directory is a valid empty loadout.
