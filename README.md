# service-api-chain

The MetaCensus API over Hyperledger Fabric. It implements [`metacensus/library-api`](https://github.com/metacensus/library-api)'s persistence port, `store.Store`, and serves it through that module's shared server, `go/service`. It also implements the optional `store.DeviceLinks` port, in the API's memory (`internal/devicelinks`): the links are unsigned and are short-lived (the lifetime `go/service` sets), so they never reach Fabric, and the API runs as one replica. Its sibling, [`service-api-standard`](https://github.com/metacensus/service-api-standard), serves the same contract over Postgres.

The store spans two deployables, built from this one module:

- **the API** (`cmd/service`, `Dockerfile` target `service`), which reaches the peers through a Fabric gateway;
- **the chaincode** (`cmd/chaincode`, target `chaincode`), chaincode-as-a-service the peers dial.

The peers serve the chaincode on `metacensus.users`, `metacensus.topics`, `metacensus.orgs`, and `metacensus.topic.<uuid>` per topic ([`internal/channels`](internal/channels/channels.go)). Publications, which every topic shares, live on `metacensus.topics` with their versions and files; a topic's papers and protocol registrations on its own channel with its props and votes. The API creates none of them; a prop on a topic whose channel does not exist yet is refused.

Design decisions are in [AGENTS.md](AGENTS.md).

## Endpoints

- **`/metacensus/api/v1/…`** — the contract's authenticated surface; its route manifest is `go/server/routes` in `metacensus/library-api`.
- **`GET /healthz`** — liveness for the container runtime, outside the prefix; it does not touch the peer.

## Configuration

The API:

| Variable | |
|---|---|
| `FABRIC_PEER_ENDPOINT` | The peer gateway, `host:port`. |
| `FABRIC_PEER_TLS_CA` | PEM CA for the peer's TLS. Required unless `FABRIC_PEER_PLAINTEXT=1`. |
| `FABRIC_PEER_AUTHORITY` | Optional gRPC authority / TLS server name override. |
| `FABRIC_MSP_ID`, `FABRIC_CERT`, `FABRIC_KEY` | The identity every transaction is submitted under: its MSP and PEM cert and key paths. |
| `FABRIC_CHAINCODE` | The chaincode's name on every channel. |
| `ALLOWED_ORIGINS` | Must equal the chaincode's `ALLOWED_ORIGINS` below; a device link's possession is held to the same origins. |
| `PORT` | Default `3001`. |

The chaincode:

| Variable | |
|---|---|
| `CHAINCODE_ID` | The package id the peer installed. |
| `CHAINCODE_NAME` | This chaincode's name on every channel, by which it reads the others. |
| `CHAINCODE_SERVER_ADDRESS` | `host:port` to listen on. |
| `ALLOWED_ORIGINS` | Comma-separated WebAuthn origins a participant signature may name. |
| `CHAINCODE_TLS_CERT`, `CHAINCODE_TLS_KEY`, `CHAINCODE_TLS_CLIENT_CA` | Server TLS, optionally mutual. Required unless `CHAINCODE_PLAINTEXT=1`. |

## Tests

`make help` lists the targets; `make check` runs what CI's build runs.

## Releasing

`make release TYPE=patch|minor|major` tags and pushes; the tag publishes `docker.io/metacensus/service-api-chain` (the chaincode image is tested in CI, not published). It logs in through the `github-service-api-chain` OIDC connection in the Docker organization, so no secret is stored. It refuses while `go.mod` requires an unreleased `github.com/metacensus/library-api`. Each api release opens a `deps/library-api-vX.Y.Z` pull request here that merges itself once CI passes ([metacensus/library-api#97](https://github.com/metacensus/library-api/issues/97)); one that fails CI waits for a person.

## License

AGPL-3.0-only ([LICENSE](LICENSE)).
