# Code review: feat/mainnet-consensus-key-rotations

| # | Severity | Location | Finding | Outcome |
|---|----------|----------|---------|---------|
| 1 | Minor | `app/upgrades_cons_key_rotation.go` mainnet table | Rows carry no validator moniker, so a misassigned row is harder to spot | Skipped — the monikers were removed on purpose at the author's request |
