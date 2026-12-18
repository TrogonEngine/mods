package quests

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"

	"github.com/trogonengine/mods/manager"
	"github.com/trogonengine/mods/records"
)

const (
	MaxMerchants = 1024
	MaxOffers    = 8192
	maxSeconds   = 365 * 86400
)

// MarketSchema is optional. Merge these kinds into Schema to enable stores.
func MarketSchema() records.Schema {
	item := records.Field{Type: records.Ref, Target: "item"}
	count := records.Field{Type: records.Number, Max: maxStack}
	return records.Schema{
		"merchant": {
			"npc": {Type: records.Ref, Target: "npc"}, "currency": item, "funds": count,
			"restock": {Type: records.Number, Max: maxSeconds, Optional: true},
		},
		"offer": {
			"merchant": {Type: records.Ref, Target: "merchant"}, "item": item, "stock": count,
			"price": {Type: records.Number, Min: 1, Max: maxStack, Optional: true},
		},
	}
}

// Merchant is a detached view. Funds is the current till. Restock is the
// period in seconds, or zero for a store without automatic deliveries.
type Merchant struct {
	ID, NPC, Currency string
	Funds             int
	Restock           float64
}

// Offer names a good, its base price and the merchant's current supply.
type Offer struct {
	ID, Merchant, Item string
	Stock, Price       int
}

type product struct {
	Offer
	initial int
}

type shop struct {
	Merchant
	initial int
	elapsed float64
	offers  []*product
	byItem  map[string]*product
}

// Market belongs to a single game thread and trades against one Journal.
// All IDs used in transactions are merchant and item record IDs.
type Market struct {
	manager *manager.Manager
	journal *Journal
	shops   []*shop
	byID    map[string]*shop
	byOffer map[string]*product
}

// ValidateMarket checks the final offers and tills in the resolved catalog.
// Use alongside Validate in manager.Options.ValidateContent.
func ValidateMarket(c *records.Catalog) error {
	_, err := compileMarket(c)
	return err
}

// NewMarket starts a fresh economy for the same manager as the journal.
func NewMarket(m *manager.Manager, j *Journal) (*Market, error) {
	if m == nil || j == nil || j.session == nil {
		return nil, errors.New("market needs a manager and journal")
	}
	out, err := compileMarket(m.Records())
	if err != nil {
		return nil, err
	}
	for _, s := range out.shops {
		if _, ok := j.items[s.Currency]; !ok {
			return nil, fmt.Errorf("merchant %q: unknown journal currency", s.ID)
		}
		for _, o := range s.offers {
			if _, ok := j.items[o.Item]; !ok {
				return nil, fmt.Errorf("offer %q: unknown journal item", o.ID)
			}
		}
	}
	out.manager, out.journal = m, j
	return out, nil
}

