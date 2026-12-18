// Package distribution provides opt-in signing and HTTPS installation of
// mod bundles. Local game builds can import manager without this transport.
package distribution

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/trogonengine/mods/manager"
)

const (
	maxJSON        = 64 << 10
	maxBundleBytes = int64(8 << 30)
	maxMods        = 1024
)

// Client uses the game's normal mod contract when checking bundles.
// BuildID must identify a particular game build.
type Client struct {
	manager.Options
}

type bundleRelease struct {
	Build   string `json:"build"`
	Release uint64 `json:"release"`
	URL     string `json:"url"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
}

type signedRelease struct {
	Bundle    bundleRelease `json:"bundle"`
	Signature string        `json:"signature"`
}

// Domain-separate signed metadata from files and other Ed25519 messages.
func (b bundleRelease) message() ([]byte, error) {
	body, err := json.Marshal(b, json.Deterministic(true))
	if err != nil {
		return nil, err
	}
	return append([]byte("TrogonEngine/mods signed release\x00"), body...), nil
}

func releaseURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 4096 || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		strings.ContainsAny(raw, "#\\ \r\n\t") || strings.HasSuffix(u.Host, ":") {
		return errors.New("expected an absolute HTTPS URL without credentials or fragment")
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return errors.New("invalid HTTPS port")
		}
	}
	return nil
}

func checkReleaseInputs(build string, number uint64, link string) error {
	if strings.TrimSpace(build) == "" || len(build) > 256 || number == 0 {
		return errors.New("signed releases require a game build and positive release number")
	}
	return releaseURL(link)
}

// SignRelease hashes an existing bundle and returns a signed, newline-terminated
// JSON description. The caller supplies the Ed25519 private key in memory.
// The signer never uploads anything, stores keys or reads URLs.
func (o Client) SignRelease(bundlePath, bundleURL string, release uint64, privateKey ed25519.PrivateKey) ([]byte, error) {
	if err := checkReleaseInputs(o.BuildID, release, bundleURL); err != nil {
		return nil, err
	}
	if len(privateKey) != ed25519.PrivateKeySize || !privateKey.Equal(ed25519.NewKeyFromSeed(privateKey.Seed())) {
		return nil, errors.New("invalid Ed25519 private key")
	}
	stat, err := os.Lstat(bundlePath)
	if err != nil {
		return nil, err
	}
	if !stat.Mode().IsRegular() || stat.Size() <= 0 || stat.Size() > maxBundleBytes {
		return nil, errors.New("expected a nonempty regular bundle up to 8 GiB")
	}
	f, err := os.Open(bundlePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	z, err := zip.NewReader(f, stat.Size())
	if err != nil {
		return nil, err
	}
	if len(z.File) < 2 || len(z.File) > 4*maxMods+1 || z.File[0].Name != "lock.json" {
		return nil, errors.New("expected a mod bundle with lock.json first")
	}
	r, err := z.File[0].Open()
	if err != nil {
		return nil, err
	}
	lock, err := manager.ReadLock(r)
	if err = errors.Join(err, r.Close()); err != nil {
		return nil, err
	}
	if len(lock.Mods) == 0 || lock.Build != o.BuildID {
		return nil, errors.New("empty bundle or wrong game build")
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, stat.Size()+1))
	if err != nil {
		return nil, err
	}
	after, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(stat, after) || n != stat.Size() || after.Size() != stat.Size() || !stat.ModTime().Equal(after.ModTime()) {
		return nil, errors.New("bundle changed while signing")
	}
	b := bundleRelease{Build: o.BuildID, Release: release, URL: bundleURL, Size: n, SHA256: hex.EncodeToString(h.Sum(nil))}
	message, err := b.message()
	if err != nil {
		return nil, err
	}
	sig := ed25519.Sign(privateKey, message)
	data, err := json.Marshal(signedRelease{Bundle: b, Signature: hex.EncodeToString(sig)})
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func verifyRelease(data []byte, publicKey ed25519.PublicKey, build string, minimum uint64) (bundleRelease, error) {
	var signed signedRelease
	if err := json.Unmarshal(data, &signed, json.RejectUnknownMembers(true)); err != nil {
		return bundleRelease{}, err
	}
	b := signed.Bundle
	message, err := b.message()
	if err != nil {
		return bundleRelease{}, err
	}
	sig, err := hex.DecodeString(signed.Signature)
	if err != nil || !ed25519.Verify(publicKey, message, sig) {
		return bundleRelease{}, errors.New("invalid release signature")
	}
	if b.Build != build {
		return bundleRelease{}, errors.New("release belongs to another game build")
	}
	if b.Release < minimum {
		return bundleRelease{}, fmt.Errorf("release %d is below required minimum %d", b.Release, minimum)
	}
	if err := releaseURL(b.URL); err != nil {
		return bundleRelease{}, err
	}
	digest, err := hex.DecodeString(b.SHA256)
	if err != nil || len(digest) != sha256.Size || b.Size <= 0 || b.Size > maxBundleBytes {
		return bundleRelease{}, errors.New("invalid signed bundle size or SHA-256")
	}
	return b, nil
}

// Fetch explicitly downloads an authenticated release to a NEW mods folder.
// Supply a trusted 32-byte Ed25519 public key in hex and a positive minimum
// acceptable release. The caller owns the persistent rollback policy.
// No automatic updates, redirects or discovery of signing keys occur.
func (o Client) Fetch(ctx context.Context, releaseURL, keyHex string, minimum uint64, dest string) error {
	tr := &http.Transport{
		Proxy:                  http.ProxyFromEnvironment,
		DisableCompression:     true,
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  30 * time.Second,
		MaxResponseHeaderBytes: maxJSON,
	}
	defer tr.CloseIdleConnections()
	return o.fetch(ctx, releaseURL, keyHex, minimum, dest, tr)
}

func (o Client) fetch(ctx context.Context, link, keyHex string, minimum uint64, dest string, transport http.RoundTripper) error {
	if ctx == nil {
		return errors.New("missing download context")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := checkReleaseInputs(o.BuildID, minimum, link); err != nil {
		return err
	}
	if len(keyHex) != 2*ed25519.PublicKeySize {
		return errors.New("expected hex-encoded Ed25519 public key")
	}
	publicKey, err := hex.DecodeString(keyHex)
	if err != nil {
		return errors.New("invalid Ed25519 public key")
	}
	dest, err = filepath.Abs(dest)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return fmt.Errorf("destination %q: %w", dest, os.ErrExist)
		}
		return err
	}
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var data bytes.Buffer
	client.Timeout = 30 * time.Second
	if _, err = download(ctx, client, link, maxJSON, &data); err != nil {
		return fmt.Errorf("release description: %w", err)
	}
	b, err := verifyRelease(data.Bytes(), publicKey, o.BuildID, minimum)
	if err != nil {
		return err
	}

	// Only the authenticated description can select the second request.
	// Stage both the download and the verified installation outside discovery.
	stage, err := os.MkdirTemp(filepath.Dir(dest), ".fetch-*.disabled")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	path := filepath.Join(stage, "download.tmods")
	tmp, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	client.Timeout = 30 * time.Minute
	h := sha256.New()
	n, err := download(ctx, client, b.URL, b.Size, io.MultiWriter(tmp, h))
	if err = errors.Join(err, tmp.Close()); err != nil {
		return fmt.Errorf("bundle download: %w", err)
	}
	if n != b.Size || hex.EncodeToString(h.Sum(nil)) != b.SHA256 {
		return errors.New("download does not match signed bundle size or SHA-256")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	target := filepath.Join(stage, "mods")
	if err := o.Unpack(path, target); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(target, dest)
}

func download(ctx context.Context, client *http.Client, link string, limit int64, dst io.Writer) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept-Encoding", "identity")
	res, err := client.Do(req)
	if err != nil {
		// Avoid copying query tokens into the caller's log.
		if e, ok := err.(*url.Error); ok {
			return 0, e.Err
		}
		return 0, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("unexpected HTTP status %d", res.StatusCode)
	}
	if res.Uncompressed || res.Header.Get("Content-Encoding") != "" && !strings.EqualFold(res.Header.Get("Content-Encoding"), "identity") {
		return 0, errors.New("encoded response body is not supported")
	}
	if res.ContentLength > limit {
		return 0, errors.New("response exceeds byte limit")
	}
	n, err := io.Copy(dst, io.LimitReader(res.Body, limit+1))
	if err != nil {
		return 0, err
	}
	if n > limit {
		return 0, errors.New("response exceeds byte limit")
	}
	return n, nil
}
