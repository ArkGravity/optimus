# Inventory: distinguish unexpected cloud responses from configuration errors

## Problem

Aliyun and GCP collectors return `43205` ("invalid asset collection
configuration") both for genuine configuration problems (SDK
`InvalidParameter`/`InvalidRegion`, GCP 400/404, bad scope or region input)
and for local validation of the cloud response body (missing sets, pagination
inconsistencies, unexpected cursors, malformed addresses). The second class is
not something the operator can fix in configuration, and nothing in the logs
says which check failed. The 2026-12-23 Aliyun instance failure
(`DescribeNetworkInterfaces` returning `NextToken` under page-number paging)
was reported as `43205` and needed a CLI investigation to locate.

## Decisions

1. New provider-neutral code `43210` `CodeAssetsUnexpectedResponse`, key
   `assets.provider.unexpected_response`, fixed text "cloud API returned an
   unexpected response". HTTP status 502 (upstream answered, but not as
   expected). Sync runs store it like the other provider codes.
2. Aliyun and GCP response-body validation returns `43210`. Input, scope,
   key-shape and region validation, and SDK errors classified as
   `InvalidParameter`/400/404, keep `43205`.
3. Diagnostics: a `43210` error carries the source site
   (`<provider>/<file>.go:<line>`) captured at construction. Provider SDK
   errors carry the provider's native error code (filtered to
   `[A-Za-z0-9._-]{1,64}`) and HTTP status. Both are fixed, payload-free
   values. They are written only to the server log
   (`assets.sync.unit.failed`, with `run_id`, `code`, `site`, `native_code`,
   `status`); never to API responses or `assets_sync_runs` rows.
4. AWS is out of scope: it keeps its own `43102`–`43107` mapping.

## Non-goals

No schema change, no new UI surface beyond the `43210` locale strings.
