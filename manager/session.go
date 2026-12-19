package manager

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"sync"

	"github.com/trogonengine/core"
	"github.com/trogonengine/mods/records"
	"github.com/trogonengine/mods/scripting"
)

func gameDigest(o Options) ([32]byte, error) {
	data, err := json.Marshal(struct {
		API     scripting.API
		Actions scripting.Actions
		Content *records.Definition
		Build   string `json:",omitempty"`
	}{o.API, o.Actions, o.Content, o.BuildID})
	return sha256.Sum256(data), err
}

// Fingerprint identifies a resolved ruleset for save games, replay or a
// multiplayer handshake. The first call streams each pack once. Game code
// should also check its own build and base asset identity separately.
func (m *Manager) Fingerprint() (string, error) {
	m.lockOnce.Do(func() {
		h := sha256.New()
		h.Write(m.gameHash[:])
		for _, a := range m.active {
			data, err := json.Marshal(a.manifest)
			if err != nil {
				m.lockErr = err
				return
			}
			header := sha256.Sum256(data)
			digest := sha256.New()
			both := io.MultiWriter(h, digest)
			both.Write(header[:])
			both.Write(a.dataHash[:])
			both.Write(a.scriptHash[:])
			pack := sha256.New()
			if a.file != nil {
				st, err := a.file.Stat()
				if err != nil {
					m.lockErr = err
					return
				}
				if _, err = io.CopyN(pack, io.NewSectionReader(a.file, 0, st.Size()), st.Size()); err != nil {
					m.lockErr = err
					return
				}
			}
			both.Write(pack.Sum(nil))
			m.locked = append(m.locked, LockedMod{ID: a.id, Hash: hex.EncodeToString(digest.Sum(nil))})
		}
		m.lock = hex.EncodeToString(h.Sum(nil))
	})
	return m.lock, m.lockErr
}

// Session separates one playthrough's private mod variables from the shared
// catalog and scripts. Use a separate session for each character or world.
type Session struct {
	manager  *Manager
	mu       sync.Mutex
	handlers map[string][]*mounted
	vars     map[string]scripting.Values
	keys     []struct{ mod, key string }
}

func (m *Manager) NewSession() *Session {
	s := &Session{manager: m, vars: map[string]scripting.Values{}, handlers: map[string][]*mounted{}}
	for i := range m.active {
		a := &m.active[i]
		for _, name := range a.handlers.Events() {
			s.handlers[name] = append(s.handlers[name], a)
		}
		if initial := a.handlers.Initial(); len(initial) > 0 {
			s.vars[a.id] = initial
			for _, k := range slices.Sorted(maps.Keys(initial)) {
				s.keys = append(s.keys, struct{ mod, key string }{a.id, k})
			}
		}
	}
	return s
}

// Session returns the launch's default playthrough, also used by Manager.Emit.
func (m *Manager) Session() *Session {
	m.sessionOnce.Do(func() { m.session = m.NewSession() })
	return m.session
}

// Emit runs handlers with no command receiver. Use Session.Dispatch when
// the game has registered actions.
func (m *Manager) Emit(event string, v scripting.Values) error {
	if m.actions {
		return errors.New("host registered actions: use Session.Dispatch to receive requests")
	}
	_, err := m.Session().Dispatch(event, v)
	return err
}

// Dispatch returns approved action requests in execution order. The host
// decides what they mean. A fault rolls back that handler and later mods run.
func (s *Session) Dispatch(event string, v scripting.Values) ([]scripting.Request, error) {
	return s.DispatchAt(event, "", v)
}

// DispatchAt identifies which record triggered the event. A script can use
// subject("owner:name") to react only to a specific NPC, location or quest.
func (s *Session) DispatchAt(event, subject string, v scripting.Values) ([]scripting.Request, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var requests []scripting.Request
	var errs error
	for _, a := range s.handlers[event] {
		actions, err := a.handlers.RunAt(event, subject, v, s.vars[a.id])
		if err != nil {
			errs = errors.Join(errs, fmt.Errorf("mod %q: %w", a.id, err))
			continue
		}
		for _, r := range actions {
			r.Mod = a.id
			requests = append(requests, r)
		}
	}
	return requests, errs
}

// State returns a detached snapshot of private variables keyed by mod ID.
func (s *Session) State() map[string]scripting.Values {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]scripting.Values, len(s.vars))
	for k, v := range s.vars {
		out[k] = maps.Clone(v)
	}
	return out
}

type snapshot struct {
	Fingerprint string                      `json:"fingerprint"`
	Variables   map[string]scripting.Values `json:"variables"`
}

// Save returns a deterministic JSON chunk to embed in the game's own save.
func (s *Session) Save() ([]byte, error) {
	fingerprint, err := s.manager.Fingerprint()
	if err != nil {
		return nil, err
	}
	return json.Marshal(snapshot{fingerprint, s.State()})
}

// Restore leaves all live variables untouched on invalid or incompatible saves.
func (s *Session) Restore(data []byte) error {
	if len(data) > 4<<20 {
		return errors.New("mod save exceeds 4 MiB")
	}
	var snap struct {
		Fingerprint string                         `json:"fingerprint"`
		Variables   map[string]map[string]*float64 `json:"variables"`
	}
	if err := jsonv2.Unmarshal(data, &snap, jsonv2.RejectUnknownMembers(true)); err != nil {
		return err
	}
	fingerprint, err := s.manager.Fingerprint()
	if err != nil {
		return err
	}
	if snap.Fingerprint != fingerprint {
		return errors.New("mod list, load order or content differs from save")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if snap.Variables == nil || len(snap.Variables) != len(s.vars) {
		return errors.New("invalid saved mod set")
	}
	next := make(map[string]scripting.Values, len(s.vars))
	for _, id := range slices.Sorted(maps.Keys(s.vars)) {
		values := snap.Variables[id]
		if len(values) != len(s.vars[id]) {
			return fmt.Errorf("%s: invalid saved variable count", id)
		}
		next[id] = make(scripting.Values, len(values))
		for _, key := range slices.Sorted(maps.Keys(s.vars[id])) {
			if values[key] == nil {
				return fmt.Errorf("%s: missing variable %q", id, key)
			}
			next[id][key] = *values[key]
		}
	}
	s.vars = next
	return nil
}

// HashState appends mutable script state in a stable order without file I/O.
// Compare Fingerprint separately before starting a replay.
func (s *Session) HashState(h *core.StateHasher) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, k := range s.keys {
		h.String(k.mod)
		h.String(k.key)
		h.Float64(s.vars[k.mod][k.key])
	}
}
