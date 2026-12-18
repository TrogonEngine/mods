package manager_test

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"testing"
	"time"

	"github.com/trogonengine/mods/manager"
)

func TestLiveRejectionsAndDisable(t *testing.T) {
	o := options(t)
	dir := filepath.Join(o.Dir, "coin")
	folder(t, dir, `{"id":"coin"}`, "")
	set := func(value int) {
		write(t, filepath.Join(dir, "records.json"), fmt.Appendf(nil, `{"records":[{"kind":"item","id":"@game:coin","fields":{"value":%d}}]}`, value))
	}
	set(2)
	rejected := errors.New("game rejected candidate")
	builds := 0
	type state struct{ price, counter int }
	build := func(m *manager.Manager) (*state, error) {
		builds++
		entry, _ := m.Records().Get("@game:coin")
		value := int(entry.Fields["value"].(float64))
		if value == 13 {
			return nil, rejected
		}
		return &state{price: value}, nil
	}
	live, err := manager.NewLive(o, build)
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	check := func(price, counter int) {
		t.Helper()
		err := live.Read(func(m *manager.Manager, s *state) error {
			e, _ := m.Records().Get("@game:coin")
			if s.price != price || s.counter != counter || e.Fields["value"] != float64(price) {
				return fmt.Errorf("state mismatch %+v %v", s, e)
			}
			s.counter++
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	check(2, 0)
	if changed, err := live.Reload(); changed || err != nil || builds != 1 {
		t.Fatal(changed, err, builds)
	}
	check(2, 1)
	set(13)
	if changed, err := live.Reload(); changed || !errors.Is(err, rejected) || builds != 2 {
		t.Fatal(changed, err)
	}
	check(2, 2)
	set(1000)
	if changed, err := live.Reload(); changed || err == nil || builds != 2 {
		t.Fatal(changed, err)
	}
	check(2, 3)
	if bad, err := manager.NewLive(o, build); bad != nil || err == nil {
		t.Fatal("accepted invalid initial content")
	}
	if err := o.SetEnabled("coin", false); err != nil {
		t.Fatal(err)
	}
	if changed, err := live.Reload(); !changed || err != nil {
		t.Fatal(changed, err)
	}
	check(1, 0)
	set(8)
	if changed, err := live.Reload(); changed || err != nil {
		t.Fatal(changed, err)
	}
	check(1, 1)
	if err := o.SetEnabled("coin", true); err != nil {
		t.Fatal(err)
	}
	if changed, err := live.Reload(); !changed || err != nil {
		t.Fatal(changed, err)
	}
	check(8, 0)
	if _, err := manager.NewLive[int](o, nil); err == nil {
		t.Fatal("accepted missing constructor")
	}
}

type liveHost struct {
	source    io.ReaderAt
	closes    int
	retireErr error
}

func (h *liveHost) Close() error {
	h.closes++
	if _, err := h.source.ReadAt(make([]byte, 1), 0); err != nil {
		return fmt.Errorf("pack closed before host: %w", err)
	}
	return h.retireErr
}

func TestLiveDrainsReadersAndClosesPacks(t *testing.T) {
	o := options(t)
	pack(t, filepath.Join(o.Dir, "art.pak"), "first")
	var handles []io.ReaderAt
	o.OpenPack = func(r io.ReaderAt, n int64, remaining int, limit int64) (manager.Pack, error) {
		handles = append(handles, r)
		return openFixture(r, n, remaining, limit)
	}
	ready := make(chan struct{})
	var hosts []*liveHost
	retired := errors.New("retired with warning")
	rejected := errors.New("rejected")
	reject := false
	live, err := manager.NewLive(o, func(*manager.Manager) (*liveHost, error) {
		if reject {
			return nil, rejected
		}
		h := &liveHost{source: handles[len(handles)-1]}
		hosts = append(hosts, h)
		if len(hosts) == 1 {
			h.retireErr = retired
		} else {
			close(ready)
		}
		return h, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	assertOpen := func(index int, open bool) {
		t.Helper()
		_, err := handles[index].ReadAt(make([]byte, 1), 0)
		if (err == nil) != open {
			t.Fatalf("pack handle %d: open=%v, err=%v", index, open, err)
		}
	}
	if changed, err := live.Reload(); changed || err != nil {
		t.Fatal(changed, err)
	}
	assertOpen(0, true)
	assertOpen(1, false)
	write(t, filepath.Join(o.Dir, "bad.pak"), []byte("invalid"))
	if changed, err := live.Reload(); changed || err == nil {
		t.Fatal("corrupt pack published")
	}
	assertOpen(2, false)
	assertOpen(3, false)
	assertOpen(0, true)
	if err := o.SetEnabled("bad", false); err != nil {
		t.Fatal(err)
	}
	folder(t, filepath.Join(o.Dir, "dash"), `{"id":"dash"}`, "func tick() { speed = 4 }")
	reject = true
	if changed, err := live.Reload(); changed || !errors.Is(err, rejected) {
		t.Fatal(changed, err)
	}
	for i := 4; i < len(handles); i++ {
		assertOpen(i, false)
	}
	reject = false
	published := len(handles)

	type result struct {
		changed bool
		err     error
	}
	done := make(chan result, 1)
	err = live.Read(func(_ *manager.Manager, h *liveHost) error {
		go func() {
			changed, err := live.Reload()
			done <- result{changed, err}
		}()
		select {
		case <-ready:
		case r := <-done:
			return fmt.Errorf("reload ended while reading: %v", r)
		case <-time.After(5 * time.Second):
			return errors.New("builder stalled behind reader")
		}
		assertOpen(0, true)
		if h.closes != 0 {
			return errors.New("host closed while reading")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	r := <-done
	if !r.changed || !errors.Is(r.err, retired) || hosts[0].closes != 1 {
		t.Fatal(r, hosts[0])
	}
	assertOpen(0, false)
	assertOpen(published, true)
	if err := live.Read(func(m *manager.Manager, h *liveHost) error {
		if h != hosts[1] || !m.Handles("tick") {
			return errors.New("missing new host")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := live.Close(); err != nil {
			t.Fatal(err)
		}
	}
	assertOpen(published, false)
	if hosts[1].closes != 1 {
		t.Fatal("double close")
	}
	if err := live.Read(nil); !errors.Is(err, fs.ErrClosed) {
		t.Fatal(err)
	}
	if changed, err := live.Reload(); changed || !errors.Is(err, fs.ErrClosed) {
		t.Fatal(changed, err)
	}
}
