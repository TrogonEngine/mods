// Package runtime connects the mod manager to Trogon's plugin lifecycle.
package runtime

import (
	"log/slog"

	"github.com/trogonengine/core"
	"github.com/trogonengine/mods/manager"
)

// PackProvider lets an asset plugin supply its decoder and allocation
// budget during Build. A headless game can instead pass manager.Options.
type PackProvider struct {
	OpenPack      manager.PackOpener
	MaxEntryBytes int64
}

// CapMods lets a game require a shared manager.Manager without a renderer or
// asset loaders. The asset plugin also consumes it when present.
const CapMods core.Capability = "mods.manager"

// Plugin owns a launch's packs and gameplay handlers. It publishes a
// *manager.Manager resource during Init and closes it after all consumers stop.
type Plugin struct {
	core.BasePlugin
	Options manager.Options
	Log     *slog.Logger
	manager *manager.Manager
}

// NewPlugin returns a manager for graphical games or headless simulations.
func NewPlugin(o manager.Options) *Plugin { return &Plugin{Options: o} }

func (*Plugin) ID() string                  { return "mods" }
func (*Plugin) Provides() []core.Capability { return []core.Capability{CapMods} }

func (p *Plugin) Init(app *core.App) error {
	log := p.Log
	if log == nil {
		log = slog.Default()
	}
	o := p.Options
	if provider, ok := app.Resource[PackProvider](); ok {
		if o.OpenPack == nil {
			o.OpenPack = provider.OpenPack
		}
		if limit := provider.MaxEntryBytes; limit > 0 && (o.MaxEntryBytes <= 0 || limit < o.MaxEntryBytes) {
			o.MaxEntryBytes = limit
		}
	}
	m, err := manager.Open(o)
	if err != nil {
		log.Warn("mods: starting without mods", "err", err)
		m, err = manager.Base(o)
		if err != nil {
			return err
		}
	}
	p.manager = m
	app.SetResource(m)
	for _, item := range m.List() {
		switch {
		case item.Disabled:
		case item.Problem != "":
			log.Warn("mods: skipping mod", "file", item.File, "problem", item.Problem)
		default:
			log.Info("mods: mounted", "id", item.ID, "order", item.Order, "entries", item.Entries, "script", item.Script, "records", item.Records)
		}
	}
	return nil
}

func (p *Plugin) Shutdown(app *core.App) error {
	app.RemoveResource[*manager.Manager]()
	return p.manager.Close()
}
