# Deterministic support actions

The main Web and support processes share an independently generated 32-byte
binary key. Mount the file read-only under each process's runtime UID and set
`ZTAPI_SUPPORT_ACTIONS_SECRET_FILE`. The Telegram process does **not** get
this key. It uses its existing separately keyed Telegram bridge.

Give the site support process `ZTAPI_SUPPORT_ACTIONS_URL`, pointing at
`http://<active-web-alias>:3000/internal/support-actions` on the private
application network. Do not expose that port publicly or allow the
`/internal/` namespace through public Nginx routes. Both main Web and admin
domains must reject the endpoint with 404. Shared Redis is required; loss of
Redis denies authorization and upstream reads, with no local counter fallback.

Enable `ZTAPI_SUPPORT_ACTIONS_ENABLED=true` only in the Telegram service
after the main Web endpoint and site support bridge have been verified. Keep
the same SQLite stores, receiver locks, network aliases, and group flags.
Do not add DB grants or move the TronGrid key into either support process.

Use a synthetic, absent public request ID for internal HMAC smoke tests. Do
not test against an existing hold, dispatch a paid model request, or assume
that a mismatched or unreadable supplier statement authorizes a release.
Xcloud zero-charge cases still require the aged collector proof and its
original atomic sample checks. Billed Xcloud requests require the separately
collected debit and unambiguous statement buckets.

Compare the old and new main read-side reports on the same DB cutoff before
switching the sole worker. Verify the existing support receipt reader against
both stores. Preserve the prior containers and edge config; on rollback
stop the new Telegram receiver first, then drain the new site support
process before reverting the main Web/Worker. A replayed nonce is never a
retry mechanism.
