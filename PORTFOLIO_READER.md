# Experimental portfolio reader for Portfolio Pilot

This reader is for synthetic development and read-only qualification. `PortfolioSnapshot.WriteEligible` is true only after the reader's completeness checks succeed; it does not authorize a real import. Broker book and tax basis are returned as reported; their meaning is not independently qualified. Live ETF-lot and genuinely empty-account cases remain unobserved, and real imports require separate qualification and authorization. The API's web endpoints and response schemas are not a published stable contract. Account and instrument classifications below are conservative provisional assumptions; unknown shapes fail.

## API

Session operations require macOS or Linux; other platforms return `ErrorAuthRequired`. Linux execution is outside the current validation scope.

`NewPortfolioConnection(profile, sessionDir)` creates a connection for a path-safe profile (empty selects `default`). An empty directory selects rhx's normal host-local session directory; an explicit directory must be absolute. `Login(ctx, PortfolioCredentials{Username, Password}, waitForChallenge)` injects credentials for explicit authentication without a keyring. Human verification uses the existing interactive challenge flow when enabled. `RefreshSession(ctx)` uses only an existing session and never starts password login or waits for a challenge. `Snapshot(ctx, accountNumber)` also performs session-only authentication and reads one exact account. It may refresh an expired session and persist the refreshed session, so it is not a GET-only or session-write-free operation. A `CLIError` code distinguishes `ErrorAuthRequired`, `ErrorBrokerAccountMismatch`, and `ErrorIncompleteSnapshot`. Context cancellation and deadline errors propagate. Do not log credentials, full account numbers, session contents, or raw HTTP responses.

Calls for the same profile through this API serialize across processes using a private lock file; refreshed sessions are replaced atomically with owner-only permissions. Other existing rhx interfaces do not participate in that lock and must not update the same session concurrently. Separate profiles use separate files. Login takes credentials in memory and does not persist them in the keyring. The caller is responsible for secure credential sourcing. The reader rejects redirects and limits authenticated pages to the expected HTTPS API origin and endpoint; it performs no retries and bounds reads by context and request timeouts.

Account eligibility is shared by `Snapshot`, the [cash reader](CASH_READER.md) and the [sales reader](SALES_READER.md): an account must report an active, non-deactivated individual, self-directed RHF cash or margin account with no futures account or advisory variant, and the exact number and account URL. Account, positions, options and lots use paginated `results`/`next` objects. The snapshot reader checks scoped equity and options, instrument detail, portfolio `market_value`, and open lots; re-reads positions and options to detect observable drift; and checks each lot sum using exact decimal arithmetic. An empty inventory with nonzero `market_value` is rejected. It accepts `stock` and `etp` with `tax_security_type=etf`; a nonzero option, ETN or unknown type fails. Public metadata provides examples of ETF and ETN tags but not an exhaustive enum contract. These routes do not yet prove enumeration of every possible security or all empty-account semantics. A separately owned crypto account is not read by this API. Reader eligibility does not establish coverage for an account configuration; that requires independent qualification before import.

Each lot must report the exact `account_number` and `instrument_id`; if account or instrument URL references are present, they must match too. Position and options rows retain their separate ownership checks.

`PortfolioLot.Quantity` maps the broker's full `quantity`, including reserved shares, not `quantity_available`. `OpenDate` maps `open_date`; explicit null becomes nil, while a missing or malformed date fails. `BookCostBasis` and `TaxCostBasis` map `book_cost_basis` and `tax_cost_basis`. Both keys must be present: explicit null becomes nil, and any other value must be a decimal string within the limits below, returned exactly as reported. A missing key, non-string, empty string, negative, exponent or over-precise value fails without naming the value. Zero is a known value, and the two may differ. No basis is derived from average price, cost per share, orders, or arithmetic. `BasisCurrency` is nil when no recognized currency is supplied; pp applies its USD default. Recognized explicit currency fields are `basis_currency`, `book_cost_basis_currency`, `tax_cost_basis_currency`, and `currency`; a non-USD or malformed value fails. Their precise broker schema and the meaning of absent currency require qualification. Exact nonnegative quantities and basis values are limited to fewer than 10^20 and at most 18 fractional digits. `ObservedAt` is the UTC completion time; pp would use its UTC date as the observation date.

## Local joint development

Keep the workspace files outside both repositories. From an independent local directory, create a workspace referencing the two existing checkouts, for example:

```sh
mkdir -p /tmp/pp-rhx-workspace
GOWORK=off go work init /absolute/path/to/portfolio-pilot /absolute/path/to/robinhood-cli
```

Run `go work init` with that independent directory as the working directory, then run pp checks with `GOWORK=/tmp/pp-rhx-workspace/go.work`. The workspace and local-path replacements must not be committed to pp. Joint testing and standalone cold-cache release acceptance are pending. The approved publication route is a reviewable branch in the public asednev fork, followed by a versioned remote replacement in pp.

## Qualification needed

- Broker-basis verification is deferred; the reader reports book and tax basis without verifying what they mean.
- Establish complete enumeration of nonzero securities for each permitted account/product configuration, exact account and instrument classification fields, portfolio valuation semantics, currency representation and empty-account behavior. The prior read-only sample is bounded evidence for one account, not general coverage.
- Complete joint pp/rhx tests and standalone verification. Independently qualify coverage and obtain required authorization before real imports.
