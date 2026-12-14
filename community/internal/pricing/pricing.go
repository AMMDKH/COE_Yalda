// Package pricing owns the itemId → Toman price list for the game's
// purchasable products and resolves each incoming webhook event to a single
// Toman amount plus a "needs human review" flag. The price list is embedded
// into the binary at build time; updating a price is an edit of
// product_prices.json plus a redeploy.
package pricing

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
)

//go:embed product_prices.json
var pricesJSON []byte

// ErrUnresolvable is returned by Resolve when an event carries no amount and
// its itemId is not in the price list. The webhook layer maps it to a 400 so
// the sender's retry queue keeps the event until a price is added.
var ErrUnresolvable = errors.New("pricing: itemId unknown and no amount sent")

// PriceList maps itemIds to Toman prices.
type PriceList struct {
	prices map[string]int64
}

// NewPriceList parses the embedded product_prices.json. A malformed file is
// an error, never a partial list.
func NewPriceList() (PriceList, error) {
	var prices map[string]int64
	if err := json.Unmarshal(pricesJSON, &prices); err != nil {
		return PriceList{}, fmt.Errorf("parse product_prices.json: %w", err)
	}
	return PriceList{prices: prices}, nil
}

// Price returns the Toman price of itemID and whether it is known.
func (p PriceList) Price(itemID string) (int64, bool) {
	v, ok := p.prices[itemID]
	return v, ok
}

// SortedPrices returns the unique Toman prices in the list, ascending. The
// Yalda page uses it for the near-miss trap: it must suggest the smallest
// purchasable pack whose price reaches the remaining amount.
func (p PriceList) SortedPrices() []int64 {
	seen := make(map[int64]bool, len(p.prices))
	out := make([]int64, 0, len(p.prices))
	for _, v := range p.prices {
		if v <= 0 || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	slices.Sort(out)
	return out
}

// Resolve turns an incoming event's itemId and optional developer amount into
// the Toman amount to store, plus whether the row must be flagged for human
// review before the grand prize:
//
//	amount sent + item known + match     → (amount,   false)
//	amount sent + item known + mismatch  → (amount,   true)   developer wins
//	amount sent + item unknown           → (amount,   true)
//	no amount  + item known              → (price,    false)
//	no amount  + item unknown            → ErrUnresolvable
//
// A nil amount means the developer did not send one.
func (p PriceList) Resolve(itemID string, amount *int64) (int64, bool, error) {
	price, known := p.prices[itemID]
	if amount == nil {
		if !known {
			return 0, false, ErrUnresolvable
		}
		return price, false, nil
	}
	if !known || *amount != price {
		return *amount, true, nil
	}
	return *amount, false, nil
}

// USDToToman converts a USD amount with the configured rate. A non-positive
// rate means USD is not configured and the caller must reject the event.
func USDToToman(amountUsd float64, rate float64) (int64, bool) {
	if rate <= 0 {
		return 0, false
	}
	return int64(math.Round(amountUsd * rate)), true
}
