package distribution_test

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/trogonengine/mods/distribution"
	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/scripting"
)

const releaseCLIURL = "https://example.invalid/game.tmods"

func runCLI(t *testing.T, o distribution.Client, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	if err := o.Command(&out, args...); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func writeCLI(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func cliOptions(t *testing.T) distribution.Client {
	t.Helper()
	return distribution.Client{Options: manager.Options{Dir: t.TempDir(), BuildID: "meadow", API: scripting.API{"tick": {}}}}
}

func releaseCLIBundle(t *testing.T) (distribution.Client, string) {
	t.Helper()
	o := cliOptions(t)
	dir := filepath.Join(o.Dir, "snow")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	writeCLI(t, filepath.Join(dir, "mod.json"), []byte(`{"id":"snow"}`))
	writeCLI(t, filepath.Join(dir, "game.tmod"), []byte(`func tick(){}`))
	bundle := filepath.Join(t.TempDir(), "game.tmods")
	runCLI(t, o, "bundle", bundle)
	return o, bundle
}

func TestReleaseCLIKeygenAndSign(t *testing.T) {
	o, bundle := releaseCLIBundle(t)
	path := filepath.Join(t.TempDir(), "release.seed")
	pub := runCLI(t, o, "keygen", path)
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || (runtime.GOOS != "windows" && st.Mode().Perm() != 0600) {
		t.Fatal("expected a regular, private seed file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	seedHex := bytes.TrimSuffix(data, []byte("\n"))
	seed := make([]byte, ed25519.SeedSize)
	if len(seedHex) != hex.EncodedLen(len(seed)) {
		t.Fatal("invalid seed size")
	}
	if _, err := hex.Decode(seed, seedHex); err != nil {
		t.Fatal("invalid seed encoding")
	}
	key := ed25519.NewKeyFromSeed(seed)
	if pub != hex.EncodeToString(key.Public().(ed25519.PublicKey))+"\n" {
		t.Fatal("keygen must print only the corresponding public key")
	}
	if err := o.Command(io.Discard, "keygen", path); !errors.Is(err, os.ErrExist) {
		t.Fatal("seed file not exclusive")
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(data, after) {
		t.Fatal("overwrote existing seed")
	}
	expected, err := o.SignRelease(bundle, releaseCLIURL, 7, key)
	if err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"\n", "", "\r\n"} {
		writeCLI(t, path, append(bytes.Clone(seedHex), suffix...))
		signed := runCLI(t, o, "sign", bundle, releaseCLIURL, "7", path)
		if !json.Valid([]byte(signed)) || !bytes.Equal([]byte(signed), expected) || bytes.Contains([]byte(signed), seedHex) {
			t.Fatal("unexpected signing output")
		}
	}
	if err := o.Command(shortReleaseWriter{}, "sign", bundle, releaseCLIURL, "7", path); !errors.Is(err, io.ErrShortWrite) {
		t.Fatal("truncated signature was reported as success")
	}
}

type shortReleaseWriter struct{}

func (shortReleaseWriter) Write(v []byte) (int, error) { return len(v) - 1, nil }

func TestReleaseCLIRejectsUnsafeSeed(t *testing.T) {
	o, bundle := releaseCLIBundle(t)
	dir := t.TempDir()
	sentinel := strings.Repeat("ab", 32)
	path := filepath.Join(dir, sentinel)
	reject := func(name string) {
		t.Helper()
		var out bytes.Buffer
		err := o.Command(&out, "sign", bundle, releaseCLIURL, "1", name)
		if err == nil || out.Len() != 0 || strings.Contains(err.Error(), sentinel) {
			t.Fatal("signing accepted an unsafe key or disclosed the seed argument")
		}
	}
	reject(path)
	reject(dir)
	for _, value := range []string{"", sentinel[:63], sentinel + "0", sentinel + "\n\n", sentinel + strings.Repeat("x", 1024), strings.Repeat("g", 64)} {
		writeCLI(t, path, []byte(value))
		reject(path)
	}
	writeCLI(t, path, []byte(sentinel))
	link := filepath.Join(dir, "seed-link")
	if err := os.Symlink(path, link); err == nil {
		reject(link)
		if o.Command(io.Discard, "keygen", link) == nil {
			t.Fatal("followed seed symlink")
		}
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0644); err != nil {
			t.Fatal(err)
		}
		reject(path)
	}
}

func TestReleaseCLIRequiresExplicitArguments(t *testing.T) {
	o := cliOptions(t)
	key := strings.Repeat("a1", ed25519.PublicKeySize)
	dir := t.TempDir()
	for _, args := range [][]string{
		{"keygen"}, {"keygen", ""}, {"keygen", dir, "other"},
		{"sign"}, {"sign", "file", releaseCLIURL, "1"},
		{"fetch"}, {"fetch", releaseCLIURL, key, "1"}, {"fetch", releaseCLIURL, key, "1", ""},
		{"fetch", "http://example.invalid", key, "1", dir},
		{"fetch", releaseCLIURL, "not-hex", "1", dir},
	} {
		var buf bytes.Buffer
		if err := o.Command(&buf, args...); err == nil || buf.Len() != 0 || errors.Is(err, os.ErrExist) {
			t.Fatalf("unexpected result for invalid %s args", args[0])
		}
	}
	for _, bad := range []string{"0", "-1", "1.2", "18446744073709551616", "0x12", ""} {
		for _, args := range [][]string{
			{"sign", "file", releaseCLIURL, bad, "seed"},
			{"fetch", releaseCLIURL, key, bad, dir},
		} {
			err := o.Command(io.Discard, args...)
			if err == nil || !strings.Contains(err.Error(), "positive decimal") {
				t.Fatalf("bad number for %s", args[0])
			}
		}
	}
	// An existing destination is rejected by Fetch before any HTTP request.
	if err := o.Command(io.Discard, "fetch", releaseCLIURL, key, "1", dir); !errors.Is(err, os.ErrExist) {
		t.Fatal("fetch did not reach destination validation", err)
	}
}

func TestReleaseCLIOptIn(t *testing.T) {
	o := cliOptions(t)
	if runCLI(t, o) != runCLI(t, o, "list") {
		t.Fatal("missing default list delegation")
	}
	path := filepath.Join(t.TempDir(), "private.seed")
	if err := o.Options.Command(io.Discard, "keygen", path); err == nil {
		t.Fatal("local manager unexpectedly offers keygen")
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("local manager created a signing key")
	}
}
