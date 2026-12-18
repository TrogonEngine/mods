# Merchant trading

A merchant connects one NPC to an item used as money. Each offer links
the store to one tradeable item. The game controls access to the NPC and
decides how to display prices and confirm orders.

## Add a dock shop

For a game exposing the market schema, install Courier and add a new
folder with this `mod.json`.

```json
{"id":"shop","requires":["courier"]}
```

Use this `records.json` to give Iara a store with four servings of tea.

```json
{"records":[
  {"kind":"item","id":"shop:tea","fields":{"name":"Tea","value":2,"heal":1}},
  {"kind":"merchant","id":"shop:stall","fields":{
    "npc":"courier:iara","currency":"courier:coin","funds":100,"restock":60
  }},
  {"kind":"offer","id":"shop:tea_offer","fields":{
    "merchant":"shop:stall","item":"shop:tea","stock":4,"price":2
  }}
]}
```

- `funds` and `stock` are whole counts from 0 to 1,000,000. Each merchant
  accepts one offer per item and cannot trade its own currency. Other mods
  can add offers or patch specific prices and stock levels.
- `price` is the base price in units of the currency item. Omit it to use
  the item's value. The resulting price must be a positive whole number
  up to 1,000,000.
- `restock` sets a period from 0.01 seconds through 365 days. At every
  delivery, all stock and the merchant's funds reset to the authored
  amounts, including surpluses. Zero or omission disables deliveries.
- The catalog supports 1,024 merchants and 8,192 offers in total.

## Price movement

The target stock is the configured amount, with a minimum target of one.
For a player purchase, the price of each unit depends on the stock just
before buying it.

| Stock before purchase | Percentage of base price |
| --- | ---: |
| At most half the target | 150% |
| Above half and below target | 125% |
| At target | 100% |
| Above target through twice the target | 75% |
| Above twice the target | 50% |

Round the purchase price up. For a sale, compute the purchase price at
the stock level immediately after adding the unit. The merchant pays
three quarters of that price, rounded down with a minimum of one.
For example, buying all four teas costs 2 + 3 + 3 + 3 = 11 coins.
Splitting a purchase into separate transactions produces the same total
in the absence of intervening trades or deliveries.

## Host the market

Merge `quests.MarketSchema()` into `quests.Schema()` with `maps.Copy`. Run
both `quests.Validate(c)` and `quests.ValidateMarket(c)` in the host's
`manager.Options.ValidateContent` callback. Use one manager and one
journal per market.

```go
journal, err := quests.New(m)
if err != nil { return err }
market, err := quests.NewMarket(m, journal)
if err != nil { return err }
total, err := market.QuoteBuy("shop:stall", "shop:tea", 1)
if err != nil { return err }
if confirm(total) {
    return market.Buy("shop:stall", "shop:tea", 1)
}
```

The game supplies `confirm` and verifies proximity, permission and NPC
availability. Enumerate `market.Merchants()` and `market.Offers(merchantID)`
in stable record order. `Prices(merchantID, itemID)` previews single-unit
prices without checking funds. Use `QuoteBuy` or `QuoteSell` to check a
whole order. `Buy` and `Sell` recheck before exchanging money and goods.
Equipped units are reserved, including equipped currency. A failed trade
leaves the inventory, till and stock untouched.

For script actions targeting an offer record, resolve `market.Offer(id)`
and apply the same access checks before calling `BuyOffer(id, amount)` or
`SellOffer(id, amount)`. The first argument of `Buy` and `Sell` is the
merchant record ID, which is distinct from its NPC.

Call `market.Step(dt)` on the simulation thread with positive elapsed
game seconds, up to 365 days per step. Deliveries preserve the fractional
time until the next period. Save and restore both journal and market
chunks for the same playthrough. `market.Save()` includes the content
fingerprint, remaining stock, funds and elapsed times. `market.Restore`
validates the entire market before changing it. Include both objects'
`HashState` contributions in replay checks.
