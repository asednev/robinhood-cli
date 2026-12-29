package rhx

// Field names and formats follow the read-only check of the order list; every
// symbol, account and amount is invented.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

const salesAccount = "TEST001"

var (
	salesSince = time.Date(2026, 1, 9, 15, 0, 0, 250_000_000, time.UTC)
	salesUntil = time.Date(2026, 1, 13, 15, 0, 0, 0, time.UTC)
)

type jsonObject = map[string]any

func fill(at, quantity, price, fees string) jsonObject {
	return jsonObject{"timestamp": at, "quantity": quantity, "price": price, "fees": fees}
}

func sellOrder(id, instrument, filled, notional, fees string, fills ...any) jsonObject {
	if fills == nil {
		fills = []any{}
	}
	return jsonObject{
		"id": id, "side": "sell", "state": "filled",
		"account":       robinhoodAPIBase + "/accounts/" + salesAccount + "/",
		"instrument":    robinhoodAPIBase + "/instruments/" + instrument + "/",
		"instrument_id": instrument, "cumulative_quantity": filled, "fees": fees,
		"executed_notional": jsonObject{"amount": notional, "currency_code": "USD"},
		"executions":        fills,
		"created_at":        "2026-01-09T21:00:00.000000Z", "updated_at": "2026-01-12T15:00:00.000000Z",
	}
}

type salesBroker struct {
	orderPages [][]any
	// status overrides the response of a path.
	status map[string]int
	raw    string // replaces the first order page
}

func (b *salesBroker) sales(t *testing.T) ([]Sale, error) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("unexpected method or authorization")
		}
		if status := b.status[r.URL.Path]; status != 0 {
			w.WriteHeader(status)
			return
		}
		var body any
		switch r.URL.Path {
		case "/accounts/":
			body = jsonObject{"results": []any{jsonObject{"account_number": salesAccount, "url": robinhoodAPIBase + "/accounts/" + salesAccount + "/", "brokerage_account_type": "individual", "state": "active", "management_type": "self_directed", "affiliate": "rhf", "type": "cash", "deactivated": false, "has_futures_account": false, "advisory_account_variant": nil}}, "next": nil}
		case "/orders/":
			q := r.URL.Query()
			if q.Get("account_number") != salesAccount || q.Get("updated_at[gte]") != "2026-01-09T15:00:00Z" {
				t.Errorf("unexpected order filter %q", r.URL.RawQuery)
			}
			page := 0
			if q.Get("cursor") != "" {
				page = 1
			}
			if page == 0 && b.raw != "" {
				w.Write([]byte(b.raw))
				return
			}
			var next any
			if page+1 < len(b.orderPages) {
				q.Set("cursor", "two")
				next = robinhoodAPIBase + "/orders/?" + q.Encode()
			}
			rows := []any{}
			if page < len(b.orderPages) {
				rows = append(rows, b.orderPages[page]...)
			}
			body = jsonObject{"results": rows, "next": next}
		case "/instruments/aaa/":
			body = jsonObject{"id": "aaa", "symbol": "ACME", "type": "stock"}
		case "/instruments/bbb/":
			body = jsonObject{"id": "bbb", "symbol": "GLOBEX", "type": "stock"}
		case "/instruments/swapped/":
			body = jsonObject{"id": "aaa", "symbol": "ACME", "type": "stock"}
		case "/instruments/unnamed/":
			body = jsonObject{"id": "unnamed", "type": "stock"}
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(500)
			return
		}
		json.NewEncoder(w).Encode(body)
	}))
	defer server.Close()
	dir := t.TempDir()
	if err := saveSession(sessionPath(dir, "default"), Session{AccessToken: "fixture"}); err != nil {
		t.Fatal(err)
	}
	c, err := NewPortfolioConnection("default", dir)
	if err != nil {
		t.Fatal(err)
	}
	target, _ := url.Parse(server.URL)
	c.auth.Client.client.Transport = rewriteTransport{target: target, base: http.DefaultTransport}
	return c.Sales(context.Background(), salesAccount, salesSince, salesUntil)
}

