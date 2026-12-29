# Registry Concepts

The Registry module assigns roles to addresses associated NFTs.

---
<!-- TOC -->
  - [Overview](#overview)
  - [Types](#types)
    - [RegistryRole](#registryrole)
    - [RegistryKey](#registrykey)
    - [RegistryEntry](#registryentry)
    - [RolesEntry](#rolesentry)


## Overview

A registry is a set of addresses with specific roles; an address can have multiple roles, and a role can have multiple addresses.

A registry can be added to an NFT using the `RegisterNFT` endpoint.
After that, it can be managed using the `GrantRole` and `RevokeRole` endpoints.
To check if an address has a role for an NFT, use the `HasRole` query.

## Types

There are a few message types used throughout this module.

### RegistryRole

The different roles available are defined in the `RegistryRole` enum.

+++ https://github.com/provenance-io/provenance/blob/v1.26.0/proto/provenance/registry/v1/registry.proto#L11-L35

### RegistryKey

A `RegistryKey` contains the information that uniquely identifies an NFT.
A key can refer to either an NFT (from the `x/nft` module) or a metadata scope:

- If the `asset_class_id` is a scope specification address and the `nft_id` is a scope address, the key refers to that
  metadata scope, and the scope's value owner is the owner.
- Otherwise, the key refers to the NFT with exactly that class id and NFT id, and that NFT's owner is the owner.

+++ https://github.com/provenance-io/provenance/blob/v1.26.0/proto/provenance/registry/v1/registry.proto#L37-L52

### RegistryEntry

A registry entry contains all of the role and address associations for a given NFT.

+++ https://github.com/provenance-io/provenance/blob/v1.26.0/proto/provenance/registry/v1/registry.proto#L54-L64

See also: [RegistryKey](#registrykey), [RolesEntry](#rolesentry).

### RolesEntry

A `RolesEntry` associates any number of addresses with a specific role.

+++ https://github.com/provenance-io/provenance/blob/v1.26.0/proto/provenance/registry/v1/registry.proto#L66-L75

See also: [RegistryRole](#registryrole).
