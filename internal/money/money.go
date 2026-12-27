// Package money uses int64 nano-currency units and exact rational arithmetic.
// No float participates in balances, prices, multipliers or exchange rates.
package money

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
)

const Scale int64 = 1_000_000_000

type Amount int64

var ErrOverflow = errors.New("money overflow")
var decimalPattern = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?$`)

func Parse(s string) (Amount, error) {
	if len(s) > 64 || !decimalPattern.MatchString(s) {
		return 0, fmt.Errorf("invalid decimal amount %q (expected signed decimal up to 64 chars)", s)
	}
	if p := strings.IndexByte(s, '.'); p >= 0 && len(s)-p-1 > 9 {
		return 0, fmt.Errorf("decimal amount %q exceeds 9 fractional digits", s)
	}
	r, _ := new(big.Rat).SetString(s)
	r.Mul(r, new(big.Rat).SetInt64(Scale))
	if !r.IsInt() || !r.Num().IsInt64() {
		return 0, fmt.Errorf("%w: parsed amount %q exceeds int64 nano-unit range", ErrOverflow, s)
	}
	return Amount(r.Num().Int64()), nil
}
func (a Amount) String() string {
	v := big.NewInt(int64(a))
	negative := v.Sign() < 0
	v.Abs(v)
	q, r := new(big.Int), new(big.Int)
	q.QuoRem(v, big.NewInt(Scale), r)
	fraction := strconv.FormatInt(r.Int64(), 10)
	fraction = strings.Repeat("0", 9-len(fraction)) + fraction
	s := q.String() + "." + fraction
	if negative {
		s = "-" + s
	}
	return s
}

// JSON nanos are strings so JavaScript clients cannot silently lose precision.
func (a Amount) MarshalJSON() ([]byte, error) { return json.Marshal(strconv.FormatInt(int64(a), 10)) }
func Add(a, b Amount) (Amount, error) {
	if b > 0 && a > Amount(math.MaxInt64)-b || b < 0 && a < Amount(math.MinInt64)-b {
		return 0, fmt.Errorf("%w: adding %d + %d nanos overflows int64", ErrOverflow, int64(a), int64(b))
	}
	return a + b, nil
}
func Sub(a, b Amount) (Amount, error) {
	v := new(big.Int).Sub(big.NewInt(int64(a)), big.NewInt(int64(b)))
	if !v.IsInt64() {
		return 0, fmt.Errorf("%w: subtracting %d - %d nanos overflows int64", ErrOverflow, int64(a), int64(b))
	}
	return Amount(v.Int64()), nil
}

type Decimal struct{ r *big.Rat }

func Positive(s string) (Decimal, error) {
	if len(s) > 100 || !decimalPattern.MatchString(s) {
		return Decimal{}, fmt.Errorf("invalid positive decimal %q (must match decimal format up to 100 chars)", s)
	}
	if p := strings.IndexByte(s, '.'); p >= 0 && len(s)-p-1 > 36 {
		return Decimal{}, fmt.Errorf("positive decimal %q exceeds 36 fractional digits", s)
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok || r.Sign() <= 0 {
		return Decimal{}, fmt.Errorf("decimal value %q must be strictly greater than zero", s)
	}
	return Decimal{r: r}, nil
}
func (d Decimal) Rat() *big.Rat {
	if d.r == nil {
		return new(big.Rat)
	}
	return new(big.Rat).Set(d.r)
}

type Rounding int

const (
	HalfEven Rounding = iota
	Ceiling
)

// FromRational rounds the complete base-currency value once, at nano precision.
// Reservations use Ceiling; final amounts use HalfEven.
func FromRational(value *big.Rat, mode Rounding) (Amount, error) {
	if value == nil || (mode != HalfEven && mode != Ceiling) {
		return 0, fmt.Errorf("invalid rational rounding input (nil=%v, mode=%d)", value == nil, mode)
	}
	v := new(big.Rat).Mul(value, new(big.Rat).SetInt64(Scale))
	q, r := new(big.Int), new(big.Int)
	q.QuoRem(v.Num(), v.Denom(), r)
	increment := false
	if mode == Ceiling {
		increment = r.Sign() > 0
	} else {
		twice := new(big.Int).Lsh(new(big.Int).Abs(r), 1)
		cmp := twice.Cmp(v.Denom())
		increment = cmp > 0 || (cmp == 0 && q.Bit(0) == 1)
	}
	if increment {
		if v.Sign() < 0 {
			q.Sub(q, big.NewInt(1))
		} else {
			q.Add(q, big.NewInt(1))
		}
	}
	if !q.IsInt64() {
		return 0, fmt.Errorf("%w: rounded rational amount exceeds int64 nano-unit range", ErrOverflow)
	}
	return Amount(q.Int64()), nil
}

// Convert is an arithmetic primitive, not a billing implementation. Callers
// accumulate exact components before invoking it and freeze rate versions.
func Convert(value *big.Rat, multiplier, fx Decimal, mode Rounding) (Amount, error) {
	if value == nil || multiplier.r == nil || fx.r == nil {
		return 0, fmt.Errorf("missing currency conversion operand (value_nil=%v, multiplier_nil=%v, fx_nil=%v)", value == nil, multiplier.r == nil, fx.r == nil)
	}
	v := new(big.Rat).Mul(value, multiplier.Rat())
	v.Mul(v, fx.Rat())
	return FromRational(v, mode)
}