func compileMarket(c *records.Catalog) (*Market, error) {
	if c == nil {
		return nil, errors.New("missing market schema")
	}
	schema, required := c.Schema(), MarketSchema()
	required["item"] = records.Kind{"value": Schema()["item"]["value"]}
	for _, kind := range slices.Sorted(maps.Keys(required)) {
		for _, key := range slices.Sorted(maps.Keys(required[kind])) {
			if schema[kind][key] != required[kind][key] {
				return nil, fmt.Errorf("unexpected market field %s.%s", kind, key)
			}
		}
	}
	m := &Market{byID: map[string]*shop{}, byOffer: map[string]*product{}}
	merchants, offers := c.List("merchant"), c.List("offer")
	if len(merchants) > MaxMerchants || len(offers) > MaxOffers {
		return nil, fmt.Errorf("market exceeds %d merchants or %d offers", MaxMerchants, MaxOffers)
	}
	for _, e := range merchants {
		funds, err := whole(e, "funds", 0)
		if err != nil {
			return nil, err
		}
		period, _ := e.Fields["restock"].(float64)
		if period > 0 && period < .01 {
			return nil, fmt.Errorf("%s: restock must be zero or at least 0.01 seconds", e.ID)
		}
		s := &shop{Merchant: Merchant{
			ID: e.ID, NPC: e.Fields["npc"].(string), Currency: e.Fields["currency"].(string),
			Funds: funds, Restock: period,
		}, initial: funds, byItem: map[string]*product{}}
		m.shops = append(m.shops, s)
		m.byID[e.ID] = s
	}
	for _, e := range offers {
		s := m.byID[e.Fields["merchant"].(string)]
		item := e.Fields["item"].(string)
		if s == nil || item == s.Currency || s.byItem[item] != nil {
			return nil, fmt.Errorf("%s: unknown merchant, duplicate item or trading own currency", e.ID)
		}
		stock, err := whole(e, "stock", 0)
		if err != nil {
			return nil, err
		}
		price, err := whole(e, "price", 0)
		if err != nil {
			return nil, err
		}
		if price == 0 {
			it, _ := c.Get(item)
			price, err = whole(it, "value", 0)
			if err != nil || price < 1 {
				return nil, fmt.Errorf("%s: supply a positive whole price for %q", e.ID, item)
			}
		}
		o := &product{Offer: Offer{ID: e.ID, Merchant: s.ID, Item: item, Stock: stock, Price: price}, initial: stock}
		s.byItem[item] = o
		m.byOffer[e.ID] = o
		s.offers = append(s.offers, o)
	}
	return m, nil
}

// Merchants returns a detached list in stable merchant ID order.
func (m *Market) Merchants() []Merchant {
	out := make([]Merchant, len(m.shops))
	for i, s := range m.shops {
		out[i] = s.Merchant
	}
	return out
}

// Offers returns a detached list in stable offer ID order.
func (m *Market) Offers(merchant string) []Offer {
	s := m.byID[merchant]
	if s == nil {
		return nil
	}
	out := make([]Offer, len(s.offers))
	for i, o := range s.offers {
		out[i] = o.Offer
	}
	return out
}

func (m *Market) Funds(merchant string) int {
	if s := m.byID[merchant]; s != nil {
		return s.Funds
	}
	return 0
}

func (m *Market) Stock(merchant, item string) int {
	if s := m.byID[merchant]; s != nil && s.byItem[item] != nil {
		return s.byItem[item].Stock
	}
	return 0
}

// total prices stock positions (low, high] in at most five bands, even
// for million-unit orders. Charging the same marginal units in reverse
// on sale keeps split and bulk transactions identical.
func (o *product) total(low, high int, sale bool) int64 {
	target := max(1, o.initial)
	var result int64
	band := func(end, percent int) {
		if end <= low {
			return
		}
		price := (o.Price*percent + 99) / 100
		if sale {
			price = max(1, price*3/4)
		}
		next := min(end, high)
		result += int64(next-low) * int64(price)
		low = next
	}
	band(target/2, 150)
	band(target-1, 125)
	band(target, 100)
	band(2*target, 75)
	band(maxStack, 50)
	return result
}

// Prices reports one-unit prices from the player's perspective, ignoring
// cash and inventory. Zero marks a sold-out or full stack. Unknown offers
// return ok=false. QuoteBuy and QuoteSell check the entire transaction.
func (m *Market) Prices(merchant, item string) (buy, sell int, ok bool) {
	s := m.byID[merchant]
	if s == nil || s.byItem[item] == nil {
		return 0, 0, false
	}
	o := s.byItem[item]
	if o.Stock > 0 {
		buy = int(o.total(o.Stock-1, o.Stock, false))
	}
	if o.Stock < maxStack {
		sell = int(o.total(o.Stock, o.Stock+1, true))
	}
	return buy, sell, true
}

