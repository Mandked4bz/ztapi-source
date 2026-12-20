// Package operating implements internal reporting; it does not post financial entries.
package operating

import (
	"errors"
	"time"

	"github.com/shopspring/decimal"
)

var beijing = time.FixedZone("Asia/Shanghai", 8*60*60)

type Window struct{ start, end, cutoff time.Time }

func NewWindow(period, from, to string, now time.Time) (Window, error) {
	now = now.In(beijing)
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, beijing)
	w := Window{end: day.AddDate(0, 0, 1), cutoff: now}
	if from != "" || to != "" {
		var err error
		parse := func(s string) time.Time {
			t, e := time.ParseInLocation("2006-01-02", s, beijing)
			if e != nil || t.Format("2006-01-02") != s {
				err = errors.New("expected both dates in YYYY-MM-DD")
			}
			return t
		}
		w.start, w.end = parse(from), parse(to)
		if err != nil || period != "" || w.end.Before(w.start) || w.end.After(day) || w.end.Sub(w.start) > 366*24*time.Hour {
			return Window{}, errors.New("invalid date range")
		}
		w.end = w.end.AddDate(0, 0, 1)
		return w, nil
	}
	switch period {
	case "", "all":
	case "today":
		w.start = day
	case "yesterday":
		w.start, w.end = day.AddDate(0, 0, -1), day
	case "7d":
		w.start = day.AddDate(0, 0, -6)
	case "mtd":
		w.start = time.Date(day.Year(), day.Month(), 1, 0, 0, 0, 0, beijing)
	default:
		return Window{}, errors.New("unknown period")
	}
	return w, nil
}

func (w Window) includes(t time.Time) bool {
	return !t.IsZero() && !t.Before(w.start) && t.Before(w.end) && !t.After(w.cutoff)
}

type allocated struct {
	quota   int64
	paid    decimal.Decimal
	gift    decimal.Decimal
	offline decimal.Decimal
	cny     decimal.Decimal
}

func (a allocated) part(q int64) allocated {
	if a.quota <= 0 || q <= 0 {
		return allocated{}
	}
	if q >= a.quota {
		return a
	}
	ratio := decimal.NewFromInt(q).DivRound(decimal.NewFromInt(a.quota), 24)
	return allocated{q, a.paid.Mul(ratio).Round(18), a.gift.Mul(ratio).Round(18), a.offline.Mul(ratio).Round(18), a.cny.Mul(ratio).Round(18)}
}

func (a allocated) add(b allocated) allocated {
	return allocated{a.quota + b.quota, a.paid.Add(b.paid), a.gift.Add(b.gift), a.offline.Add(b.offline), a.cny.Add(b.cny)}
}

func (a allocated) subtract(b allocated) allocated {
	return allocated{a.quota - b.quota, a.paid.Sub(b.paid), a.gift.Sub(b.gift), a.offline.Sub(b.offline), a.cny.Sub(b.cny)}
}

type wallet struct {
	balance int64
	paid    decimal.Decimal
	gift    decimal.Decimal
	offline decimal.Decimal
	cny     decimal.Decimal
}

func (p *wallet) restore(a allocated) decimal.Decimal {
	if a.quota <= 0 {
		return decimal.Zero
	}
	recovered := allocated{}
	if p.balance < 0 {
		recovered = a.part(-p.balance)
	}
	p.balance += a.quota
	p.paid = p.paid.Add(a.paid.Sub(recovered.paid))
	p.gift = p.gift.Add(a.gift.Sub(recovered.gift))
	p.offline = p.offline.Add(a.offline.Sub(recovered.offline))
	p.cny = p.cny.Add(a.cny.Sub(recovered.cny))
	return recovered.paid
}

func (p *wallet) credit(q int64, paid decimal.Decimal, gift bool) decimal.Decimal {
	a := allocated{quota: q, paid: paid}
	if gift {
		a.gift = decimal.NewFromInt(q)
	}
	return p.restore(a)
}

func (p *wallet) take(q int64) allocated {
	if q <= 0 {
		return allocated{}
	}
	a := allocated{quota: p.balance, paid: p.paid, gift: p.gift, offline: p.offline, cny: p.cny}.part(q)
	p.paid = p.paid.Sub(a.paid)
	p.gift = p.gift.Sub(a.gift)
	p.offline = p.offline.Sub(a.offline)
	p.cny = p.cny.Sub(a.cny)
	p.balance -= q
	a.quota = q
	return a
}

// Reversing a CNY receipt must not attribute the refund itself to consumption,
// or erase unrelated paid funds merely because a paid order was refunded.
func (p *wallet) reverseCNY(quota int64, cash decimal.Decimal) decimal.Decimal {
	reversed := decimal.Min(p.cny, cash)
	p.cny = p.cny.Sub(reversed)
	p.paid = p.paid.Sub(reversed)
	p.balance -= quota
	p.gift = decimal.Min(p.gift, decimal.NewFromInt(max(p.balance, 0)))
	uncertain := cash.Sub(reversed)
	if p.balance <= 0 {
		uncertain = uncertain.Add(p.paid)
		p.paid, p.cny, p.offline = decimal.Zero, decimal.Zero, decimal.Zero
	}
	return uncertain
}

// A promotional reversal is not a cash refund or a usage event.
func (p *wallet) reverseGift(quota int64) decimal.Decimal {
	p.balance -= quota
	p.gift = decimal.Min(decimal.Max(decimal.Zero, p.gift.Sub(decimal.NewFromInt(quota))), decimal.NewFromInt(max(p.balance, 0)))
	if p.balance <= 0 {
		uncertain := p.paid
		p.paid, p.cny, p.offline = decimal.Zero, decimal.Zero, decimal.Zero
		return uncertain
	}
	return decimal.Zero
}
