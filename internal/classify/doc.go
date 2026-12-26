// Package classify inspects HTTP status codes, headers, and response bytes to decide what came
// back from a fetch and whether another node may retry it.
//
// Every fetched [Kind] (`scrape`, `render`, `pdf`, `json`, `feed`, `page`, `text`, `catalog`,
// `binary`) maps to one [Outcome]:
//
//   - [OutcomeOK]: valid 2xx response matching the requested [Kind] (such as a `%PDF-` header
//     for [KindPDF] or valid JSON for [KindJSON]).
//   - [OutcomeChallenge]: bot check or CAPTCHA (`cf-mitigated` header or challenge markup).
//     Stops remaining queued URLs for that host immediately and is never retried on another node
//     or browser (`RetryOnAnotherExecutor`). Real article prose overrules challenge keywords that
//     appear in ordinary text.
//   - [OutcomeRateLimited]: plain HTTP `429` without a challenge marker. Stops remaining queued
//     URLs for that host (`not_tried`) and records the `Retry-After` cooldown in
//     `internal/politeness`.
//   - [OutcomeStop]: origin block or overload (`403`, `503`), halting remaining queued URLs for
//     that host (`not_tried`).
//   - [OutcomeGone]: missing or removed resource (`404`, `410`).
//   - [OutcomeSkip] / [OutcomeError] / [OutcomeNotTried]: skipped content, transport or format
//     errors, or sibling URLs left unfetched after a host halt.
package classify
