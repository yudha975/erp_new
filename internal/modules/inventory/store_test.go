package inventory

import "testing"

func TestLowStockAndValue(t *testing.T) {
	cases := []struct {
		qty, min float64
		cost     int64
		wantLow  bool
		wantVal  int64
	}{
		{100, 50, 3500, false, 350_000},
		{50, 50, 3500, true, 175_000}, // at the minimum counts as low
		{10, 50, 3500, true, 35_000},
		{0, 0, 3500, false, 0}, // no minimum configured → never "low"
		{1200.5, 500, 3000, false, 3_601_500},
	}

	for _, c := range cases {
		item := Item{StockQty: c.qty, MinQty: c.min, Cost: c.cost}
		if got := item.LowStock(); got != c.wantLow {
			t.Errorf("LowStock(qty=%v,min=%v) = %v, want %v", c.qty, c.min, got, c.wantLow)
		}
		if got := item.StockValue(); got != c.wantVal {
			t.Errorf("StockValue(qty=%v,cost=%d) = %d, want %d", c.qty, c.cost, got, c.wantVal)
		}
	}
}

func TestOpnameDifference(t *testing.T) {
	counted := 12.0
	line := OpnameLine{SystemQty: 8, CountedQty: &counted}
	if diff := line.Difference(); diff == nil || *diff != 4 {
		t.Fatalf("difference = %v, want +4", diff)
	}

	lower := 60.0
	short := OpnameLine{SystemQty: 62, CountedQty: &lower}
	if diff := short.Difference(); diff == nil || *diff != -2 {
		t.Fatalf("difference = %v, want -2", diff)
	}

	if diff := (OpnameLine{SystemQty: 5}).Difference(); diff != nil {
		t.Fatalf("uncounted line must have no difference, got %v", *diff)
	}
}

func TestFormatQty(t *testing.T) {
	cases := []struct {
		input float64
		want  string
	}{
		{120, "120"},
		{120.5, "120.5"},
		{120.0, "120"},
		{0, "0"},
		{1500.25, "1500.25"},
	}
	for _, c := range cases {
		if got := formatQty(c.input); got != c.want {
			t.Errorf("formatQty(%v) = %q, want %q", c.input, got, c.want)
		}
	}
}
