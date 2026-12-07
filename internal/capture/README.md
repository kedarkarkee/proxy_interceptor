# internal/capture

**Purpose:** the data model and storage for captured traffic. Everything the UI shows comes from here.

**Used by:** `proxy` (writes), `api` and `export` (read). It has no dependencies on other internal packages.

## Files

| File | What it does |
|---|---|
| `entry.go` | `Entry`: one captured exchange. It holds method, URL, request/response headers and bodies, status, timings, device, error, WebSocket messages and tunnel byte counts. `Kind` is `http`, `websocket` or `tunnel`; `State` is `pending`, `complete` or `error`. `Body` stores the captured bytes, the real size and a truncated flag. `Timings` uses HAR phases in ms (-1 = not applicable). `Summary` / `Summarize()` is the compact row sent to the Network table. `MimeType()` and `ResourceType()` classify a response the way the DevTools "Type" column does (xhr, document, script, image…), falling back to the file extension. |
| `store.go` | `Store`: a thread-safe, bounded, in-memory log of entries. `Add` assigns an ID; `Update(id, fn)` is the only way to change an entry. Every change bumps a global sequence number, so `Since(epoch, seq)` can return just the entries that changed (this is how the UI polls). Old entries are evicted beyond `Limits` (10,000 entries / about 1 GiB of bodies by default). `Clear` bumps the epoch so pollers reset. `SetPaused` stops recording without stopping traffic. `Get`/`Snapshot` return copies. |
| `limitbuf.go` | `LimitBuffer`: an `io.Writer` that keeps at most `Limit` bytes but counts everything. Used to capture bodies of any size without unbounded memory. |
| `store_test.go` | Polling by seq/epoch, eviction by count and by bytes, pause, copy-on-read, `LimitBuffer`, resource-type classification. |

## Rules
- Never modify an `Entry` returned by `Get`/`Snapshot` and expect it to be saved. It's a copy; use `Update`.
- Body byte slices are never modified after being stored, so copies may share them safely.
- `Update` on ID 0 (recording was paused when the entry would have been added) is a harmless no-op.
