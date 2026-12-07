# internal/decode

**Purpose:** servers usually compress responses (`Content-Encoding: gzip`, `br`…). The proxy forwards them
compressed, untouched, but people need to read them. This package decompresses captured bodies for display
and export only.

**Used by:** `api` (detail view, body endpoint), `export` (HAR). **Uses:** `andybalholm/brotli`,
`klauspost/compress/zstd`.

## Files

| File | What it does |
|---|---|
| `decode.go` | `Body(contentEncoding, data)` supports `gzip`/`x-gzip`, `deflate` (both zlib-wrapped and raw, because many servers get this wrong), `br` and `zstd`, plus chains like `gzip, br`, undone in reverse order. If decoding fails partway, for example because the capture was truncated at the body-size limit, it returns the bytes decoded so far **and** the error, so the UI can show partial content with a warning. Unknown encodings return the input unchanged with an error. Output is capped at `MaxDecoded` (64 MB) to protect against decompression bombs. |
| `decode_test.go` | Every encoding round-trip, chained encodings, partial output from truncated input, unknown encodings. |