func (m *Market) quote(merchant, item string, amount int, sale bool) (int, error) {
	s := m.byID[merchant]
	if s == nil || s.byItem[item] == nil {
		return 0, fmt.Errorf("merchant %q has no offer for %q", merchant, item)
	}
	if amount < 1 || amount > maxStack {
		return 0, fmt.Errorf("invalid trade amount %d", amount)
	}
	o, j := s.byItem[item], m.journal
	if sale {
		if amount > j.Available(item) || amount > maxStack-o.Stock {
			return 0, errors.New("insufficient unequipped items or merchant stock space")
		}
		total := o.total(o.Stock, o.Stock+amount, true)
		if total > int64(s.Funds) || total > int64(maxStack-j.Count(s.Currency)) {
			return 0, errors.New("insufficient merchant funds or player currency space")
		}
		return int(total), nil
	}
	if amount > o.Stock || amount > maxStack-j.Count(item) {
		return 0, errors.New("insufficient stock or player inventory space")
	}
	total := o.total(o.Stock-amount, o.Stock, false)
	if total > int64(j.Available(s.Currency)) || total > int64(maxStack-s.Funds) {
		return 0, errors.New("insufficient player funds or merchant currency space")
	}
	return int(total), nil
}

func (m *Market) QuoteBuy(merchant, item string, amount int) (int, error) {
	return m.quote(merchant, item, amount, false)
}
func (m *Market) QuoteSell(merchant, item string, amount int) (int, error) {
	return m.quote(merchant, item, amount, true)
}

// Buy rechecks the purchase and transfers the goods and money together.
func (m *Market) Buy(merchant, item string, amount int) error {
	total, err := m.QuoteBuy(merchant, item, amount)
	if err != nil {
		return err
	}
	s := m.byID[merchant]
	m.journal.spend(s.Currency, total)
	m.journal.inventory[item] += amount
	s.Funds += total
	s.byItem[item].Stock -= amount
	return nil
}

// Sell transfers only unequipped units. Failure leaves both sides unchanged.
func (m *Market) Sell(merchant, item string, amount int) error {
	total, err := m.QuoteSell(merchant, item, amount)
	if err != nil {
		return err
	}
	s := m.byID[merchant]
	m.journal.spend(item, amount)
	m.journal.inventory[s.Currency] += total
	s.Funds -= total
	s.byItem[item].Stock += amount
	return nil
}

// Offer resolves an authored offer for interaction checks or a price display.
func (m *Market) Offer(id string) (Offer, bool) {
	o := m.byOffer[id]
	if o == nil {
		return Offer{}, false
	}
	return o.Offer, true
}

// BuyOffer takes a stable offer ID, suitable for script action targets.
func (m *Market) BuyOffer(offer string, n int) error {
	o, ok := m.Offer(offer)
	if !ok {
		return fmt.Errorf("unknown offer %q", offer)
	}
	return m.Buy(o.Merchant, o.Item, n)
}

// SellOffer applies the same checks as Sell.
func (m *Market) SellOffer(offer string, n int) error {
	o, ok := m.Offer(offer)
	if !ok {
		return fmt.Errorf("unknown offer %q", offer)
	}
	return m.Sell(o.Merchant, o.Item, n)
}

// Step advances the economy by game seconds. Each delivery resets the till
// and stock to their configured values. Skip whole periods in constant time.
func (m *Market) Step(dt float64) error {
	if !(dt > 0 && dt <= maxSeconds) {
		return fmt.Errorf("invalid market step %g", dt)
	}
	for _, s := range m.shops {
		if s.Restock == 0 {
			continue
		}
		s.elapsed += dt
		if s.elapsed < s.Restock-1e-9 {
			continue
		}
		s.elapsed = math.Mod(s.elapsed, s.Restock)
		if s.elapsed >= s.Restock-1e-9 || s.elapsed < 1e-9 {
			s.elapsed = 0
		}
		s.Funds = s.initial
		for _, o := range s.offers {
			o.Stock = o.initial
		}
	}
	return nil
}
