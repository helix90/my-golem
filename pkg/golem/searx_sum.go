package golem

import (
	"errors"
	"math"
	"strconv"
	"strings"
)

// evalSum works out a sum as searxQuery writes it: numbers (with a decimal
// point), + - * / ^ and brackets. ^ is a power ("2 ^ 0.5" is a square root)
// and binds tighter than a leading minus, so "-2 ^ 2" is -4; % after a
// number is a percentage ("50%" is 0.5) and between two numbers the
// remainder ("10 % 3" is 1). It fails on anything else, a division by zero
// or a result too large to be a number.
func evalSum(sum string) (float64, error) {
	p := &sumParser{s: sum}
	if strings.TrimSpace(sum) == "" {
		return 0, errors.New("empty sum")
	}
	v, err := p.expr()
	if err != nil {
		return 0, err
	}
	if p.peek() != 0 {
		return 0, errors.New("unexpected " + p.s[p.i:])
	}
	if math.IsInf(v, 0) || math.IsNaN(v) {
		return 0, errors.New("no finite answer")
	}
	return v, nil
}

// formatSum writes an answer the way people would: "4", "2.5",
// "1.41421356237"
func formatSum(v float64) string {
	if v == math.Trunc(v) && math.Abs(v) < 1e15 {
		return strconv.FormatFloat(v, 'f', 0, 64)
	}
	return strconv.FormatFloat(v, 'g', 12, 64)
}

// sumParser is a recursive-descent parser over a sum; spaces separate
// tokens, so "2 3" isn't 23
type sumParser struct {
	s     string
	i     int
	depth int
}

// peek skips spaces and returns the next character, or 0 at the end
func (p *sumParser) peek() byte {
	for p.i < len(p.s) && p.s[p.i] == ' ' {
		p.i++
	}
	if p.i < len(p.s) {
		return p.s[p.i]
	}
	return 0
}

// expr: term (("+" | "-") term)*
func (p *sumParser) expr() (float64, error) {
	v, err := p.term()
	for err == nil && (p.peek() == '+' || p.peek() == '-') {
		op := p.peek()
		p.i++
		var r float64
		if r, err = p.term(); err == nil {
			if op == '+' {
				v += r
			} else {
				v -= r
			}
		}
	}
	return v, err
}

// term: unary (("*" | "/" | "%") unary)*
func (p *sumParser) term() (float64, error) {
	v, err := p.unary()
	for err == nil && (p.peek() == '*' || p.peek() == '/' || p.peek() == '%') {
		op := p.peek()
		p.i++
		var r float64
		if r, err = p.unary(); err != nil {
			break
		}
		if r == 0 && op != '*' {
			return 0, errors.New("division by zero")
		}
		switch op {
		case '*':
			v *= r
		case '/':
			v /= r
		default:
			v = math.Mod(v, r)
		}
	}
	return v, err
}

// unary: ("-" | "+") unary | power
func (p *sumParser) unary() (float64, error) {
	switch p.peek() {
	case '-':
		p.i++
		v, err := p.unary()
		return -v, err
	case '+':
		p.i++
		return p.unary()
	}
	return p.power()
}

// power: percent ("^" unary)?, right to left: 2^3^2 is 2^9
func (p *sumParser) power() (float64, error) {
	v, err := p.percent()
	if err != nil || p.peek() != '^' {
		return v, err
	}
	p.i++
	e, err := p.unary()
	if err != nil {
		return 0, err
	}
	return math.Pow(v, e), nil
}

// percent: atom "%"?, where the % is a percentage when no number or
// bracket follows it (otherwise term reads it as the remainder)
func (p *sumParser) percent() (float64, error) {
	v, err := p.atom()
	if err == nil && p.peek() == '%' {
		at := p.i
		p.i++
		if next := p.peek(); next != 0 && strings.IndexByte("+-*/^)%", next) < 0 {
			p.i = at // "10 % 3": the remainder
		} else {
			v /= 100
		}
	}
	return v, err
}

// atom: number | "(" expr ")"
func (p *sumParser) atom() (float64, error) {
	if p.peek() == '(' {
		if p.depth++; p.depth > 50 {
			return 0, errors.New("too many brackets")
		}
		p.i++
		v, err := p.expr()
		if err != nil {
			return 0, err
		}
		if p.peek() != ')' {
			return 0, errors.New("missing )")
		}
		p.i++
		p.depth--
		return v, nil
	}
	p.peek()
	start := p.i
	for p.i < len(p.s) && (p.s[p.i] >= '0' && p.s[p.i] <= '9' || p.s[p.i] == '.') {
		p.i++
	}
	if start == p.i {
		return 0, errors.New("expected a number")
	}
	return strconv.ParseFloat(p.s[start:p.i], 64)
}
