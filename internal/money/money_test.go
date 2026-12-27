package money

import (
	"math"
	"math/big"
	"testing"
)

func TestParseBoundaries(t *testing.T) {
	for _, s := range []string{"0", "0.000000001", "-0.000000001", "9223372036.854775807", "-9223372036.854775808"} {
		a, e := Parse(s)
		if e != nil {
			t.Fatal(s, e)
		}
		b, e := Parse(a.String())
		if e != nil || a != b {
			t.Fatal("roundtrip", s, a.String())
		}
	}
	for _, s := range []string{"NaN", "Inf", "1e3", "0.0000000001", "9223372036.854775808", "-9223372036.854775809", "01", "+1", " 1", "1/3"} {
		if _, e := Parse(s); e == nil {
			t.Fatal("accepted", s)
		}
	}
	if _, e := Add(Amount(math.MaxInt64), 1); e == nil {
		t.Fatal("overflow")
	}
	if _, e := Add(Amount(math.MinInt64), -1); e == nil {
		t.Fatal("underflow")
	}
	if _, e := Sub(0, Amount(math.MinInt64)); e == nil {
		t.Fatal("sub overflow")
	}
}
func TestHalfEvenAndCeiling(t *testing.T) {
	cases := []struct {
		s          string
		half, ceil Amount
	}{{"0.0000000005", 0, 1}, {"0.0000000015", 2, 2}, {"0.0000000025", 2, 3}, {"-0.0000000005", 0, 0}, {"-0.0000000015", -2, -1}, {"-0.0000000025", -2, -2}}
	for _, c := range cases {
		r, _ := new(big.Rat).SetString(c.s)
		a, e := FromRational(r, HalfEven)
		if e != nil || a != c.half {
			t.Fatalf("half %s %d %v", c.s, a, e)
		}
		a, e = FromRational(r, Ceiling)
		if e != nil || a != c.ceil {
			t.Fatalf("ceil %s %d %v", c.s, a, e)
		}
	}
	r := new(big.Rat).SetInt64(math.MaxInt64)
	if _, e := FromRational(r, HalfEven); e == nil {
		t.Fatal("overflow")
	}
}
func TestExactConversionSingleRounding(t *testing.T) {
	m, _ := Positive("1.25")
	fx, _ := Positive("7.123456789123456789")
	base := new(big.Rat).SetFrac64(17, 1000000)
	amount, e := Convert(base, m, fx, HalfEven)
	if e != nil || amount != 151373 {
		t.Fatal(amount, e)
	}
	one, _ := Positive("1.0")
	sum := new(big.Rat).Add(big.NewRat(5, 10_000_000_000), big.NewRat(5, 10_000_000_000))
	a, e := Convert(sum, one, one, HalfEven)
	if e != nil || a != 1 {
		t.Fatal("must round once", a, e)
	}
	for _, s := range []string{"0", "-1", "NaN", "1/2", "1e10"} {
		if _, e = Positive(s); e == nil {
			t.Fatal("accepted", s)
		}
	}
}
