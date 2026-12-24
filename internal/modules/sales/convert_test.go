package sales

import "testing"

// TestCanConvert pins the rule that lets a parked prospect come back: without
// this, a prospect could never be turned into a work order and its data would
// have to be re-typed as a brand new order.
func TestCanConvert(t *testing.T) {
	wo := int64(7)

	cases := []struct {
		name     string
		status   string
		coverage string
		woID     *int64
		want     bool
	}{
		{"pending and covered", "pending", "covered", nil, true},
		{"pending but uncovered", "pending", "prospect", nil, false},
		{"parked prospect, now covered", "prospek", "covered", nil, true},
		{"parked prospect, still uncovered", "prospek", "prospect", nil, false},
		{"already converted", "aktif", "covered", &wo, false},
		{"cancelled", "cancelled", "covered", nil, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o := Order{Status: tc.status, CoverageStatus: tc.coverage, WOID: tc.woID}
			if got := CanConvert(o); got != tc.want {
				t.Fatalf("CanConvert(%s/%s, wo=%v) = %v, want %v", tc.status, tc.coverage, tc.woID, got, tc.want)
			}
		})
	}
}

// TestRegistrationCarry pins the marker rule: once a client has registered, a later
// order without a signup fee must not erase that. Clearing it is a deliberate edit
// on the customer form.
func TestRegistrationCarry(t *testing.T) {
	cases := []struct {
		customer bool
		order    bool
		want     bool
	}{
		{false, false, false},
		{false, true, true},
		{true, false, true},
		{true, true, true},
	}
	for _, tc := range cases {
		if got := RegistrationCarry(tc.customer, tc.order); got != tc.want {
			t.Fatalf("RegistrationCarry(%v, %v) = %v, want %v", tc.customer, tc.order, got, tc.want)
		}
	}
}

func TestRegistrationAndPaymentLabels(t *testing.T) {
	if got := RegistrationLabel(true); got != "Registrasi" {
		t.Fatalf("label for a registered client = %q", got)
	}
	if got := RegistrationLabel(false); got != "Tanpa registrasi" {
		t.Fatalf("label for a non-registered client = %q", got)
	}
	// Payments are optional, so "no upfront payment" must read as a real choice.
	if got := PaymentTypeLabel("none"); got != "Tanpa pembayaran di muka" {
		t.Fatalf("label for no payment = %q", got)
	}
}

// TestRegistrationState pins the paid indicator: it is derived from the recorded
// payments, so it cannot drift away from the ledger — deleting the payment puts the
// client back to unpaid.
func TestRegistrationState(t *testing.T) {
	cases := []struct {
		name    string
		withReg bool
		paid    int64
		fee     int64
		want    string
	}{
		{"not registered at all", false, 0, 150000, RegistrationNone},
		{"registered, nothing paid", true, 0, 150000, RegistrationUnpaid},
		{"partially paid", true, 100000, 150000, RegistrationUnpaid},
		{"paid in full", true, 150000, 150000, RegistrationPaid},
		{"overpaid", true, 200000, 150000, RegistrationPaid},
		{"no fee configured but a payment recorded", true, 50000, 0, RegistrationPaid},
		{"no fee and no payment", true, 0, 0, RegistrationUnpaid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RegistrationState(tc.withReg, tc.paid, tc.fee); got != tc.want {
				t.Fatalf("RegistrationState(%v, %d, %d) = %q, want %q", tc.withReg, tc.paid, tc.fee, got, tc.want)
			}
		})
	}

	if got := RegistrationStateLabel(RegistrationPaid); got != "Registrasi lunas" {
		t.Fatalf("paid label = %q", got)
	}
	if got := RegistrationStateLabel(RegistrationUnpaid); got != "Registrasi belum dibayar" {
		t.Fatalf("unpaid label = %q", got)
	}
	if got := RegistrationStateTone(RegistrationUnpaid); got != "warning" {
		t.Fatalf("unpaid tone = %q", got)
	}
}
