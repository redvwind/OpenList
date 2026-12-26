# 50k-item benchmark (2026-12-26)

Gated harness: `OPENLIST_BENCH50K=1 go test ./server/handles/ -run '^TestEmbyBench50K$' -count=1 -v`
(skipped by default; deterministic seed, no network).

Seed: exactly 50,000 media rows — 40,000 single movies, 8,000 rows in 4,000
multi-version TMDB pairs, 2,000 TV folder rows × 6 JSON episodes (12,000
episodes); 46,000 root results after grouping; inline cover/backdrop data
URIs, genres, tags, 9,600 sidecar subtitle states. Measured with
GOMAXPROCS=2 on a shared host (not a constrained-host certification);
independent re-run reproduced the numbers below.

| Metric | 1 scope | 8 scopes |
|---|---:|---:|
| Cold snapshot build | ~2.4–2.9 s | ~11.9–13.9 s total |
| SQL statements (cold) | 50,109 | 836 (path-meta cache warm) |
| Snapshot heap delta | 94 MiB | 719 MiB |
| Heap after browsing | 229 MiB | 854 MiB |
| Warm recursive list p50/p95 | ~23–26 / 27–40 ms | ~26 / 198–232 ms |
| Search hints p50 | ~4–6 ms | ~5 ms |
| Facets warm p50 | ~4 µs (first ~0.41 s) | ~4 µs |
| PlaybackInfo p50 | ~0.10 ms | ~0.10 ms |

## Findings

- **Sort fix included**: the name-sort comparator lowercased both names on
  every comparison; single-key name sorts now precompute lowercase keys once.
  Warm recursive-list median improved ~7.8× (1 scope) / ~14.9× (8 scopes).
- **Cold load still does per-path SQL** (~50k statements): path permission
  checks query each unseen exact path before falling back to ancestors.
  A permission-aware bulk lookup is future work — it must not weaken
  restricted-file checks.
- **Capacity**: one active full-library user at 50k items is feasible on
  1.7 GB / 2 vCPU with this compact seed; eight fully warmed full-library
  scopes (~854 MiB heap with one user's responses, ~1.75 GiB extrapolated
  for eight) are not safe to budget on 1.7 GB. Real artwork bytes matter:
  snapshots retain cover/backdrop fields, so check actual totals before
  scaling. Prefer few active scopes and monitor RSS/GC.
