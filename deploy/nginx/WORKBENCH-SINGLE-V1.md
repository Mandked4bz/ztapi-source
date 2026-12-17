# Workbench single-v1 at the origin

The public frontend template does not own the Workbench pilot routes. In the
origin Workbench overlay, include `workbench-single-v1-headers.conf` **inside**
the location(s) for `/__workbench_budget/(messages|responses)(/subscribe|/cancel)?`.
For an existing origin image, mount the snippet read-only at
`/etc/nginx/snippets/workbench-single-v1-headers.conf`. Replace any inline copies
of these ten directives; do not add duplicates or place the snippet at server
scope (location-level `proxy_set_header` changes inheritance).

Keep `proxy_pass_request_headers off`, the other existing request headers, and
`proxy_next_upstream off`. Do not include this file in Main, Market, legacy
reserve/release, or public fallback locations. Verify the expanded `nginx -T`:
all six endpoint paths must use the Workbench sidecar and have each of the ten
headers mapped exactly once. A syntax check alone does not verify forwarding.
`TestWorkbenchFusedNginxHeaderAllowlist` checks actual forwarding and rejection
of undeclared headers through Nginx without contacting production.
