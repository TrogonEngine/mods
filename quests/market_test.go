package quests_test

import (
	"bytes"
	"maps"
	"math"
	"testing"

	"github.com/trogonengine/core"
	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/quests"
	"github.com/trogonengine/mods/records"
)

const (
	stall   = "@game:shop"
	blade   = "@game:blade"
	coin    = "@game:coin"
	listing = "@game:offer"
)

func marketBase() *records.Definition {
	schema := quests.Schema()
	maps.Copy(schema, quests.MarketSchema())
	return &records.Definition{Schema: schema, Base: []records.Record{
		{ID: "@game:port", Kind: "location", Fields: map[string]any{"name": "Port", "x": 0, "y": 0, "z": 0, "radius": 1}},
		{ID: "@game:trader", Kind: "npc", Fields: map[string]any{"name": "Ana", "greeting": "Hi", "thanks": "Bye", "home": "@game:port"}},
		{ID: coin, Kind: "item", Fields: map[string]any{"name": "Coin", "value": 1, "slot": "purse"}},
		{ID: blade, Kind: "item", Fields: map[string]any{"name": "Sword", "value": 8, "slot": "hand"}},
		{ID: stall, Kind: "merchant", Fields: map[string]any{"npc": "@game:trader", "currency": coin, "funds": 100, "restock": 5}},
		{ID: listing, Kind: "offer", Fields: map[string]any{"merchant": stall, "item": blade, "stock": 4}},
	}}
}

func newMarket(t *testing.T, d *records.Definition) (*quests.Market, *quests.Journal) {
	t.Helper()
	m, err := manager.Base(manager.Options{Content: d, ValidateContent: quests.ValidateMarket})
	check(t, err)
	t.Cleanup(func() { m.Close() })
	j, err := quests.New(m)
	check(t, err)
	e, err := quests.NewMarket(m, j)
	check(t, err)
	return e, j
}

func economyHash(m *quests.Market, j *quests.Journal) uint64 {
	h := core.NewStateHasher(0)
	m.HashState(&h)
	j.HashState(&h)
	return h.Sum64()
}

func TestMarketMarginalPrices(t *testing.T) {
	d := marketBase()
	m, j := newMarket(t, d)
	split, k := newMarket(t, d)
	check(t, j.Give(coin, 100))
	check(t, k.Give(coin, 100))
	m.Merchants()[0].Funds = 0
	m.Offers(stall)[0].Price = 100
	for _, want := range []int{8, 10, 12, 12} {
		price, _, ok := split.Prices(stall, blade)
		if !ok || price != want {
			t.Fatal(price, want)
		}
		check(t, split.BuyOffer(listing, 1))
	}
	before := economyHash(m, j)
	quote, err := m.QuoteBuy(stall, blade, 4)
	check(t, err)
	if quote != 42 || before != economyHash(m, j) {
		t.Fatal("incorrect quote", quote)
	}
	check(t, m.Buy(stall, blade, 4))
	if m.Stock(stall, blade) != 0 || m.Funds(stall) != 142 || j.Count(coin) != 58 || j.Count(blade) != 4 || economyHash(m, j) != economyHash(split, k) {
		t.Fatal("bulk purchase diverged")
	}
	if buy, sell, ok := m.Prices(stall, blade); !ok || buy != 0 || sell != 9 {
		t.Fatal(buy, sell, ok)
	}
	for range 4 {
		check(t, split.SellOffer(listing, 1))
	}
	quote, err = m.QuoteSell(stall, blade, 4)
	check(t, err)
	check(t, m.Sell(stall, blade, 4))
	if quote != 31 || j.Count(coin) != 89 || m.Funds(stall) != 111 || economyHash(m, j) != economyHash(split, k) {
		t.Fatal("bulk sale diverged", quote)
	}
	check(t, j.Give(blade, 5))
	check(t, m.Sell(stall, blade, 5))
	if buy, sell, _ := m.Prices(stall, blade); buy != 4 || sell != 3 {
		t.Fatal("surplus", buy, sell)
	}
}

func TestMarketRejectsUnfundedAndReserved(t *testing.T) {
	m, j := newMarket(t, marketBase())
	check(t, j.Give(coin, 8))
	check(t, j.Equip(coin))
	check(t, j.Give(blade, 1))
	check(t, j.Equip(blade))
	before := economyHash(m, j)
	for _, n := range []int{-1, 0, 1, 5, math.MaxInt} {
		if m.Buy(stall, blade, n) == nil || m.Sell(stall, blade, n) == nil || m.BuyOffer("bad", n) == nil || m.SellOffer("bad", n) == nil || economyHash(m, j) != before {
			t.Fatal("invalid trade or spent equipped unit", n)
		}
	}
	check(t, j.Give(coin, 1))
	check(t, m.BuyOffer(listing, 1))
	check(t, m.SellOffer(listing, 1))
	if j.Count(blade) != 1 || j.Available(blade) != 0 || j.Equipment()["purse"] != coin {
		t.Fatal("gear lost")
	}
	d := marketBase()
	d.Base[4].Fields["funds"] = 0
	empty, j := newMarket(t, d)
	check(t, j.Give(blade, 1))
	if empty.Sell(stall, blade, 1) == nil || j.Count(blade) != 1 {
		t.Fatal("paid with empty till")
	}
}

