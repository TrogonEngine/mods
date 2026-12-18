# Simulation timers

A mod can schedule a deadline or a repeating event with a `timer` record.
This example assumes the manifest ID is `port`.

```json
{
  "records": [
    {"kind":"timer","id":"port:bell","fields":{"delay":2.5,"repeat":true}},
    {"kind":"timer","id":"port:deadline","fields":{"delay":90,"enabled":false}}
  ]
}
```

The bell rings every 2.5 simulated seconds. The deadline starts when the
game calls `Reset("port:deadline")`. Calling `Reset` again restarts the full
90 seconds. Call `Stop("port:deadline")` if the player finishes in time.
Use `Status(id)` to inspect the delay, remaining seconds, repeat mode and
whether a timer is enabled.

## Game integration

Merge `timers.Schema()` into the game's record schema. Call
`timers.Validate` in `manager.Options.ValidateContent` alongside your
other checks. Create one simulation per playthrough with `timers.New(m)`.

```go
due, err := clock.Step(dt)
if err != nil {
    return err
}
for _, id := range due {
    // The game declares the event and handles any resulting actions.
    requests, err := session.DispatchAt("timer", id, values)
    if err != nil {
        slog.Warn("timer handler", "id", id, "err", err)
    }
    apply(requests)
}
```

The game can bind actions targeting the `timer` kind to `clock.Reset` and
`clock.Stop`. Send the record ID as the event subject so each mod can
match its own timer with `subject("port:bell")`. A handler can change
future steps. It cannot cancel another event that is already due.

- Time advances only when the host calls `Step`. Run on the simulation
  thread and pause by skipping steps. No wall clock or goroutine is used.
- Delay spans 0.001 to 86,400 seconds. By default a timer starts enabled,
  fires once and stops. `repeat` keeps it running. A stopped timer has
  zero remaining time.
- Each step accepts 0 to 86,400 seconds. A large step reports each due ID
  once in stable ID order, preserving the phase of repeating timers.
  A two-second repeat stepped forward by seven seconds has one second
  remaining. At most 1,024 timers can be registered, including stopped ones.
- Delays round to nanoseconds. Fractional nanoseconds from frame steps
  carry over. Store `Save()` alongside the journal and restore it before
  stepping. Invalid progress or a changed content fingerprint leaves
  every timer untouched. Feed `HashState` into the simulation hash.
