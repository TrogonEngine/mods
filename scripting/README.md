# Gameplay scripts

Place `game.tmod` beside `mod.json`. The game's `mods schema` command lists
available events, fields and actions. This example uses the starter's
`tick` event to set a walking speed and a sprint speed.

```go
func speedFor(base, bonus number) number {
    result := base + bonus
    return clamp(result, 1, 12)
}

func tick() {
    bonus := 0
    if shift { bonus = 3 }
    speed = speedFor(4, bonus)
}
```

Use `:=` to declare a local in a block and `=` to update it. A local lasts
until the closing brace. It cannot shadow a visible value. The initializer
can be any numeric expression. Only a top-level `var name = number` with a
numeric literal initializer persists in the playthrough's private state.

A helper has named `number` parameters, a `number` result and one final
`return`. Parameters are passed by value. Helpers can call each other in
any declaration order. A helper only sees its parameters and locals.
Pass event fields and private values explicitly. Keep `subject("owner:id")`
checks and game actions in the event handler.

- `abs(x)` returns the absolute value.
- `min(a, b)` and `max(a, b)` select the lesser or greater value.
- `clamp(value, low, high)` limits a value to the inclusive range.
  Inverted bounds fail the handler.

Arithmetic uses finite 64-bit floating-point numbers. Zero is false.
Comparisons return 0 or 1. The logical operators `&&` and `||` short-circuit.
Division by zero, overflow, invalid bounds or a rejected action argument
discard the handler's field changes, private writes and action requests.

## Limits

| Resource | Maximum |
|---|---|
| Source | 16 KiB |
| Parsed syntax tree, including the implicit package clause | 512 nodes, 32 levels |
| Top-level private variables | 16 |
| Names of private variables, locals, helpers and parameters | 64 bytes each |
| Parameters per helper | 8 |
| Simultaneously active helper calls | 8 |
| Live numeric slots across the event and active helpers | 64, including game fields, private variables, parameters and locals |
| Expanded syntax per handler or helper | 2,048 body nodes, counting both branches and each called helper body at every call site |
| Game action requests per handler invocation | 16 |

The compiler checks unused helpers too. Recursive calls, loops, imports,
native code, file access and networking are unavailable. For action targets
and save integration, see the [mod author guide](../AUTHORING.md).
