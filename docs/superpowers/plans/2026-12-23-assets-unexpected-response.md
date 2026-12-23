# Plan: assets unexpected-response code and diagnostics

Spec: [design](../specs/2026-12-23-assets-unexpected-response-design.md).

1. `internal/infra/errors`: add `CodeAssetsUnexpectedResponse = 43210`, map
   it to HTTP 502.
2. `internal/modules/assets/errs`: add the code alias, key, `ProviderError`
   case, and the `Diagnosed` error (site/native code/status) with
   `UnexpectedResponse()`, `WithNative()` and `DiagnosisOf()`. Unit tests first.
3. Aliyun and GCP providers: `unexpectedResponse` replaces `configError()` at
   response-validation sites; `safeError` preserves an existing diagnosis and
   attaches native SDK code/status. Failing tests first (Aliyun instances,
   GCP), then update the existing malformed-response assertions to `43210`.
4. Sync engine: pass `43210` through `safeProviderError`; `SetLogger` and log
   `assets.sync.unit.failed` with the diagnosis in `finishScopedFailure`;
   wire the module logger.
5. Web: add `43210` to zh-CN and en-US locales; `bun run i18n:check`.
6. Fold into `docs/architecture/inventory.md`; run assets tests, `make lint`,
   web checks.
