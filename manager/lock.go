package manager

import (
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
)

const MaxLockBytes = 1 << 20

// Lock describes the exact resolved content, independent of installation
// paths. Exchange it on the host's authenticated transport before play.
type Lock struct {
	Build       string      `json:"build"`
	Fingerprint string      `json:"fingerprint"`
	Mods        []LockedMod `json:"mods"`
}

type LockedMod struct {
	ID   string `json:"id"`
	Hash string `json:"sha256"`
}

func (l Lock) validate() error {
	validHash := func(s string) bool {
		if len(s) != 64 {
			return false
		}
		_, err := hex.DecodeString(s)
		return err == nil
	}
	if len(l.Build) > 256 || !validHash(l.Fingerprint) || l.Mods == nil || len(l.Mods) > maxMods {
		return errors.New("invalid mod lock")
	}
	seen := map[string]bool{}
	for _, mod := range l.Mods {
		if mod.ID == "" || len(mod.ID) > 255 || seen[mod.ID] || !validHash(mod.Hash) {
			return fmt.Errorf("invalid or repeated entry %q in mod lock", mod.ID)
		}
		seen[mod.ID] = true
	}
	return nil
}

// Lock streams the packs only on the first fingerprint or lock request.
func (m *Manager) Lock() (Lock, error) {
	if err := m.ready(); err != nil {
		return Lock{}, err
	}
	key, err := m.Fingerprint()
	if err != nil {
		return Lock{}, err
	}
	l := Lock{Build: m.buildID, Fingerprint: key, Mods: append([]LockedMod{}, m.locked...)}
	return l, l.validate()
}

// ReadLock reads a single length-limited JSON document, e.g. a message
// frame from a multiplayer lobby. Never read an unframed live connection.
func ReadLock(r io.Reader) (Lock, error) {
	b, err := io.ReadAll(io.LimitReader(r, MaxLockBytes+1))
	if err != nil {
		return Lock{}, err
	}
	if len(b) > MaxLockBytes {
		return Lock{}, errors.New("mod lock exceeds 1 MiB")
	}
	var l Lock
	if err = json.Unmarshal(b, &l, json.RejectUnknownMembers(true)); err != nil {
		return Lock{}, err
	}
	return l, l.validate()
}

func readLockFile(path string) (Lock, error) {
	f, err := os.Open(path)
	if err != nil {
		return Lock{}, err
	}
	defer f.Close()
	return ReadLock(f)
}

// CheckLock reports the first mismatching package before comparing the
// combined fingerprint. It does not modify the current session.
func (m *Manager) CheckLock(want Lock) error {
	if err := want.validate(); err != nil {
		return err
	}
	got, err := m.Lock()
	if err != nil {
		return err
	}
	if got.Build != want.Build {
		return fmt.Errorf("game build mismatch: need %q, have %q", want.Build, got.Build)
	}
	for i, w := range want.Mods {
		if i >= len(got.Mods) {
			return fmt.Errorf("missing mod %q", w.ID)
		}
		if g := got.Mods[i]; g.ID != w.ID {
			return fmt.Errorf("load order mismatch at %d: need %q, have %q", i+1, w.ID, g.ID)
		} else if g.Hash != w.Hash {
			return fmt.Errorf("mod %q content differs", w.ID)
		}
	}
	if len(got.Mods) > len(want.Mods) {
		return fmt.Errorf("extra mod %q", got.Mods[len(want.Mods)].ID)
	}
	if got.Fingerprint != want.Fingerprint {
		return errors.New("game contract or fingerprint differs")
	}
	return nil
}

// Sync applies a peer's selection on next launch. Only matching installed
// packages can be enabled. Call explicitly after reviewing the selection.
func (o Options) Sync(l Lock) error {
	if err := l.validate(); err != nil {
		return err
	}
	if l.Build != o.BuildID {
		return errors.New("game build mismatch")
	}
	dir, err := o.Directory()
	if err != nil {
		return err
	}
	p := profile{Active: make([]string, len(l.Mods)), Fingerprint: l.Fingerprint}
	for i, m := range l.Mods {
		p.Active[i] = m.ID
	}
	return o.applySelection(dir, p, &l)
}
