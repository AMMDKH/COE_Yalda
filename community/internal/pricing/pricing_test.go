package pricing

import (
	"errors"
	"testing"
)

// int64Ptr is a test helper for optional amounts in Resolve.
func int64Ptr(v int64) *int64 { return &v }

func TestNewPriceListLoadsAllEntries(t *testing.T) {
	p, err := NewPriceList()
	if err != nil {
		t.Fatalf("NewPriceList: %v", err)
	}

	cases := []struct {
		item string
		want int64
	}{
		{"com.leme.coe.supergift.00808", 3775000},
		{"com.leme.coe.rechargegold.01", 35000},
		{"__price_based_32000", 3200},
	}
	for _, c := range cases {
		got, ok := p.Price(c.item)
		if !ok {
			t.Errorf("Price(%q): key not found", c.item)
			continue
		}
		if got != c.want {
			t.Errorf("Price(%q) = %d, want %d", c.item, got, c.want)
		}
	}

	if _, ok := p.Price("com.leme.coe.not.a.real.item"); ok {
		t.Error("Price(unknown key) found, want not found")
	}
}

func TestResolveRules(t *testing.T) {
	p, err := NewPriceList()
	if err != nil {
		t.Fatalf("NewPriceList: %v", err)
	}

	cases := []struct {
		name       string
		item       string
		amount     *int64
		wantToman  int64
		wantFlag   bool
		wantErr    error
	}{
		{
			name:      "amount matches known item",
			item:      "com.leme.coe.rechargegold.01",
			amount:    int64Ptr(35000),
			wantToman: 35000,
		},
		{
			name:      "amount differs from known item",
			item:      "com.leme.coe.rechargegold.01",
			amount:    int64Ptr(50000),
			wantToman: 50000,
			wantFlag:  true,
		},
		{
			name:      "amount with unknown item",
			item:      "com.leme.coe.unknown.item",
			amount:    int64Ptr(50000),
			wantToman: 50000,
			wantFlag:  true,
		},
		{
			name:      "no amount, known item",
			item:      "com.leme.coe.rechargegold.01",
			wantToman: 35000,
		},
		{
			name:    "no amount, unknown item",
			item:    "com.leme.coe.unknown.item",
			wantErr: ErrUnresolvable,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			toman, flagged, err := p.Resolve(c.item, c.amount)
			if !errors.Is(err, c.wantErr) {
				t.Fatalf("Resolve(%q, %v) err = %v, want %v", c.item, c.amount, err, c.wantErr)
			}
			if toman != c.wantToman {
				t.Errorf("Resolve toman = %d, want %d", toman, c.wantToman)
			}
			if flagged != c.wantFlag {
				t.Errorf("Resolve flagged = %v, want %v", flagged, c.wantFlag)
			}
		})
	}
}

func TestUSDToToman(t *testing.T) {
	if got, ok := USDToToman(2.99, 100000); !ok || got != 299000 {
		t.Errorf("USDToToman(2.99, 100000) = (%d, %v), want (299000, true)", got, ok)
	}
	if got, ok := USDToToman(2.99, 0); ok || got != 0 {
		t.Errorf("USDToToman(2.99, 0) = (%d, %v), want (0, false)", got, ok)
	}
	if got, ok := USDToToman(2.99, -5); ok || got != 0 {
		t.Errorf("USDToToman(2.99, -5) = (%d, %v), want (0, false)", got, ok)
	}
}
