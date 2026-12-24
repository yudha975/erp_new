package payroll

import "strings"

// AmountInWords renders an amount as Indonesian words, the way payslips and
// invoices normally show it ("Terbilang: Lima juta tujuh ratus ribu rupiah").
func AmountInWords(amount int64) string {
	if amount == 0 {
		return "Nol rupiah"
	}
	if amount < 0 {
		return "Minus " + strings.ToLower(AmountInWords(-amount))
	}
	words := terbilang(amount)
	words = strings.Join(strings.Fields(words), " ")
	return strings.ToUpper(words[:1]) + words[1:] + " rupiah"
}

var units = []string{
	"nol", "satu", "dua", "tiga", "empat", "lima",
	"enam", "tujuh", "delapan", "sembilan", "sepuluh", "sebelas",
}

func terbilang(n int64) string {
	switch {
	case n < 12:
		return units[n]
	case n < 20:
		return terbilang(n-10) + " belas"
	case n < 100:
		return terbilang(n/10) + " puluh" + tail(n%10)
	case n < 200:
		return "seratus" + tail(n-100)
	case n < 1000:
		return terbilang(n/100) + " ratus" + tail(n%100)
	case n < 2000:
		return "seribu" + tail(n-1000)
	case n < 1_000_000:
		return terbilang(n/1000) + " ribu" + tail(n%1000)
	case n < 1_000_000_000:
		return terbilang(n/1_000_000) + " juta" + tail(n%1_000_000)
	case n < 1_000_000_000_000:
		return terbilang(n/1_000_000_000) + " miliar" + tail(n%1_000_000_000)
	default:
		return terbilang(n/1_000_000_000_000) + " triliun" + tail(n%1_000_000_000_000)
	}
}

func tail(n int64) string {
	if n == 0 {
		return ""
	}
	return " " + terbilang(n)
}