func TestSales(t *testing.T) {
	sale := func(instrument, symbol, quantity, amount string, day, hour, minute int) Sale {
		return Sale{InstrumentID: instrument, Symbol: symbol, Quantity: quantity, Amount: amount, ExecutedAt: time.Date(2026, 1, day, hour, minute, 0, 0, time.UTC)}
	}
	canceled := sellOrder("o1", "aaa", "6.00000000", "640.00", "0.03", fill("2026-01-12T15:00:00Z", "6.00000000", "106.66666667", "0.03"))
	canceled["state"], canceled["quantity"] = "cancelled", "10.00000000"
	unfilled := sellOrder("o2", "aaa", "0.00000000", "0", "0")
	unfilled["state"], unfilled["executed_notional"] = "cancelled", nil
	buy := sellOrder("o3", "aaa", "1.00000000", "90.00", "0", fill("2026-01-12T15:00:00Z", "1.00000000", "90.00000000", "0"))
	buy["side"] = "buy"

	for _, tc := range []struct {
		name  string
		pages [][]any
		want  []Sale
	}{
		{"no orders", nil, []Sale{}},
		{"canceled order with executions, fees subtracted", [][]any{{canceled}}, []Sale{sale("aaa", "ACME", "6.00000000", "639.97", 12, 15, 0)}},
		{"buys and unfilled orders are not sales", [][]any{{buy, unfilled}}, []Sale{}},
		{"several executions share the net amount exactly", [][]any{{sellOrder("o1", "aaa", "3.00000000", "100.02", "0.02",
			fill("2026-01-12T15:00:00Z", "1.00000000", "33.34000000", "0.02"),
			fill("2026-01-12T16:00:00Z", "1.00000000", "33.34000000", "0"),
			fill("2026-01-13T14:00:00Z", "1.00000000", "33.34000000", "0"))}}, []Sale{
			sale("aaa", "ACME", "1.00000000", "33.33", 12, 15, 0),
			sale("aaa", "ACME", "1.00000000", "33.34", 12, 16, 0),
			sale("aaa", "ACME", "1.00000000", "33.33", 13, 14, 0),
		}},
		{"order partly before the period and after the snapshot", [][]any{{sellOrder("o1", "aaa", "6.00000000", "222.22", "0.09",
			fill("2026-01-09T15:00:00.250000Z", "1.00000000", "30.00000000", "0.05"),
			fill("2026-01-12T15:00:00Z", "3.00000000", "12.34567800", "0.02"),
			fill("2026-01-13T15:00:00Z", "1.00000000", "20.00500000", "0"),
			fill("2026-01-13T15:00:00.000001Z", "1.00000000", "20.00000000", "0"))}}, []Sale{
			sale("aaa", "ACME", "3.00000000", "37.02", 12, 15, 0),
			sale("aaa", "ACME", "1.00000000", "20.01", 13, 15, 0),
		}},
		{"order wholly before the period", [][]any{{sellOrder("o1", "aaa", "1.00000000", "10.00", "0", fill("2026-01-09T14:00:00Z", "1.00000000", "10.00000000", "0"))}}, []Sale{}},
		{"later pages and execution order", [][]any{
			{sellOrder("o1", "bbb", "2.00000000", "200.00", "0", fill("2026-01-12T18:00:00Z", "2.00000000", "100.00000000", "0"))},
			{sellOrder("o2", "aaa", "1.50000000", "75.00", "0.01", fill("2026-01-12T15:30:00Z", "1.50000000", "50.00000000", "0.01"))},
		}, []Sale{
			sale("aaa", "ACME", "1.50000000", "74.99", 12, 15, 30),
			sale("bbb", "GLOBEX", "2.00000000", "200.00", 12, 18, 0),
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := (&salesBroker{orderPages: tc.pages}).sales(t)
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
}

func TestSalesRefusesUnusableData(t *testing.T) {
	good := func() jsonObject {
		return sellOrder("o1", "aaa", "2.00000000", "424.20", "0.07", fill("2026-01-12T15:00:00Z", "2.00000000", "212.10000000", "0.07"))
	}
	// partial has one execution before the period, so price and execution fees
	// are the values used.
	partial := func() jsonObject {
		return sellOrder("o1", "aaa", "3.00000000", "636.30", "0.07",
			fill("2026-01-12T15:00:00Z", "2.00000000", "212.10000000", "0.07"),
			fill("2026-01-09T14:00:00Z", "1.00000000", "212.10000000", "0"))
	}
	type row struct {
		name   string
		broker salesBroker
		want   ErrorCode
	}
	rows := []row{}
	add := func(name string, base func() jsonObject, mutate func(order, first, money jsonObject)) {
		order := base()
		mutate(order, order["executions"].([]any)[0].(jsonObject), order["executed_notional"].(jsonObject))
		rows = append(rows, row{name, salesBroker{orderPages: [][]any{{order}}}, ErrorIncompleteSnapshot})
	}
	for _, key := range []string{"account", "side", "id", "executions", "cumulative_quantity", "fees", "executed_notional", "instrument", "instrument_id"} {
		add("missing "+key, good, func(o, _, _ jsonObject) { delete(o, key) })
		var bad any = "1e2"
		if key == "id" {
			bad = 100 // any string is a well-formed ID
		}
		add("malformed "+key, good, func(o, _, _ jsonObject) { o[key] = bad })
	}
	for _, key := range []string{"timestamp", "quantity"} {
		add("missing execution "+key, good, func(_, f, _ jsonObject) { delete(f, key) })
		add("malformed execution "+key, good, func(_, f, _ jsonObject) { f[key] = "1e2" })
	}
	for _, key := range []string{"price", "fees"} {
		add("missing partial execution "+key, partial, func(_, f, _ jsonObject) { delete(f, key) })
		add("malformed partial execution "+key, partial, func(_, f, _ jsonObject) { f[key] = "1e2" })
	}
	for _, key := range []string{"amount", "currency_code"} {
		add("missing notional "+key, good, func(_, _, m jsonObject) { delete(m, key) })
		add("malformed notional "+key, good, func(_, _, m jsonObject) { m[key] = "1e2" })
	}
	add("missing partial currency", partial, func(_, _, m jsonObject) { delete(m, "currency_code") })
	add("foreign partial currency", partial, func(_, _, m jsonObject) { m["currency_code"] = "EUR" })
	add("another account's order", good, func(o, _, _ jsonObject) { o["account"] = robinhoodAPIBase + "/accounts/TEST002/" })
	add("another account's buy", good, func(o, _, _ jsonObject) {
		o["side"], o["account"] = "buy", robinhoodAPIBase+"/accounts/TEST002/"
	})
	add("execution is not an object", good, func(o, _, _ jsonObject) { o["executions"] = []any{"2"} })
	add("no shares in an execution", good, func(_, f, _ jsonObject) { f["quantity"] = "0" })
	add("executions short of the filled shares", good, func(o, _, _ jsonObject) { o["cumulative_quantity"] = "3" })
	add("filled shares without executions", good, func(o, _, _ jsonObject) { o["executions"] = []any{} })
	add("fraction of a cent", good, func(o, _, _ jsonObject) { o["fees"] = "0.075" })
	add("fees above the value", good, func(o, _, _ jsonObject) { o["fees"] = "424.21" })
	add("execution fees above its value", partial, func(_, f, _ jsonObject) { f["fees"] = "424.21" })
	add("instrument link of another instrument", good, func(o, _, _ jsonObject) { o["instrument_id"] = "bbb" })
	for _, instrument := range []string{"swapped", "unnamed"} {
		add(instrument+" instrument detail", good, func(o, _, _ jsonObject) {
			o["instrument"], o["instrument_id"] = robinhoodAPIBase+"/instruments/"+instrument+"/", instrument
		})
	}
	twice, _ := json.Marshal(good())
	rows = append(rows,
		row{"fee stated twice", salesBroker{raw: `{"results":[` + strings.Replace(string(twice), `"fees":"0.07",`, `"fees":"0.07","fees":"0.01",`, 1) + `],"next":null}`}, ErrorIncompleteSnapshot},
		row{"same order on two pages", salesBroker{orderPages: [][]any{{good()}, {good()}}}, ErrorIncompleteSnapshot},
		row{"bad row on a later page", salesBroker{orderPages: [][]any{{good()}, {jsonObject{}}}}, ErrorIncompleteSnapshot},
		row{"order request fails", salesBroker{status: map[string]int{"/orders/": 500}}, ErrorIncompleteSnapshot},
		row{"instrument request fails", salesBroker{orderPages: [][]any{{good()}}, status: map[string]int{"/instruments/aaa/": 500}}, ErrorIncompleteSnapshot},
		row{"session refused at the orders", salesBroker{status: map[string]int{"/orders/": 401}}, ErrorAuthRequired},
		row{"session refused at the start", salesBroker{status: map[string]int{"/accounts/": 401}}, ErrorAuthRequired},
	)
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.broker.sales(t)
			var ce *CLIError
			if !errors.As(err, &ce) || ce.Code != tc.want || got != nil {
				t.Fatalf("got %+v, %v; want %s", got, err, tc.want)
			}
			for _, secret := range []string{salesAccount, "TEST002", "ACME", "424", "212", "0.07"} {
				if strings.Contains(err.Error(), secret) {
					t.Fatalf("diagnostic holds %q", secret)
				}
			}
		})
	}
}

func TestSalesRefusesBadArguments(t *testing.T) {
	c, err := NewPortfolioConnection("default", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, account string
		since, until  time.Time
	}{
		{"account", "a/b", salesSince, salesUntil},
		{"no start", salesAccount, time.Time{}, salesUntil},
		{"empty period", salesAccount, salesSince, salesSince},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := c.Sales(context.Background(), tc.account, tc.since, tc.until)
			var ce *CLIError
			if !errors.As(err, &ce) || ce.Code != ErrorValidation || got != nil {
				t.Fatalf("got %+v, %v", got, err)
			}
		})
	}
}
