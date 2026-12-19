# Playing and blending motions

Create a player once per character from the shared [rig library](README.md).
The player evaluates the initial pose immediately. An empty motion ID
selects the bind pose. This example starts the [Scout](examples/scout/records.json)
at rest and fades into a wave.

```go
player, err := lib.NewPlayer("scout:trail", "")
if err != nil {
    return err
}
if err := player.Play("scout:wave", 0.2); err != nil {
    return err
}

// Each simulation tick, advance by the elapsed seconds.
if err := player.Step(dt); err != nil {
    return err
}
pose := player.Pose()
```

Use `pose.Skin` for the joint palette. The transform of each rigid part in
`pose.Attachments` follows its animated joint in model space. Apply the
character's world transform separately. Palette indices match the authored
order even if a child appears before its parent.

## Timing and transitions

- `Play(id, seconds)` starts a different motion at its first frame. A zero
  blend switches immediately. Repeating the selected ID preserves its
  playhead and any transition, so a state machine can request the same
  motion every tick.
- During a fade both clips advance. The player eases the blend weight
  with smoothstep, mixes local translation and uniform scale linearly,
  and interpolates rotations along the shorter quaternion arc. It then
  evaluates the hierarchy, skin matrices and attachments.
- If a new transition interrupts a fade, the current blended local pose
  becomes a fixed source. This prevents a visible jump and keeps the
  amount of work bounded when a character changes states rapidly.
- `Step(dt)` uses simulation seconds. Zero pauses playback. Loops wrap and
  other clips hold the last frame. Negative, infinite or NaN times and
  incompatible motion IDs return an error without changing the player.
- `Seek(seconds)` selects an absolute time in the current motion and
  ends any fade. Use `Seek(0)` to restart the same clip. To restore a
  character, save its appearance ID, selected motion ID and playhead in
  the game. Recreate the player and seek to the saved time. This resumes
  the selected motion without reconstructing an interrupted transition.

## Buffer ownership

Successful `Play`, `Step`, `Seek` and `Pose` calls reuse buffers allocated
by `NewPlayer`. Use one player on a single simulation thread. Treat all
slices in `Pose()` as read-only and borrowed until the next player update.
Copy the required slices into renderer-owned buffers before handing them
to a different thread or retaining them for a later frame.

Use `Library.Sample` for a detached pose at a specific time and
`Library.SampleWith` for per-call equipment overrides. A player uses the
appearance's preset slots throughout its lifetime.
