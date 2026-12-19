# Registering game features

Use this package when several Go features contribute to the same game's
mod API. Compile the features into the game. Only the record and scripting
contract is exposed to mods. All callbacks stay inside the host.

```go
registry, err := extensions.New(base, switches, lights)
if err != nil {
    return err
}
m, err := manager.Open(registry.Options())
if err != nil {
    return err
}
defer m.Close()
requests, dispatchErr := m.Session().DispatchAt("use", "street:gate",
    scripting.Values{"power": 80})
return errors.Join(dispatchErr, registry.Route(m.Records(), requests))
```

Give each `extensions.Feature` a unique `Name`. Declare new record kinds in
`Kinds` and extend an existing kind in `Fields`. All kinds register before
field extensions. Add script hooks in `Events`, command signatures in
`Actions` and one `Handler` per action in `Handlers`. A feature can bind an
action already declared by the game. Duplicate definitions fail registration.

Use `Validate` to reject invalid record combinations before activation.
Validators run on the assembled catalog, game first, then in feature name
order. Keep them deterministic and free of side effects.

Route committed requests from the same manager on the game thread, even
when another mod's handler failed. Routing checks the target kind and
numeric limits, preserves request order and reports errors together. Later
requests still run. Earlier effects persist. A handler can queue a change
for the next world edit phase or update game-owned components directly.
Keep saves and state hashes for those effects in the game. Update the
game's `BuildID` when host behavior changes.

[The integration test](registry_test.go) shows a switch feature, a lighting
feature and a local mod that turns on a lamp.
