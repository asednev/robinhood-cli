package rhx

import (
	"context"
	"math/big"
	"net/url"
	"sort"
	"time"
)

// Sale is one execution of a sell order. Quantity is the broker's exact string.
// Amount is what the execution brought in, in USD with two decimals, after the
// reported fees.
type Sale struct {
	InstrumentID, Symbol, Quantity, Amount string
	ExecutedAt                             time.Time
}

// Sales reads one account's sale executions after since and no later than
// until, earliest first. Pass the lot snapshot's ObservedAt as until, so a sale
// the snapshot could not have seen is left for the next read. See
// SALES_READER.md for the contract.
func (c *PortfolioConnection) Sales(ctx context.Context, account string, since, until time.Time) ([]Sale, error) {
	if !portfolioID.MatchString(account) {
		return nil, newError(ErrorValidation, "Invalid broker account")
	}
	if since.IsZero() || !until.After(since) {
		return nil, newError(ErrorValidation, "Invalid sales period")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var result []Sale
	err := c.withSessionLock(ctx, func() error {
		if err := c.refreshSessionLocked(ctx); err != nil {
			return err
		}
		if err := c.requireAccountLocked(ctx, account); err != nil {
			return err
		}
		var err error
		result, err = c.salesLocked(ctx, account, since, until)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (c *PortfolioConnection) salesLocked(ctx context.Context, account string, since, until time.Time) ([]Sale, error) {
	// An order is updated no earlier than it executes, so this filter cannot
	// hide an execution inside the period.
	orders, err := c.portfolioPages(ctx, "/orders/", url.Values{
		"account_number":  {account},
		"updated_at[gte]": {since.UTC().Format(time.RFC3339)},
	})
	if err != nil {
		return nil, err
	}
	sales := []Sale{}
	seen := map[string]bool{}
	symbols := map[string]string{}
	for _, order := range orders {
		if ref, ok := requiredString(order, "account"); !ok || ref != robinhoodAPIBase+"/accounts/"+account+"/" {
			return nil, incomplete()
		}
		side, ok := requiredString(order, "side")
		if ok && side == "buy" {
			continue
		}
		orderID, iok := requiredString(order, "id")
		if !ok || side != "sell" || !iok || seen[orderID] {
			return nil, incomplete()
		}
		seen[orderID] = true
		// The order's state is not read: a canceled order can hold executions.
		found, ok := orderSales(order, since, until)
		if !ok {
			return nil, incomplete()
		}
		if len(found) == 0 {
			continue
		}
		id, ok := requiredString(order, "instrument_id")
		ref, rok := requiredString(order, "instrument")
		linked, lok := instrumentID(ref)
		if !ok || !rok || !lok || linked != id {
			return nil, incomplete()
		}
		symbol, known := symbols[id]
		if !known {
			if _, symbol, err = c.instrument(ctx, id); err != nil {
				return nil, err
			}
			symbols[id] = symbol
		}
		for _, sale := range found {
			sale.InstrumentID, sale.Symbol = id, symbol
			sales = append(sales, sale)
		}
	}
	sort.SliceStable(sales, func(i, j int) bool { return sales[i].ExecutedAt.Before(sales[j].ExecutedAt) })
	return sales, nil
}

type execution struct {
	row      map[string]any
	quantity *big.Rat
	sale     Sale
}

// orderSales returns a sell order's executions inside the period, without their
// instrument. It reports false for any value it needs and cannot trust.
func orderSales(order map[string]any, since, until time.Time) ([]Sale, bool) {
	rows, ok := order["executions"].([]any)
	_, filled, fok := reportedDecimal(order, "cumulative_quantity")
	if !ok || !fok {
		return nil, false
	}
	inside := []execution{}
	total := new(big.Rat)
	for _, raw := range rows {
		row, ok := raw.(map[string]any)
		if !ok {
			return nil, false
		}
		stamp, sok := requiredString(row, "timestamp")
		at, err := time.Parse(time.RFC3339Nano, stamp)
		text, quantity, qok := reportedDecimal(row, "quantity")
		if !sok || err != nil || !qok || quantity.Sign() == 0 {
			return nil, false
		}
		total.Add(total, quantity)
		if at.After(since) && !at.After(until) {
			inside = append(inside, execution{row, quantity, Sale{Quantity: text, ExecutedAt: at.UTC()}})
		}
	}
	// executed_notional covers every share filled, so the executions must too.
	if total.Cmp(filled) != 0 {
		return nil, false
	}
	if len(inside) == 0 {
		return nil, true
	}
	// The order states its currency only here, and execution prices are in it too.
	money, mok := order["executed_notional"].(map[string]any)
	currency, cok := requiredString(money, "currency_code")
	if !mok || !cok || currency != "USD" {
		return nil, false
	}
	sales := make([]Sale, len(inside))
	if len(inside) == len(rows) {
		notional, nok := reportedCents(money, "amount")
		fees, fok := reportedCents(order, "fees")
		if !nok || !fok || notional.Cmp(fees) < 0 {
			return nil, false
		}
		net := new(big.Rat).Sub(notional, fees)
		// Rounding the running total, not each part, keeps the parts' sum exact.
		shares, given := new(big.Rat), new(big.Rat)
		for i, e := range inside {
			shares.Add(shares, e.quantity)
			upTo := toCents(new(big.Rat).Quo(new(big.Rat).Mul(net, shares), total))
			e.sale.Amount = new(big.Rat).Sub(upTo, given).FloatString(2)
			given = upTo
			sales[i] = e.sale
		}
		return sales, true
	}
	// The order's value includes shares outside the period, so each execution
	// inside it is valued on its own.
	for i, e := range inside {
		_, price, pok := reportedDecimal(e.row, "price")
		fees, fok := reportedCents(e.row, "fees")
		if !pok || !fok {
			return nil, false
		}
		gross := toCents(new(big.Rat).Mul(price, e.quantity))
		if gross.Cmp(fees) < 0 {
			return nil, false
		}
		e.sale.Amount = new(big.Rat).Sub(gross, fees).FloatString(2)
		sales[i] = e.sale
	}
	return sales, true
}

func reportedDecimal(m map[string]any, key string) (string, *big.Rat, bool) {
	s, ok := requiredString(m, key)
	if !ok {
		return "", nil, false
	}
	v, ok := exactDecimal(s)
	return s, v, ok
}

// reportedCents refuses fractions of a cent, which printing would round away.
func reportedCents(m map[string]any, key string) (*big.Rat, bool) {
	_, v, ok := reportedDecimal(m, key)
	if !ok || !new(big.Rat).Mul(v, big.NewRat(100, 1)).IsInt() {
		return nil, false
	}
	return v, true
}

// toCents rounds halves away from zero.
func toCents(v *big.Rat) *big.Rat {
	rounded, _ := new(big.Rat).SetString(v.FloatString(2))
	return rounded
}
