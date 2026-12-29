# Account sales reader

`PortfolioConnection.Sales(ctx, accountNumber, since, until)` returns one
account's sale executions after `since` and no later than `until`, earliest
first. It is read-only: it sends only GET requests for accounts, stock orders and
instruments, and stores nothing. Authentication and locking follow the shared
[portfolio connection contract](PORTFOLIO_READER.md#api), including persistence
of renewed sessions when required.

Pass the lot snapshot's `ObservedAt` as `until`, so that a sale the snapshot
could not have seen is left for the next read. Both instants are required and
`until` must be after `since`.

Each `Sale` is one execution:

| Field | Value |
| --- | --- |
| `InstrumentID`, `Symbol` | The order's instrument, with the symbol from its instrument record |
| `Quantity` | The execution's shares, as the broker's exact decimal string |
| `Amount` | USD with two decimals, after the reported fees |
| `ExecutedAt` | The execution's instant in UTC |

The time an order was placed or last updated, its limit price and its state are
not read, so a canceled order's executions are sales. The caller chooses the
calendar that turns `ExecutedAt` into a day.

## Amount

When all of an order's executions fall inside the period, the order's amount is
`executed_notional` minus `fees`, shared by shares across its executions so that
the parts add up to it exactly. Otherwise each execution inside the period is
its price times its shares, rounded to the cent, minus its own `fees`. Only
`fees` is subtracted, and either way `executed_notional` must be in USD; whether it already includes `cat_fees` is not yet
confirmed.

## What fails

The account must pass the shared
[eligibility rules](PORTFOLIO_READER.md#api). The reader asks
`GET /orders/` for the account's orders updated at or after `since`, and every
page is checked for origin, scope, cycles and completeness. Every order read,
buys included, must link to the requested account. For a sell order, a missing,
malformed or conflicting value that the result needs fails the whole read, as do
executions whose shares do not add up to `cumulative_quantity`, the same order
listed twice and a key stated twice in the response.

Failures return no sales. They are `ErrorIncompleteSnapshot`, or
`ErrorAuthRequired` when the session cannot be used, and their messages hold no
values, symbols or account numbers. Invalid arguments return `ErrorValidation`,
and an account the login cannot reach returns `ErrorBrokerAccountMismatch`.
A session check that the broker does not answer returns `ErrorBrokerRejected`,
and context cancellation and deadline errors propagate.

## Evidence

The field names and formats follow one read-only check of the order list on one
account on 2026-12-28. The reader itself has been exercised only against
loopback fixtures with invented data, not against Robinhood.
