// Package crawl fetches batches of URLs over HTTP/1.1 by default (with opt-in HTTP/2) while enforcing host pacing, `robots.txt`,
// redirect checks, and body size limits.
//
// Batches are grouped by host and run sequentially per host across up to four hosts at once.
// When a site-specific HTML adapter matches the host and path, the crawler requests HTML first;
// if the adapter produces nothing on `200 OK`, it falls back politely to companion or negotiated
// Markdown and then to general HTML extraction. A blocked or non-OK first reply stops right away.
//
//   - Hop-by-hop redirects: `http.Client.CheckRedirect` returns `http.ErrUseLastResponse` so
//     every redirect re-runs [PublicHTTPS], host locks, cooldowns, `robots.txt`, and dial-time
//     address checks. Caller headers are dropped once a chain leaves the original origin, and
//     HTTPS-to-HTTP downgrades end the fetch.
//   - Bounded reads and socket reuse: bodies read through `io.LimitReader(resp.Body, maxBytes+1)`
//     so oversized replies close cleanly while normal replies drain to EOF and reuse connections.
//     Default limits are 8 MiB per body (`DefaultMaxBytes`, up to 16 MiB) and 16 MiB per batch
//     (`DefaultMaxTotalBytes`, up to 18 MiB).
//   - Disk-streamed PDFs: PDFs up to 64 MiB by default (`MaxStreamingPDFBytes`, overridable via
//     `EDGEFETCH_MAX_PDF_BYTES`) stream to an unlinked temporary file so Poppler `pdftotext` can
//     read them without holding the full file in Go memory.
//   - Panic recovery: parser panics are recovered per request while releasing the host lock
//     through `holdingHost`, so one bad page never stalls a host or crashes the node.
package crawl
