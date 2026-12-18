# Animating placements

Clips move placed objects relative to their authored rest transforms.
The host owns physics, collision and rendering. These clips animate a
whole placement. They do not edit skeletons or mesh vertices.

## Example for mod authors

With Courier installed in a starter game, create a folder with
`{"id":"tide","requires":["courier"]}` in `mod.json`. Save this as
`records.json` to move the water up and down over four seconds.

```json
{"records":[
  {"kind":"keyframe","id":"tide:low","fields":{"time":0}},
  {"kind":"keyframe","id":"tide:high","fields":{"time":2,"y":0.18}},
  {"kind":"keyframe","id":"tide:return","fields":{"time":4}},
  {"kind":"clip","id":"tide:rise","fields":{
    "target":"courier:river","frames":["tide:low","tide:high","tide:return"],
    "loop":true,"autoplay":true,"interpolation":"smooth"
  }}
]}
```

A `keyframe` needs `time` in seconds. All other values are relative to
the placement's rest transform. Omitted channels use their defaults,
even when the previous keyframe supplied a value.

| Channels | Operation | Default | Bounds |
|---|---|---|---|
| `x`, `y`, `z` | Offset along the parent axes | 0 | ±10,000 |
| `width`, `height`, `depth` | Multiply the corresponding scale | 1 | 0.01–100 |
| `yaw` | Rotate around the local vertical axis in degrees | 0 | ±3,600 |

Angles interpolate as written. Going from 0 to 360 makes a full turn.
A clip references 2–256 ordered frames. Start at 0, leave at least
1 ms between frames and end within 3,600 seconds. The last time defines
the duration. Times are rounded to nanoseconds. The limits are 1,024
clips, 16,384 keyframe records and 16,384 total frame references.

`interpolation` can be `linear` (default), `smooth` (ease in and out)
or `step` (hold until the next keyframe). `loop` and `autoplay` default
to false. Each placement can have several clips but only one autoplay.
Starting a clip restarts it and replaces the previous selection on that
placement. A one-shot clip holds its final pose until stopped or replaced.
Stopping an unselected clip leaves the current animation untouched.

The starter exposes two actions. These optional handlers stop the water
at rest on reaching the bell and restart it on completing the delivery.

```go
func visit() {
    if subject("courier:bell") { stop("tide:rise", 1) }
}

func quest() {
    if subject("courier:ring") { play("tide:rise", 1) }
}
```

## Connect the game

1. Merge `poses.Schema()` into `placements.Schema()` with `maps.Copy`.
   Include `poses.Validate` in `manager.Options.ValidateContent` to catch
   invalid timing and competing autoplay clips before activation.
2. Create `s, err := poses.New(m)` per playthrough. For script control,
   expose `play` and `stop` as `scripting.Action{Target:"clip", Min:1, Max:1, Whole:true}`.
   Route committed requests to `s.Start(req.Target)` and `s.Stop(req.Target)`.
3. Call `s.Step(dt)` with 0–3,600 elapsed simulation seconds. Query
   `s.Status(clipID)` for playback time, selection and completion.
4. Apply the sampled transforms after spawn, advancement and restore.
   Call `s.Apply(store, objects)` for a checked batch or use
   `s.Sample(obj)` with a typed transform write view. Write the returned
   transform when the bool is true, even when a clip has just stopped.
   Keep the placement object's original transform intact. Playback
   advances while an object is unloaded.
5. Persist `s.Save()` with the rest of the game state. `s.Restore(data)`
   checks the content fingerprint and all target selections before
   committing. Include `s.HashState(h)` in the simulation hash.
