package manager

import (
	"errors"
	"io"
	"io/fs"
	"sync"
)

// Live owns one development loadout and its host state. Read scopes the
// lifetime of both. The caller decides when and where to run Reload.
type Live[T any] struct {
	options  Options
	build    func(*Manager) (T, error)
	update   sync.Mutex   // serialize builders and final close
	access   sync.RWMutex // drain readers only for publication
	current  *generation[T]
	closeErr error
}

type generation[T any] struct {
	manager     *Manager
	host        T
	fingerprint string
}

// NewLive verifies the initial loadout and builds fresh host state from it.
// Treat Options and its referenced data as immutable for the wrapper's life.
// A successful build transfers ownership to Live. If the host implements
// io.Closer, it is closed before its manager. A failing build must clean up
// its own partial host objects. Live always owns the manager.
func NewLive[T any](o Options, build func(*Manager) (T, error)) (*Live[T], error) {
	if build == nil {
		return nil, errors.New("missing live mod builder")
	}
	dir, err := o.Directory()
	if err != nil {
		return nil, err
	}
	o.Dir = dir
	l := &Live[T]{options: o, build: build}
	if _, err := l.reload(); err != nil {
		return nil, err
	}
	return l, nil
}

// Read lends a matching manager and host until fn returns. Never retain
// them or call this Live recursively. Concurrent callbacks must coordinate
// their own access to mutable host state.
func (l *Live[T]) Read(fn func(*Manager, T) error) error {
	l.access.RLock()
	defer l.access.RUnlock()
	if l.current == nil {
		return fs.ErrClosed
	}
	if fn == nil {
		return errors.New("missing live mod reader")
	}
	return fn(l.current.manager, l.current.host)
}

// Reload fully verifies an independent candidate and rebuilds only when its
// fingerprint changed. It waits for current readers before swapping. A false
// result keeps the old generation. A true result with an error means the
// swap succeeded but retiring the previous generation reported an error.
func (l *Live[T]) Reload() (bool, error) {
	l.update.Lock()
	defer l.update.Unlock()
	if l.current == nil {
		return false, fs.ErrClosed
	}
	return l.reload()
}

func (l *Live[T]) reload() (changed bool, err error) {
	candidate, err := Open(l.options)
	if err != nil {
		return false, err
	}
	defer func() {
		if !changed {
			err = errors.Join(err, candidate.Close())
		}
	}()
	if err := candidate.Verify(); err != nil {
		return false, err
	}
	key, err := candidate.Fingerprint()
	if err != nil {
		return false, err
	}
	if l.current != nil && l.current.fingerprint == key {
		return false, nil
	}
	host, err := l.build(candidate)
	if err != nil {
		return false, err
	}
	old := l.swap(&generation[T]{manager: candidate, host: host, fingerprint: key})
	changed = true
	return changed, old.close()
}

func (l *Live[T]) swap(next *generation[T]) *generation[T] {
	l.access.Lock()
	old := l.current
	l.current = next
	l.access.Unlock()
	return old
}

func (g *generation[T]) close() error {
	if g == nil {
		return nil
	}
	var err error
	if c, ok := any(g.host).(io.Closer); ok {
		err = c.Close()
	}
	return errors.Join(err, g.manager.Close())
}

// Close waits for readers, releases the current generation exactly once and
// rejects future Read and Reload calls with fs.ErrClosed.
func (l *Live[T]) Close() error {
	l.update.Lock()
	defer l.update.Unlock()
	if old := l.swap(nil); old != nil {
		l.closeErr = old.close()
	}
	return l.closeErr
}