func TestMarketLimits(t *testing.T) {
	for _, tc := range []struct {
		funds, coins, items, stock, price, n int
		sell                                 bool
	}{
		{999999, 100, 0, 2, 10, 1, false},
		{100, 1000000, 1, 2, 10, 1, true},
		{100, 100, 1000000, 2, 10, 1, false},
		{100, 0, 1, 1000000, 10, 1, true},
		{0, 1000000, 0, 1000000, 1000000, 1000000, false},
		{1000000, 0, 1000000, 0, 1000000, 1000000, true},
	} {
		d := marketBase()
		d.Base[4].Fields["funds"] = tc.funds
		d.Base[5].Fields["stock"], d.Base[5].Fields["price"] = tc.stock, tc.price
		m, j := newMarket(t, d)
		if tc.coins != 0 {
			check(t, j.Give(coin, tc.coins))
		}
		if tc.items != 0 {
			check(t, j.Give(blade, tc.items))
		}
		f := m.Buy
		if tc.sell {
			f = m.Sell
		}
		before := economyHash(m, j)
		if f(stall, blade, tc.n) == nil || economyHash(m, j) != before {
			t.Fatal("overflowing transaction", tc)
		}
	}
}

func TestMarketRestockAndReplay(t *testing.T) {
	d := marketBase()
	m, j := newMarket(t, d)
	check(t, j.Give(coin, 100))
	check(t, m.Buy(stall, blade, 2))
	check(t, m.Step(2.5))
	data, err := m.Save()
	check(t, err)
	other, k := newMarket(t, d)
	check(t, k.Restore(snapshot(t, j)))
	check(t, other.Restore(data))
	if economyHash(m, j) != economyHash(other, k) {
		t.Fatal("lost market state")
	}
	before := economyHash(m, j)
	for _, dt := range []float64{-1, 0, math.NaN(), math.Inf(1)} {
		if m.Step(dt) == nil || economyHash(m, j) != before {
			t.Fatal("bad time accepted", dt)
		}
	}
	for key, val := range map[string]string{
		`"stock":2`: `"stock":-1`, `"funds":118`: `"funds":null`,
		`"elapsed":2.5`: `"elapsed":5`, listing: "unknown", stall: "wrong",
	} {
		bad := bytes.Replace(data, []byte(key), []byte(val), 1)
		if bytes.Equal(data, bad) || m.Restore(bad) == nil || economyHash(m, j) != before {
			t.Fatalf("bad restore %s", bad)
		}
	}
	for _, s := range []*quests.Market{m, other} {
		check(t, s.Step(12))
		if s.Stock(stall, blade) != 4 || s.Funds(stall) != 100 {
			t.Fatal("delivery missing")
		}
		check(t, s.Buy(stall, blade, 1))
		check(t, s.Step(.5))
		if s.Stock(stall, blade) != 4 {
			t.Fatal("lost elapsed remainder")
		}
	}
	if economyHash(m, j) != economyHash(other, k) || j.Count(blade) != 3 {
		t.Fatal("replay diverged")
	}
	d.Base[4].Fields["restock"] = 0
	permanent, p := newMarket(t, d)
	if permanent.Restore(data) == nil {
		t.Fatal("mismatched content accepted")
	}
	check(t, p.Give(coin, 100))
	check(t, permanent.Buy(stall, blade, 1))
	check(t, permanent.Step(1000))
	if permanent.Stock(stall, blade) != 3 {
		t.Fatal("disabled restock ran")
	}
}

func TestMarketRecordValidation(t *testing.T) {
	for _, tc := range []struct {
		i int
		k string
		v any
	}{
		{3, "value", 1.5}, {3, "value", 0}, {4, "funds", 1.5}, {4, "restock", .001},
		{5, "stock", .1}, {5, "price", 2.5}, {5, "item", coin},
	} {
		d := marketBase()
		d.Base[tc.i].Fields[tc.k] = tc.v
		c, err := records.New(*d)
		check(t, err)
		if quests.ValidateMarket(c) == nil {
			t.Fatal("accepted", tc)
		}
	}
	d := marketBase()
	second := d.Base[5]
	second.ID = "@game:other"
	d.Base = append(d.Base, second)
	c, err := records.New(*d)
	check(t, err)
	if quests.ValidateMarket(c) == nil {
		t.Fatal("duplicate offer accepted")
	}
}
