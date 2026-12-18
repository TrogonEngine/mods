# Editing and copying records

These examples use the [starter game](../AUTHORING.md) with Courier installed.
Give the new mod this manifest in `mod.json`.

```json
{"id":"islands","requires":["courier"]}
```

## Change a route without overwriting other mods

A field of type `refs` accepts an ordered array. An array replaces the list,
including any changes from earlier mods. To change only some entries, use
an edit object on an existing record. Save this example in `records.json`.

```json
{
  "records": [
    {"kind":"quest","id":"courier:ring","fields":{
      "route":{"remove":["courier:bell"],"add":["islands:lookout","islands:pier"]}
    }},
    {"kind":"location","id":"islands:lookout","fields":{
      "name":"Lookout","x":3,"y":0,"z":0,"radius":0.6
    }},
    {"kind":"location","id":"islands:pier","fields":{
      "name":"Pier","x":4,"y":0,"z":0,"radius":0.6
    }}
  ]
}
```

- Remove all occurrences of each named ID, retaining the order and repetitions
  of the others. Then append new IDs in the given order. Adding an ID already
  present or removing a valid ID already absent leaves the list unchanged.
- Either operation may be omitted. Supply at least one ID overall. Each ID
  can appear only once in an edit, including across both operations. Use a
  replacement array to intentionally repeat a waypoint or reorder the list.
- Both operations require valid references of the right kind. Declare each
  mod whose records you name in `requires`. Earlier contributors can leave
  other references in the list without creating a new dependency for you.
  A missing optional list starts empty. Each operand and the result may hold
  up to 256 IDs.
- Each edit adds its author once to the field's contributor history. Inspect
  the result with `./mygame mods records courier:ring`. The last writer may
  have retained earlier contributions.

## Create a variant

Use `extends` to create a new record from a game or required mod record of
the same kind. For example, use this alternative `records.json` to create a
second location with the same radius and elevation as the bell.

```json
{
  "records": [
    {"kind":"location","id":"islands:echo","extends":"courier:bell",
     "fields":{"name":"Echo","x":4}}
  ]
}
```

The copy uses the effective parent immediately before your mod loads.
Patching the parent in the same file or in a later mod leaves the copy
unchanged. The parent must already exist in the game or an earlier mod.
Your new ID owns its copied fields. The `extends` value records their origin.
You can omit `fields` for an exact copy or edit inherited reference lists
using the same syntax as above.

Declare dependencies for the copied references and asset packs too. The full
JSON size of the parent's fields counts toward each copy's 2 MiB file budget
and the 32 MiB catalog budget. Installation may precede a required mod.
Run `./mygame mods verify` once all dependencies are installed. A failed
reference, type or size check prevents the entire mod from applying.
