package distribution

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
)

const releaseUsage = "keygen NEW_SEED_FILE | sign FILE URL RELEASE SEED_FILE | fetch URL KEY_HEX MINIMUM NEW_DIR"

// Command adds keygen, sign and fetch to the local mod commands. Only
// an explicit fetch initiates a network request. The CLI reads the
// signing seed from a file and omits its path from key-related errors.
func (o Client) Command(w io.Writer, args ...string) error {
	if len(args) == 0 || (args[0] != "keygen" && args[0] != "sign" && args[0] != "fetch") {
		return o.Options.Command(w, args...)
	}
	action, args := args[0], args[1:]
	if action == "keygen" {
		if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
			return errors.New("usage: mods keygen NEW_SEED_FILE")
		}
		return createSeed(w, args[0])
	}
	if len(args) != 4 || strings.TrimSpace(args[0]) == "" || strings.TrimSpace(args[1]) == "" || strings.TrimSpace(args[3]) == "" {
		return errors.New("usage: mods " + releaseUsage)
	}
	version, err := strconv.ParseUint(args[2], 10, 64)
	if err != nil || version == 0 {
		return errors.New("release and minimum must be positive decimal integers")
	}
	switch action {
	case "fetch":
		return o.Fetch(context.Background(), args[0], args[1], version, args[3])
	case "sign":
		key, err := readSigningKey(args[3])
		if err != nil {
			return err
		}
		defer clear(key)
		data, err := o.SignRelease(args[0], args[1], version, key)
		if err != nil {
			return err
		}
		n, err := w.Write(data)
		if err == nil && n != len(data) {
			return io.ErrShortWrite
		}
		return err
	default:
		return errors.New("usage: mods " + releaseUsage)
	}
}

const seedDigits = 2 * ed25519.SeedSize

func createSeed(w io.Writer, path string) error {
	var seed [ed25519.SeedSize]byte
	defer clear(seed[:])
	if _, err := rand.Read(seed[:]); err != nil {
		return errors.New("cannot generate signing seed")
	}
	var encoded [seedDigits + 1]byte
	defer clear(encoded[:])
	hex.Encode(encoded[:], seed[:])
	encoded[seedDigits] = '\n'
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("signing seed already exists: %w", os.ErrExist)
		}
		return errors.New("cannot create signing seed file")
	}
	if runtime.GOOS != "windows" {
		// A restrictive umask can also remove the owner's read bit.
		err = f.Chmod(0600)
	}
	if err == nil {
		_, err = f.Write(encoded[:])
	}
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(path)
		return errors.New("cannot write signing seed file")
	}
	key := ed25519.NewKeyFromSeed(seed[:])
	defer clear(key)
	n, err := fmt.Fprintf(w, "%x\n", key.Public().(ed25519.PublicKey))
	if err == nil && n != 2*ed25519.PublicKeySize+1 {
		return io.ErrShortWrite
	}
	return err
}

func readSigningKey(path string) (ed25519.PrivateKey, error) {
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() {
		return nil, errors.New("expected a regular signing seed file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("cannot open signing seed file")
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(before, st) {
		return nil, errors.New("signing seed file changed while opening")
	}
	// Windows uses ACLs and Go exposes only a synthetic mode there.
	if runtime.GOOS != "windows" && st.Mode().Perm()&0077 != 0 {
		return nil, errors.New("signing seed must be private (chmod 600)")
	}
	// Accept one optional LF or CRLF. The extra byte detects trailing data.
	raw, err := io.ReadAll(io.LimitReader(f, seedDigits+3))
	defer clear(raw)
	if err != nil {
		return nil, errors.New("cannot read signing seed file")
	}
	if len(raw) == seedDigits+2 {
		raw = bytes.TrimSuffix(raw, []byte("\r\n"))
	} else {
		raw = bytes.TrimSuffix(raw, []byte("\n"))
	}
	if len(raw) != seedDigits {
		return nil, errors.New("expected 64 hex digits in signing seed file")
	}
	var seed [ed25519.SeedSize]byte
	defer clear(seed[:])
	if _, err = hex.Decode(seed[:], raw); err != nil {
		return nil, errors.New("malformed signing seed")
	}
	return ed25519.NewKeyFromSeed(seed[:]), nil
}
