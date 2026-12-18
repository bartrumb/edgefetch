# Security findings so far

EdgeFetch was written mostly by coding agents, so passing tests alone did not seem like enough. Between versions 2.5.1
and 2.7.8 we ran nine review rounds in which separate reviewers, also language models, tried to break the code with
working exploits. Every confirmed bug got a regression test. No outside firm has audited EdgeFetch.

This page describes the kinds of bugs that turned up. To report a new one, see [SECURITY.md](../SECURITY.md).

## The sanitizer and the renderer disagreed

EdgeFetch leaves code blocks alone and cleans everything around them. Chat interfaces then render the result with
their own Markdown parser. If the two disagree about where a code block ends, an `<img onerror=...>` that EdgeFetch
took for code becomes live HTML.

Reviewers found several such disagreements:

- a fence indented by four spaces, which CommonMark treats as an indented code block and not as a fence;
- a fence opened in a quote or list, which ends when the quote or list ends, even without a closing line;
- a bare link directly followed by a backtick, where the link swallows the backtick and shifts every later pair;
- escaped backticks, unusual line separators, and links whose `javascript:` was hidden in entities.

One of these came back: a fix in 2.6.3 was undone by a change in 2.7.0 that trimmed non-breaking spaces after the
fences had been checked, and closed again in 2.7.1.

Since then the sanitizer does not try to be clever about inline code. Outside fenced blocks, every remaining `<` is
escaped and every link with a scheme we do not allow is removed. The code is in
[`internal/extract/sanitize.go`](../internal/extract/sanitize.go).

## Users of a shared hub were not separate enough

- A signed-in browser session lasted its full eight hours after the account had been disabled. Each request now checks
  the account.
- The owner was recognised by GitHub user name. After a rename, someone else could have registered the old name. The
  owner is now identified by the numeric account id.
- A scrape with custom headers could be stored in, or answered from, the cache that all users share. Such requests are
  now private in every cache.

## Small inputs took a very long time

A two-megabyte page can hold thousands of unclosed tags or brackets. Code that searches ahead from each one takes
quadratic time, and some regular expressions are worse. Reviewers found this in the tag scanner, the link resolver, the
selector engine, and in a checker that was meant to reject slow expressions from users.

Expressions now run on Go's `regexp`, which is linear by design. The scanners remember positions from which a search
has already failed, and depth and node counts are capped. We rejected the easy way out, skipping the check on
suspicious input, because an attacker could then pad a page to switch the check off.

## Ways into the private network

- Checking a URL before fetching it is not enough. A name can resolve to a public address during the check and to
  `127.0.0.1` a moment later. The address is now checked when the socket connects, in the fetcher, the browser's proxy,
  and the hub's own calls.
- A rendered page could open connections the proxy did not see, through WebRTC, QUIC or DNS. These are switched off.
- Headers that the caller supplied for one site could reach another one through a frame or a redirect. They are now
  attached only to requests for the same scheme, host and port.
- On Windows, Chromium inherited open sockets from its parent process. It now gets a list of the handles it may have.
- On Linux, EdgeFetch refuses to render without a sandbox, and does not add `--no-sandbox` on its own.

## The self-hosted hub and its telemetry

- Connections that never finished their first request could use up all file handles. There are now limits per address,
  with room kept for health checks.
- The hub's tracing accepted an internal header as proof that a request was authenticated, so a caller could send it
  too. The state is now kept in memory.
- Version strings sent by the opt-in telemetry could contain a host name in their build suffix. The suffix is removed.

## Where the tests are

[`internal/browser/security_audit_test.go`](../internal/browser/security_audit_test.go),
[`internal/politeness/security_audit_test.go`](../internal/politeness/security_audit_test.go),
[`internal/hub/hub_security_test.go`](../internal/hub/hub_security_test.go) and
[`hub/test/security-audit.test.ts`](../hub/test/security-audit.test.ts). Fuzz tests for the parsers run in CI.
