# AnvisPanel — Scaling and resilience

AnvisPanel has to be cheap to run on one small server and still hold up when a provider grows to
many servers and many thousands of accounts. It does that by keeping two kinds of work apart:

- **Control-plane work** — logins, lists, forms, API calls from billing systems and apps. Many
  small, fast requests. Scaled by making `anvisd` stateless and running more copies of it.
- **Node work** — writing vhosts, reloading services, creating users, issuing certificates. Few,
  slow, privileged operations that belong to one hosting server. Scaled by giving every server
  its own agent and putting all such work through a durable job queue.

```
                         load balancer / nginx (TLS, rate limits, real IP)
                  ┌───────────────┬───────────────┬───────────────┐
                  ▼               ▼               ▼               ▼
              anvisd #1       anvisd #2       anvisd #3   …  (stateless replicas)
                  │               │               │
                  └───────┬───────┴───────┬───────┘
                          ▼               ▼
                 store: PostgreSQL     job queue (in the store, SKIP LOCKED)
                 (SQLite on 1 server)          │
                                               ▼ mTLS, typed RPC, node-addressed
                        ┌──────────────────────┼──────────────────────┐
                        ▼                      ▼                      ▼
                 anvis-agent node-1     anvis-agent node-2     anvis-agent node-N
                 web · mail · DNS · DB  web · mail · DNS · DB  …
```

## 1. Deployment sizes

| Size | Shape | Store | When |
|---|---|---|---|
| **Single** | one server: `anvisd` + `anvis-agent` on the hosting node | SQLite (WAL), embedded | default install; up to a few thousand accounts |
| **Fleet** | one control-plane `anvisd`, an `anvis-agent` on every hosting node | SQLite or PostgreSQL | more servers; customers placed per node |
| **HA** | 2+ `anvisd` replicas behind a load balancer, PostgreSQL with a standby | PostgreSQL | no single point of failure for the panel |

The same binary serves all three; the size is configuration (`store.driver`, `nodes`), not a
different product. Moving up a size is an online migration (`anvisd store migrate --to postgres`).

## 2. Design rules that make it scale

1. **Stateless API processes.** Sessions, jobs, rate-limit counters and caches that must be
   shared live in the store, never only in process memory. Any replica can serve any request.
2. **One store interface, two drivers.** Every query goes through `internal/store`; SQL is kept
   portable (no SQLite-only features in queries; migrations per driver where they differ).
3. **Every privileged action is a job.** A request records an idempotent job (`job_id`,
   `node`, `kind`, typed payload) and returns; workers claim jobs (`SELECT … FOR UPDATE SKIP
   LOCKED` on PostgreSQL, an immediate transaction on SQLite), call the node's agent and record
   the outcome. A crash in the middle is retried safely because every agent operation is
   idempotent (it converges to the desired state instead of "doing a step").
4. **Per-node concurrency limits.** Each node accepts a bounded number of concurrent operations
   and service reloads are coalesced (100 site changes → one nginx reload), so a burst of orders
   cannot overload a hosting server.
5. **Backpressure, not collapse.** Every handler has a deadline; request bodies are capped;
   per-caller and per-IP rate limits answer `429` early; the job queue has a high-water mark and
   reports "busy" instead of growing without bound.
6. **Reads are cheap.** Lists and forms are answered from the store (indexed, no shelling out),
   never by scanning config files or calling the agent. Usage numbers (disk, traffic, CPU) are
   collected in the background and read from the store.
7. **Node-addressed RPC.** The agent protocol carries the node in every call from day one; on a
   single server it is a unix socket, on a fleet the same messages travel over mTLS.
8. **Observable.** Prometheus metrics (request rate/latency per function, job queue depth and
   age, agent call latency, per-node health), structured JSON logs with request IDs, pprof on
   a loopback-only port, `/healthz` (alive) and `/readyz` (store and agent reachable).
9. **Safe under failure.** The panel keeps serving reads when an agent or MySQL is down; writes
   for that node queue up and run when it is back. Imports and migrations are single
   transactions. Backups of the store are online (SQLite backup API / PostgreSQL base backups).

## 3. Targets and how they are checked

| What | Target (single small server, 2 vCPU) |
|---|---|
| `/ispmgr` list / form reads | ≥ 2 000 requests/s, p99 < 50 ms |
| Concurrent clients | 1 000 keep-alive connections without errors |
| Burst of account creations | 500 queued orders processed without failed jobs, one reload per batch |
| Memory of `anvisd` | < 150 MB at 10 000 accounts |

`deploy/tools/loadtest` drives the real HTTP endpoint with a configurable mix of functions and
concurrency and prints throughput and latency percentiles; results are recorded in the release
notes. Go benchmarks cover the hot paths (request parsing, document encoding, store queries).
