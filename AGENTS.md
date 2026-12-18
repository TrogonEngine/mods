# Agent instructions

## Before 1.0: no versioning, no compatibility

Nothing is released. Change formats in place.

- Scene, prefab, journal and lock formats keep `schema_version` 1. Rewrite the checked-in files to the new form; don't add a version bump.
- No migrations, no archived old-format fixtures, no readers for older forms, no compatibility shims.
- Replay recordings and goldens that a change invalidates are re-recorded, not kept working.
- Where the blueprint or a checklist asks for migrations or old-version support, record it as not applicable before 1.0 instead of building it.
