## Summary

<!-- Briefly describe what this PR adds or fixes, and link any related issue. -->

## Contributor Rules Checklist

- [ ] **Politeness & Ethics:** Verified `https://<domain>/robots.txt` allows any new adapter/twin URL; zero CAPTCHA solvers; anti-bot evasion (if touched) remains strictly opt-in via `EDGEFETCH_EVASION=1` and never weakens `robots.txt`, `Content-Signal`, SSRF, or `402` non-payment.
- [ ] **Keyless MIT Adapters:** New built-in adapters (`internal/extract/manifests/` or `hub/src/extractors/`) use public, keyless endpoints or HTML (no paid B2B API keys).
- [ ] **Minimal Supply Chain:** Kept `go.mod` at 2 direct Go dependencies (`github.com/coder/websocket`, pure-Go `github.com/refraction-networking/utls` behind opt-in evasion, `CGO_ENABLED=0`) and added no unapproved npm dependencies in `hub/`.
- [ ] **Workflow & Key Hygiene:** Does not touch `keys/release-signing-pub.pem` or release-signing workflows without maintainer coordination.
- [ ] **Tests & Formatting:** Added/updated deterministic unit tests or `hub/test/fixtures/adapters/<slug>.json` fixture (`gofmt -s`, `go test -race ./...`, and `cd hub && npm test` pass).
- [ ] **Inbound = MIT + DCO (`git commit -s`):** I have signed off my commits (`Signed-off-by:`) and license this contribution inbound under the [MIT License](../LICENSE).
