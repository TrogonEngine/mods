# Signed mod bundles

Distribution is optional. Games that import the local mod manager alone
can still install folders and unpack local bundles. Import
`github.com/trogonengine/mods/distribution` to opt into signing and HTTPS
downloads. The generated starter exposes the extra commands when built
with `go build -tags moddownloads -o mygame .`.

## Publish a release

Set a nonempty `manager.Options.BuildID` for the target game build. Review
the active mods and confirm permission to distribute them. Choose a private
location outside the game, the release folder and source control for the
signing seed. Run key generation once. Record the **public** key printed
by the command and distribute it separately through a trusted channel.
Keep the seed private.

```sh
./mygame mods keygen "$PRIVATE_DIR/watch.seed"
./mygame mods verify
./mygame mods bundle watch.tmods
./mygame mods sign watch.tmods https://downloads.example.org/watch.tmods 7 "$PRIVATE_DIR/watch.seed" > watch.json
```

Here `PRIVATE_DIR` names an existing private directory. On Unix the seed
file must exclude group and other access. On Windows use account file
permissions. Only the public key and the two release files are for sharing.
Signing checks the bundle's lock and game build, hashes the archive and
returns signed JSON. Upload the finished archive and JSON through your
normal publishing process. Use a higher positive release number for each
new publication.

## Install a release

Use an existing parent directory and a destination that does not yet exist.
The game must accept the same build and game contract used by the publisher.
Replace the example links with direct HTTPS URLs. Provide the trusted
public key as 64 hex digits and the minimum acceptable release number.

```sh
./mygame mods fetch https://downloads.example.org/watch.json "$PUBLIC_KEY_HEX" 7 ./watch-mods
./mygame -mods-dir ./watch-mods
```

Only an explicit fetch starts a download. It stages and verifies the
installation in a temporary directory before making the new folder
visible. It leaves existing installations, selection files and saves alone.

## Go API

```go
client := distribution.Client{Options: gameOptions}
err := client.Fetch(ctx, releaseURL, trustedPublicKeyHex, minimumRelease, newFolder)
```

Use `client.Command(w, args...)` to expose the CLI. For signing in memory,
call `client.SignRelease(bundlePath, bundleURL, releaseNumber, privateKey)`
with an Ed25519 private key. It returns the JSON bytes and an error.

- Trust the publisher's key independently of the release server. The
  description cannot supply a key. The signature covers the game build,
  release number, exact bundle URL, byte count and SHA-256 digest.
- Choose a minimum of at least one. The client accepts the specified
  number or a newer one. Your game owns the minimum and must raise it
  when retiring older releases. The client stores no rollback history.
- Description and bundle URLs require HTTPS with no user credentials
  or fragments. Avoid secrets in URLs. Both requests reject redirects,
  partial responses and compressed transfer representations.
- The description is limited to 64 KiB and 30 seconds. Bundle downloads
  stream to disk with an 8 GiB limit and 30-minute timeout. A shorter
  context deadline takes precedence. Allow temporary space for both
  the archive and extracted files.
- After checking the signature, the installer checks the archive size
  and digest, then calls the regular `Options.Unpack` validation path.
  Cancellation during extraction is checked before publication.
- Signing establishes which key approved the file. Review the content
  and game permissions before enabling it.
