# Module Specification: Data Sensitivity & Model Clearance HTTP Headers (`SPEC-BH-PRIV-001`)

- **Status:** Approved
- **Related RFC:** `cosmos-star/docs/rfcs/0024-data-privacy-mode-and-model-isolation.md`
- **Last Updated:** 2026-12-27

## 1. Purpose
Blackhole is the Single Source of Truth (SSOT) for the sensitivity classification of its stored files, albums, books, and vault contents. Rather than having upstream AI engines hardcode Blackhole paths (e.g. `.relex`), Blackhole exposes sensitivity levels via standard HTTP headers and enforces pre-flight clearance checks when requested by an AI Agent/plugin.

## 2. Classification Rules (`X-Cosmos-Sensitivity`)
Every HTTP response emitted by Blackhole MUST include the `X-Cosmos-Sensitivity` response header:
- **`S3` (Restricted / Highest Privacy)**:
  - `/api/vault` or `/api/vault/*`
  - Query parameter `show_hidden=1` or `show_hidden=true`
  - Any request URL path or query parameter (`dir`, `path`, `file`, `target`) matching `album.IsHiddenPath(...)` (e.g. `.relex`, any dot-prefixed path segment)
- **`S2` (Confidential / Private)**:
  - Any request URL path or query parameter (`dir`, `path`, `file`, `target`) containing a `private` path segment (e.g. `/shared/private/...`, `dir=private`)
- **`S0` (Public)**:
  - `/public`, `/public/*`, `/api/nas/endpoints` (when not overridden by `S2`/`S3` path or query rules)
- **`S1` (Internal / Default)**:
  - All other routes

## 3. Pre-Flight Enforcement (`X-Cosmos-Model-Clearance`)
- When the request header `X-Cosmos-Model-Clearance` is **absent or empty**, the middleware MUST allow the request to proceed normally (zero impact on human browsers and standard clients).
- When `X-Cosmos-Model-Clearance` is **present**, it is parsed strictly (`S0=0, S1=1, S2=2, S3=3`; unknown=`-1`).
- If `clearanceRank < requiredRank`, the middleware MUST immediately abort with `403 Forbidden`, keep `X-Cosmos-Sensitivity` set on the response, and return JSON `{"error":"privacy clearance denied","required_sensitivity":"...","model_clearance":"..."}` **before** executing any storage/album/vault handler.
