package distribution

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/records"
)

const (
	releaseLink = "https://updates.example.invalid/watch.json"
	bundleLink  = "https://assets.example.invalid/watch.tmods"
)

// A recording transport exercises the real client, redirect policy,
// contexts and stream readers without opening network sockets.
type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type releaseFixture struct {
	o            Client
	path, key    string
	private      ed25519.PrivateKey
	meta, bundle []byte
}

func makeRelease(t *testing.T) releaseFixture {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	o := Client{Options: manager.Options{Dir: t.TempDir(), BuildID: "test-game", Content: &records.Definition{Schema: records.Schema{"item": {"name": {Type: records.Text}}}}}}
	dir := filepath.Join(o.Dir, "watch")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mod.json"), []byte(`{"id":"watch"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "records.json"), []byte(`{"records":[{"kind":"item","id":"watch:sword","fields":{"name":"Sword"}}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "watch.tmods")
	if err := o.Bundle(path); err != nil {
		t.Fatal(err)
	}
	meta, err := o.SignRelease(path, bundleLink, 4, private)
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return releaseFixture{o, path, hex.EncodeToString(public), private, meta, bundle}
}

func (f releaseFixture) server(t *testing.T, seen *[]string, override func(*http.Request, *httptest.ResponseRecorder) bool) roundTrip {
	return func(r *http.Request) (*http.Response, error) {
		link := r.URL.String()
		*seen = append(*seen, link)
		if _, ok := r.Context().Deadline(); !ok || r.Method != "GET" || r.URL.Scheme != "https" || r.Header.Get("Accept-Encoding") != "identity" {
			t.Errorf("unexpected request %s", link)
		}
		w := httptest.NewRecorder()
		if override != nil && override(r, w) {
			return w.Result(), nil
		}
		switch link {
		case releaseLink:
			w.Write(f.meta)
		case bundleLink:
			w.Write(f.bundle)
		default:
			return nil, fmt.Errorf("unexpected URL %q", link)
		}
		return w.Result(), nil
	}
}

func TestFetchSignedRelease(t *testing.T) {
	f := makeRelease(t)
	parent := t.TempDir()
	dest := filepath.Join(parent, "download")
	var seen []string
	transport := f.server(t, &seen, nil)
	if err := f.o.fetch(t.Context(), releaseLink, f.key, 4, dest, transport); err != nil {
		t.Fatal(err)
	}
	if err := f.o.fetch(t.Context(), releaseLink, f.key, 4, dest, transport); !errors.Is(err, os.ErrExist) {
		t.Fatal("replaced installation", err)
	}
	if !slices.Equal(seen, []string{releaseLink, bundleLink}) {
		t.Fatal(seen)
	}
	list, err := os.ReadDir(parent)
	if err != nil || len(list) != 1 || list[0].Name() != "download" {
		t.Fatal("temporary files", list, err)
	}
	o := f.o
	o.Dir = dest
	m, err := manager.Open(o.Options)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if e, ok := m.Records().Get("watch:sword"); !ok || e.Fields["name"] != "Sword" {
		t.Fatal(m.List())
	}
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
}

func TestReleaseSigningRules(t *testing.T) {
	f := makeRelease(t)
	wrong := f.o
	wrong.BuildID = "different"
	if _, err := wrong.SignRelease(f.path, bundleLink, 4, f.private); err == nil {
		t.Fatal("wrong build signed")
	}
	if _, err := f.o.SignRelease(f.path, bundleLink, 0, f.private); err == nil {
		t.Fatal("signed version zero")
	}
	for _, key := range []ed25519.PrivateKey{nil, make(ed25519.PrivateKey, 64), f.private[:32]} {
		if _, err := f.o.SignRelease(f.path, bundleLink, 4, key); err == nil {
			t.Fatal("accepted invalid private key")
		}
	}
	for _, link := range []string{"http://example.invalid/file", "/relative", "https:///missing", "https://user@example.invalid/", "https://example.invalid/a#fragment", "https://example.invalid:0/a"} {
		if _, err := f.o.SignRelease(f.path, link, 4, f.private); err == nil {
			t.Fatal(link)
		}
		// Public API rejects these URLs before transport creation can issue a request.
		if err := f.o.Fetch(t.Context(), link, f.key, 4, filepath.Join(t.TempDir(), "bad")); err == nil {
			t.Fatal(link)
		}
	}
	for _, key := range []string{"", strings.Repeat("z", 64)} {
		if err := f.o.fetch(t.Context(), releaseLink, key, 4, "unused", roundTrip(func(*http.Request) (*http.Response, error) { t.Fatal("network attempted"); return nil, nil })); err == nil {
			t.Fatal("invalid key")
		}
	}
}

