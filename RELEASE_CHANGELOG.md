## [v1.32.0-rc1](https://github.com/provenance-io/provenance/releases/tag/v1.32.0-rc1) 2026-12-08

Provenance Blockchain version `v1.32.0` contains some exciting new features, improvements and bug fixes.

Building or installing `provenanced` from source now requires [Go 1.27](https://golang.org/dl/).
Linting now requires `golangci-lint` v2.15.0.

---

> [!IMPORTANT]
> **Advance notice: Linux release binaries will require a newer glibc in an upcoming release**
>
> This doesn't affect `v1.32.0`. In a future release, we'll move the Linux release build from Ubuntu 20.04 to Ubuntu 22.04.
> After that change, the `provenanced` and `libwasmvm` binaries in the Linux release zip will require **glibc 2.35 or newer**.
>
> To prepare, validators and node operators who use the published Linux release binaries should check their hosts now:
>
> ```bash
> ldd --version
> ```
>
> If it reports a version older than 2.35, plan to upgrade the operating system (e.g. to Ubuntu 22.04+ or Debian 12+) before that release.
> Hosts on Ubuntu 20.04, Debian 11, or RHEL/Rocky/Alma 8 will be affected.
> On a host that hasn't been upgraded, the new binary will fail to start with an error like ``version `GLIBC_2.35' not found``.
> This is especially important if you use Cosmovisor with auto-download, because the failure would happen at the upgrade height.
>
> Nodes built from source, or run from the official Docker images, are not affected.

---

### Features

* Separate marker and account permissions storage [#2771](https://github.com/provenance-io/provenance/issues/2771).
* Undelegate, claim rewards for, and sanction the accounts affected by the Keplr/Web3auth incident in the hibiscus upgrade [#2909](https://github.com/provenance-io/provenance/issues/2909).
* Unsanction one account in the hibiscus upgrade [#2909](https://github.com/provenance-io/provenance/issues/2909)
* Rotate the consensus keys listed in a static table in the hibiscus upgrades; evidence against a replaced key is ignored, and a validator squatting on a new key is evicted and jailed for good [PR 2918](https://github.com/provenance-io/provenance/pull/2918).
* Turn the vault module's `gov_only_vault_creation` param on for `pio-mainnet-1` in the hibiscus upgrade [PR 2921](https://github.com/provenance-io/provenance/pull/2921).

### Improvements

* Exclude vault principal marker accounts from the marker fee-grant send bypass and reject fee allowances granted from them [PR 2870](https://github.com/provenance-io/provenance/pull/2870).
* Add the hibiscus upgrades and remove the geranium upgrades [PR 2871](https://github.com/provenance-io/provenance/pull/2871).
* Allow withdraws from cancelled markers [PR 2900](https://github.com/provenance-io/provenance/pull/2900).
* Allow force-transfer from zero-sequence accounts that have a public key [PR 2901](https://github.com/provenance-io/provenance/pull/2901).
* During the next upgrade, delete any feegrants where the granter account doesn't exist, and all self-grants [PR 2902](https://github.com/provenance-io/provenance/pull/2902).
* Allow fee allowances to be revoked from cancelled markers [PR 2902](https://github.com/provenance-io/provenance/pull/2902).
* Delete temporary sanction entries when a gov prop is cancelled [PR 2903](https://github.com/provenance-io/provenance/pull/2903).
* Delete empty sessions when deleting a scope [PR 2904](https://github.com/provenance-io/provenance/pull/2904).
* Improve the performance of the new sanction BeginBlock [PR 2905](https://github.com/provenance-io/provenance/pull/2905).
* Limit attribute ints and floats to 250 characters [PR 2908](https://github.com/provenance-io/provenance/pull/2908).
* Limit lists of orders to 250 order ids in the exchange module [PR 2908](https://github.com/provenance-io/provenance/pull/2908).
* Limit marker and market required attribute lists to 25 entries [PR 2908](https://github.com/provenance-io/provenance/pull/2908).
* Limit scope owners and session parties to 25 entries [PR 2908](https://github.com/provenance-io/provenance/pull/2908).
* Limit scope data access list to 100 entries [PR 2908](https://github.com/provenance-io/provenance/pull/2908).
* Optimize several processes that used nested loops [PR 2908](https://github.com/provenance-io/provenance/pull/2908).
* Remove the SmartContractState query from the stargate whitelist [PR 2908](https://github.com/provenance-io/provenance/pull/2908).
* In the antehandler, limit fees to just the fee denom [PR 2912](https://github.com/provenance-io/provenance/pull/2912).
* Only allow nhash to be sent to the fee collector or distribution module accounts [PR 2912](https://github.com/provenance-io/provenance/pull/2912).
* In x/exchange, when collecting fees, send nhash to the fee collector and other coins to the exchange module account [PR 2912](https://github.com/provenance-io/provenance/pull/2912).

### Bug Fixes

* Add cosmwasm_2_2 feature to wasmd capabilities [#2862](https://github.com/provenance-io/provenance/issues/2862).
* Fix ibchooks v2 receive failures to emit the failure cause as an event and use the ibchooks error code (matching v1) [#2868](https://github.com/provenance-io/provenance/issues/2868).
* Fix lint issues from golangci-lint v2.15.0 [#2890](https://github.com/provenance-io/provenance/issues/2890).
* Better enforcement of the `MaxSupply` marker module param [#2894](https://github.com/provenance-io/provenance/issues/2894).
* Delete feegrants when deleting a marker [PR 2902](https://github.com/provenance-io/provenance/pull/2902).
* Clean up old denom metadata when creating a marker [PR 2902](https://github.com/provenance-io/provenance/pull/2902).
* Prevent a marker from granting a fee allowance to itself or while cancelled or destroyed [PR 2902](https://github.com/provenance-io/provenance/pull/2902).
* Check the rules of other restricted coins when withdrawing them from a marker [#2906](https://github.com/provenance-io/provenance/issues/2906).
* Require signatures when a NAV is being set during WriteScope [PR 2910](https://github.com/provenance-io/provenance/pull/2910).
* Allow marker and market accounts to be created over any account with a sequence of zero [PR 2911](https://github.com/provenance-io/provenance/pull/2911).
* Prevent scopes from being sent to the fee collector [PR 2911](https://github.com/provenance-io/provenance/pull/2911).
* Reject IBC transfers made using a MarkerTransferAuthorization that has an allow list [PR 2914](https://github.com/provenance-io/provenance/pull/2914).
* Prevent a smart contract scope value owner from vouching for other signers when writing or deleting a scope [PR 2915](https://github.com/provenance-io/provenance/pull/2915).

### Api Breaking

* Marker accounts returned from the auth module queries will always have an empty access list [#2771](https://github.com/provenance-io/provenance/issues/2771).
  Use the marker module queries to get access list information.
* The `MarkerAccountI` methods that get or modify the access list have been deprecated and should no longer be used [#2771](https://github.com/provenance-io/provenance/issues/2771).
  Keeper methods should be used instead.
* Remove the trigger module [#2879](https://github.com/provenance-io/provenance/issues/2879).

### Dependencies

* `Golang` bumped to v1.27.3 (from v1.25.8) [#2881](<https://github.com/provenance-io/provenance/issues/2881>).
* `cel.dev/expr` bumped to v0.25.3 (from v0.25.2) [PR 2880](https://github.com/provenance-io/provenance/pull/2880).
* `cosmossdk.io/x/feegrant` bumped to v0.2.0-pio-2 of `github.com/provenance-io/cosmos-sdk/x/feegrant` (from v0.2.0) ([PR 2876](https://github.com/provenance-io/provenance/pull/2876), [PR 2919](https://github.com/provenance-io/provenance/pull/2919)).
* `docker/login-action` bumped to 4.8.0 (from 4.6.0) ([PR 2872](https://github.com/provenance-io/provenance/pull/2872), [PR 2885](https://github.com/provenance-io/provenance/pull/2885)).
* `github.com/CosmWasm/wasmvm/v3` bumped to v3.0.9 (from v3.0.8) [PR 2865](https://github.com/provenance-io/provenance/pull/2865).
* `github.com/GoogleCloudPlatform/opentelemetry-operations-go/detectors/gcp` bumped to v1.35.0 (from v1.34.0) [PR 2880](https://github.com/provenance-io/provenance/pull/2880).
* `github.com/bytedance/sonic/loader` bumped to v0.5.3 (from v0.4.0) [#2881](https://github.com/provenance-io/provenance/issues/2881).
* `github.com/bytedance/sonic` bumped to v1.15.5 (from v1.14.2) [#2881](https://github.com/provenance-io/provenance/issues/2881).
* `github.com/cloudflare/circl` added at v1.6.3 [PR 2919](https://github.com/provenance-io/provenance/pull/2919).
* `github.com/cometbft/cometbft` bumped to v0.38.26 (from v0.38.23) [PR 2919](https://github.com/provenance-io/provenance/pull/2919).
* `github.com/cosmos/cosmos-sdk` bumped to v0.53.9-pio-1 of `github.com/provenance-io/cosmos-sdk` (from v0.53.8-pio-2 of `github.com/provenance-io/cosmos-sdk`) [PR 2919](https://github.com/provenance-io/provenance/pull/2919).
* `github.com/envoyproxy/go-control-plane/envoy` bumped to v1.39.1-0.20260819172001-e6e3fd93e4be (from v1.37.0) [PR 2880](https://github.com/provenance-io/provenance/pull/2880).
* `github.com/go-jose/go-jose/v4` bumped to v4.1.6 (from v4.1.4) [PR 2875](https://github.com/provenance-io/provenance/pull/2875).
* `github.com/provlabs/vault` bumped to v1.3.0 (from v1.2.4) [PR 2920](https://github.com/provenance-io/provenance/pull/2920).
* `github.com/spf13/pflag` bumped to v1.1.0 (from v1.0.10) [PR 2886](https://github.com/provenance-io/provenance/pull/2886).
* `github/codeql-action` bumped to 4.39.5 (from 4.38.1) ([PR 2873](https://github.com/provenance-io/provenance/pull/2873), [PR 2887](https://github.com/provenance-io/provenance/pull/2887), [PR 2907](https://github.com/provenance-io/provenance/pull/2907)).
* `golangci-lint` bumped to v2.15.0 (from v2.4.0) [#2881](<https://github.com/provenance-io/provenance/issues/2881>).
* `golang.org/x/crypto` bumped to v0.58.0 (from v0.55.0) ([PR 2864](https://github.com/provenance-io/provenance/pull/2864), [PR 2893](https://github.com/provenance-io/provenance/pull/2893)).
* `golang.org/x/mod` bumped to v0.42.0 (from v0.38.0) ([PR 2864](https://github.com/provenance-io/provenance/pull/2864), [PR 2893](https://github.com/provenance-io/provenance/pull/2893)).
* `golang.org/x/net` bumped to v0.61.0 (from v0.58.0) ([PR 2864](https://github.com/provenance-io/provenance/pull/2864), [PR 2880](https://github.com/provenance-io/provenance/pull/2880), [PR 2893](https://github.com/provenance-io/provenance/pull/2893)).
* `golang.org/x/sync` bumped to v0.25.0 (from v0.22.0) ([PR 2864](https://github.com/provenance-io/provenance/pull/2864), [PR 2893](https://github.com/provenance-io/provenance/pull/2893)).
* `golang.org/x/sys` bumped to v0.49.0 (from v0.47.0) ([PR 2864](https://github.com/provenance-io/provenance/pull/2864), [PR 2893](https://github.com/provenance-io/provenance/pull/2893)).
* `golang.org/x/term` bumped to v0.47.0 (from v0.45.0) ([PR 2864](https://github.com/provenance-io/provenance/pull/2864), [PR 2893](https://github.com/provenance-io/provenance/pull/2893)).
* `golang.org/x/text` bumped to v0.44.0 (from v0.41.0) ([PR 2864](https://github.com/provenance-io/provenance/pull/2864), [PR 2893](https://github.com/provenance-io/provenance/pull/2893)).
* `golang.org/x/tools` bumped to v0.52.0 (from v0.48.0) ([PR 2864](https://github.com/provenance-io/provenance/pull/2864), [PR 2893](https://github.com/provenance-io/provenance/pull/2893)).
* `google.golang.org/genproto/googleapis/api` bumped to v0.0.0-20260817212433-ac3dfec99bb1 (from v0.0.0-20260706201446-f0a921348800) [PR 2880](https://github.com/provenance-io/provenance/pull/2880).
* `google.golang.org/genproto/googleapis/rpc` bumped to v0.0.0-20260817212433-ac3dfec99bb1 (from v0.0.0-20260706201446-f0a921348800) [PR 2880](https://github.com/provenance-io/provenance/pull/2880).
* `google.golang.org/grpc` bumped to v1.85.0 (from v1.84.0) [PR 2880](https://github.com/provenance-io/provenance/pull/2880).
* `go.opentelemetry.io/contrib/detectors/gcp` bumped to v1.45.0 (from v1.44.0) [PR 2880](https://github.com/provenance-io/provenance/pull/2880).
* `go.opentelemetry.io/otel/log` added at v1.47.0 [PR 2896](https://github.com/provenance-io/provenance/pull/2896).
* `go.opentelemetry.io/otel/metric` bumped to v1.47.0 (from v1.45.0) [PR 2896](https://github.com/provenance-io/provenance/pull/2896).
* `go.opentelemetry.io/otel/sdk/metric` bumped to v1.47.0 (from v1.45.0) [PR 2896](https://github.com/provenance-io/provenance/pull/2896).
* `go.opentelemetry.io/otel/sdk` bumped to v1.47.0 (from v1.45.0) [PR 2896](https://github.com/provenance-io/provenance/pull/2896).
* `go.opentelemetry.io/otel/trace` bumped to v1.47.0 (from v1.45.0) [PR 2896](https://github.com/provenance-io/provenance/pull/2896).
* `go.opentelemetry.io/otel` bumped to v1.47.0 (from v1.45.0) [PR 2896](https://github.com/provenance-io/provenance/pull/2896).
* `peter-evans/create-pull-request` bumped to 8.1.3 (from 8.1.1) ([PR 2889](https://github.com/provenance-io/provenance/pull/2889), [PR 2892](https://github.com/provenance-io/provenance/pull/2892)).

### Full Commit History

* https://github.com/provenance-io/provenance/compare/v1.31.0...v1.32.0-rc1

