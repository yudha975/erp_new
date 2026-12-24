package payroll

import "testing"

func TestAmountInWords(t *testing.T) {
	cases := []struct {
		amount int64
		want   string
	}{
		{0, "Nol rupiah"},
		{1, "Satu rupiah"},
		{11, "Sebelas rupiah"},
		{12, "Dua belas rupiah"},
		{20, "Dua puluh rupiah"},
		{21, "Dua puluh satu rupiah"},
		{100, "Seratus rupiah"},
		{101, "Seratus satu rupiah"},
		{150, "Seratus lima puluh rupiah"},
		{1000, "Seribu rupiah"},
		{1500, "Seribu lima ratus rupiah"},
		{1_000_000, "Satu juta rupiah"},
		{5_700_000, "Lima juta tujuh ratus ribu rupiah"},
		{1_234_567, "Satu juta dua ratus tiga puluh empat ribu lima ratus enam puluh tujuh rupiah"},
		{12_345_678, "Dua belas juta tiga ratus empat puluh lima ribu enam ratus tujuh puluh delapan rupiah"},
		{1_000_000_000, "Satu miliar rupiah"},
	}

	for _, c := range cases {
		if got := AmountInWords(c.amount); got != c.want {
			t.Errorf("AmountInWords(%d) = %q, want %q", c.amount, got, c.want)
		}
	}
}