func TestFetchRejectsBeforeDownloading(t *testing.T) {
	f := makeRelease(t)
	for _, tc := range []struct{ name, from, to string }{
		{"build", `"test-game"`, `"forged"`},
		{"link", bundleLink, `https://evil.example.invalid/file`},
		{"version", `"release":4`, `"release":5`},
		{"signature", `"signature":"`, `"signature":"ff`},
		{"unknown key", `"signature":`, `"key":"abc","signature":`},
		{"duplicate", `"release":4`, `"release":4,"release":4`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := f
			bad.meta = bytes.Replace(f.meta, []byte(tc.from), []byte(tc.to), 1)
			if bytes.Equal(f.meta, bad.meta) {
				t.Fatal("invalid fixture")
			}
			bad.reject(t, bad.o, bad.key, 1, nil, 1)
		})
	}
	f.reject(t, f.o, strings.Repeat("1", 64), 4, nil, 1)
	f.reject(t, f.o, f.key, 5, nil, 1)
	f.reject(t, f.o, f.key, 0, nil, 0)
	other := f.o
	other.BuildID = "other"
	f.reject(t, other, f.key, 4, nil, 1)
	bad := f
	bad.meta = bytes.Repeat([]byte(" "), maxJSON+1)
	bad.reject(t, bad.o, bad.key, 4, nil, 1)
}

// Reject both transport failures and signed-but-invalid payloads without
// exposing or leaving behind a partial destination.
func (f releaseFixture) reject(t *testing.T, o Client, key string, minimum uint64, override func(*http.Request, *httptest.ResponseRecorder) bool, calls int) {
	t.Helper()
	var seen []string
	parent := t.TempDir()
	err := o.fetch(t.Context(), releaseLink, key, minimum, filepath.Join(parent, "mods"), f.server(t, &seen, override))
	if err == nil || len(seen) != calls {
		t.Fatal("unexpected result", seen, err)
	}
	if files, err := os.ReadDir(parent); err != nil || len(files) != 0 {
		t.Fatal("partial download", files, err)
	}
}

func TestFetchPayloadAndTransportErrors(t *testing.T) {
	f := makeRelease(t)
	for _, data := range [][]byte{f.bundle[:len(f.bundle)-1], append(bytes.Clone(f.bundle), 0), bytes.Repeat([]byte("x"), len(f.bundle))} {
		bad := f
		bad.bundle = data
		bad.reject(t, bad.o, bad.key, 4, nil, 2)
	}
	for i, link := range []string{releaseLink, bundleLink} {
		for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect, http.StatusPartialContent, http.StatusNotFound} {
			f.reject(t, f.o, f.key, 4, func(r *http.Request, w *httptest.ResponseRecorder) bool {
				if r.URL.String() != link {
					return false
				}
				w.Header().Set("Location", "https://redirect.example.invalid/file")
				w.WriteHeader(status)
				return true
			}, i+1)
		}
	}
	f.reject(t, f.o, f.key, 4, func(_ *http.Request, w *httptest.ResponseRecorder) bool {
		w.Header().Set("Content-Length", "1234567890")
		return true
	}, 1)
	f.reject(t, f.o, f.key, 4, func(_ *http.Request, w *httptest.ResponseRecorder) bool {
		w.Header().Set("Content-Encoding", "gzip")
		return true
	}, 1)
	// Authenticated bytes still have to pass normal bundle validation.
	bad := f
	bad.bundle = []byte("not a ZIP archive")
	sum := sha256.Sum256(bad.bundle)
	b := bundleRelease{Build: f.o.BuildID, Release: 4, URL: bundleLink, Size: int64(len(bad.bundle)), SHA256: hex.EncodeToString(sum[:])}
	for _, change := range []func(*bundleRelease){
		func(b *bundleRelease) { b.Size = maxBundleBytes + 1 },
		func(b *bundleRelease) { b.URL = "http://example.invalid/" },
		func(b *bundleRelease) { b.SHA256 = "bad" },
		nil,
	} {
		desc := b
		calls := 2
		if change != nil {
			change(&desc)
			calls = 1
		}
		message, err := desc.message()
		if err != nil {
			t.Fatal(err)
		}
		bad.meta, err = json.Marshal(signedRelease{Bundle: desc, Signature: hex.EncodeToString(ed25519.Sign(f.private, message))})
		if err != nil {
			t.Fatal(err)
		}
		bad.reject(t, bad.o, bad.key, 4, nil, calls)
	}
}

func TestFetchCancellation(t *testing.T) {
	f := makeRelease(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	parent := t.TempDir()
	dest := filepath.Join(parent, "mods")
	transport := roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == bundleLink {
			cancel()
			return nil, ctx.Err()
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(f.meta)), ContentLength: int64(len(f.meta))}, nil
	})
	if err := f.o.fetch(ctx, releaseLink, f.key, 4, dest, transport); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := f.o.Fetch(ctx, releaseLink, f.key, 4, dest); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(parent); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}
