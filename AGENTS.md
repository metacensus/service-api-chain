# Working on service-api-chain

Decisions with no single declaration to sit beside. Per-declaration detail is a comment beside the code; the [README](README.md) orients an operator.

## Adding a route

A route starts in the contract and `store.Store`; here it needs a `wire` transaction, a `Dispatch` case, and `gateway` and `ledger` methods — the compiler asks for the methods, `storetest` for the rest. A route on a topic names its channel through `channels.Topic` in `gateway`, and anything its `ledger` method needs from users or topics goes through `ledger.Registry`. `go list -f '{{.ImportPath}}: {{.Doc}}' ./...` maps the packages.

## When library-api's store.Store changes

**This repo implements first.** Write the method against the unmerged library-api with `go mod edit -replace github.com/metacensus/library-api=<your library-api checkout>`, locally, and merge it here; a method `store.Store` does not declare yet is harmless. Then library-api adds it to `Store`, and its **service-api-chain api-check** builds this repo's `main` against the library-api pull request and runs `make api-check` ([metacensus/library-api#92](https://github.com/metacensus/library-api/issues/92)). Keep `api-check` to what a library-api change can break here.

**Pull requests here run against library-api's `main` too** (**Against library-api's main**), so neither `main` breaks the other. Both repos merge only through a merge queue ("Merge when ready"); only organization owners can bypass it.

## Rules below the seam

- **A record lives on the channel kind that owns it** ([#10](https://github.com/metacensus/service-api-chain/issues/10), [#15](https://github.com/metacensus/service-api-chain/issues/15)).
- **Signatures are verified in chaincode**, under `ALLOWED_ORIGINS` — `go/store`'s promise, kept on the peer, not the gateway.
- **The service and chaincode images ship together, and the chaincode never rolls back past key revocation**: an older chaincode reads a revoked key as live and answers `GetKey` with two items where the newer one answers three.

## Testing against Fabric

| Layer | Runs against |
|---|---|
| `ledger` unit | `memkv` |
| `gateway` unit + `storetest` | the real client encoding into the real `chaincode.Dispatch` over a `memkv` per channel |
| `gateway`, `-tags=integration` | Microfab, with the chaincode served from the test process: conflicts, the peer's refusal of a channel it has not joined, and `storetest` with a channel created per topic |
| `integration/`, `-tags=artifact` | Microfab and both built images on one Docker network, over HTTP |

- **[Microfab](https://github.com/hyperledger-labs/microfab)**: one container with the chaincode-as-a-service builder, so no Fabric binaries or docker-in-docker (`internal/fabrictest`).
- **Prove a promise of `store.go` in `storetest`** in `metacensus/library-api`, not here. Test here only what is Fabric's: the wire, error classification, determinism.

## Not yet

- **Password hashes** written before library-api v0.45.0 stay in block history and in the world state of older email records; nothing reads them ([#1](https://github.com/metacensus/service-api-chain/issues/1)).
- **Any channel member can invoke the chaincode** under any `callerID`, so `CreateProp` holds a prop's `author_id` to the caller and its target to the topic's members in chaincode, and the other writes do not yet ([#2](https://github.com/metacensus/service-api-chain/issues/2)).
- **Key requests** are held in the API process's memory (`internal/keyrequests`), off the ledger, so a request made on one replica is unseen by another and the API runs as one replica ([#5](https://github.com/metacensus/service-api-chain/issues/5)).
- **Sessions and login challenges** are `auth.MemorySessions` and `auth.MemoryChallenges`: a restart logs everyone out and the API runs as one replica ([#5](https://github.com/metacensus/service-api-chain/issues/5)).
- **`cmd/service` creates no topic channel**; infra's Temporal workflows will ([#3](https://github.com/metacensus/service-api-chain/issues/3)).
