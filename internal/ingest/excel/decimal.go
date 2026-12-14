package excel

import (
	"math/big"
	"strconv"
	"strings"
)

// maxScale bounds the exponent of numbers read from a file: Excel stores doubles (|exponent| ≤ 308), so
// anything far beyond is hostile and would only blow up when printed in plain notation.
const maxScale = 10_000

// decimal is an exact decimal number: digits × 10^-scale. It keeps the scale it was written with, so
// "1.0" stays "1.0" in the output while integrality and plain text use the stripped form.
type decimal struct {
	neg    bool
	digits string // no leading zeros; "0" for zero
	scale  int
}

// parseDecimal accepts sign, digits with an optional fraction, and an optional exponent ("-1.5E+3",
// ".5", "1."). Nothing else (no inf, nan, hex or spaces).
func parseDecimal(s string) (decimal, bool) {
	var d decimal
	i := 0
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		d.neg = s[i] == '-'
		i++
	}
	var digits strings.Builder
	n, frac, dot := 0, 0, false
	for ; i < len(s); i++ {
		c := s[i]
		if c == '.' && !dot {
			dot = true
			continue
		}
		if c < '0' || c > '9' {
			break
		}
		digits.WriteByte(c)
		n++
		if dot {
			frac++
		}
	}
	if n == 0 {
		return decimal{}, false
	}
	exp := 0
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		neg := false
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			neg = s[i] == '-'
			i++
		}
		start := i
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			if exp > maxScale*10 {
				return decimal{}, false
			}
			exp = exp*10 + int(s[i]-'0')
			i++
		}
		if i == start {
			return decimal{}, false
		}
		if neg {
			exp = -exp
		}
	}
	if i != len(s) {
		return decimal{}, false
	}
	d.scale = frac - exp
	if d.scale > maxScale || d.scale < -maxScale {
		return decimal{}, false
	}
	d.digits = strings.TrimLeft(digits.String(), "0")
	if d.digits == "" {
		d.digits = "0"
		d.neg = false
	}
	return d, true
}

func (d decimal) isZero() bool { return d.digits == "0" }

// stripped removes trailing zeros (zero becomes plain 0).
func (d decimal) stripped() decimal {
	if d.isZero() {
		return decimal{digits: "0"}
	}
	t := strings.TrimRight(d.digits, "0")
	return decimal{neg: d.neg, digits: t, scale: d.scale - (len(d.digits) - len(t))}
}

func (d decimal) sign() string {
	if d.neg {
		return "-"
	}
	return ""
}

// plain renders without an exponent.
func (d decimal) plain() string {
	if d.scale <= 0 {
		if d.isZero() {
			return "0"
		}
		return d.sign() + d.digits + strings.Repeat("0", -d.scale)
	}
	return d.sign() + insertPoint(d.digits, d.scale)
}

func insertPoint(digits string, scale int) string {
	if len(digits) > scale {
		return digits[:len(digits)-scale] + "." + digits[len(digits)-scale:]
	}
	return "0." + strings.Repeat("0", scale-len(digits)) + digits
}

// String is the canonical text: plain unless the exponent is large or very negative, then scientific
// ("1E+3", "1.5E-9"). It is valid JSON number syntax.
func (d decimal) String() string {
	adjusted := -d.scale + len(d.digits) - 1
	if d.scale >= 0 && adjusted >= -6 {
		if d.scale == 0 {
			return d.sign() + d.digits
		}
		return d.sign() + insertPoint(d.digits, d.scale)
	}
	var b strings.Builder
	b.WriteString(d.sign())
	b.WriteByte(d.digits[0])
	if len(d.digits) > 1 {
		b.WriteByte('.')
		b.WriteString(d.digits[1:])
	}
	b.WriteByte('E')
	if adjusted > 0 {
		b.WriteByte('+')
	}
	b.WriteString(strconv.Itoa(adjusted))
	return b.String()
}

// int64Exact is the value as an int64 when it is a whole number in range.
func (d decimal) int64Exact() (int64, bool) {
	s := d.stripped()
	if s.scale > 0 {
		return 0, false
	}
	if !s.isZero() && len(s.digits)-s.scale > 19 {
		return 0, false
	}
	v, err := strconv.ParseInt(s.plain(), 10, 64)
	return v, err == nil
}

// isWhole reports a value without a fractional part.
func (d decimal) isWhole() bool { return d.stripped().scale <= 0 }

// int32Bits is the low 32 bits of the integer part, as a two's-complement int32.
func (d decimal) int32Bits() int32 {
	s := d.stripped()
	var intPart string
	switch {
	case s.scale <= 0:
		intPart = s.plain()
	case len(s.digits) > s.scale:
		intPart = s.sign() + s.digits[:len(s.digits)-s.scale]
	default:
		return 0
	}
	if v, err := strconv.ParseInt(intPart, 10, 64); err == nil {
		return int32(v) //nolint:gosec // keeping the low 32 bits is the point
	}
	x, _ := new(big.Int).SetString(intPart, 10)
	m := new(big.Int).And(x, big.NewInt(0xFFFFFFFF)) // two's-complement low bits for negatives too
	return int32(uint32(m.Uint64()))                 //nolint:gosec // m holds 32 bits; reinterpreting them as signed is the point
}

func (d decimal) float64() float64 {
	f, _ := strconv.ParseFloat(d.sign()+d.digits+"e"+strconv.Itoa(-d.scale), 64)
	return f
}
