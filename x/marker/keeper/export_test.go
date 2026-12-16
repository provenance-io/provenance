package keeper

import (
	"cosmossdk.io/core/store"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/provenance-io/provenance/x/marker/types"
)

// This file is available only to unit tests and exposes private things
// so that they can be used in unit tests.

func (k Keeper) GetStore(ctx sdk.Context) store.KVStore {
	return k.storeService.OpenKVStore(ctx)
}

// GetMarkerModuleAddr is a TEST ONLY exposure of the markerModuleAddr value.
func (k Keeper) GetMarkerModuleAddr() sdk.AccAddress {
	return k.markerModuleAddr
}

// GetIbcTransferModuleAddr is a TEST ONLY exposure of the ibcTransferModuleAddr value.
func (k Keeper) GetIbcTransferModuleAddr() sdk.AccAddress {
	return k.ibcTransferModuleAddr
}

// GetFeeCollectorAddr is a TEST ONLY exposure of the feeCollectorAddr value.
func (k Keeper) GetFeeCollectorAddr() sdk.AccAddress {
	return k.feeCollectorAddr
}

// GetDistModuleAddr is a TEST ONLY exposure of the distModuleAddr value.
func (k Keeper) GetDistModuleAddr() sdk.AccAddress {
	return k.distModuleAddr
}

// CanForceTransferFrom is a TEST ONLY exposure of the canForceTransferFrom value.
func (k Keeper) CanForceTransferFrom(ctx sdk.Context, from sdk.AccAddress) bool {
	return k.canForceTransferFrom(ctx, from)
}

// WithBankKeeper is a TEST ONLY func that returns a copy of this marker keeper but with the provided bank keeper instead.
func (k Keeper) WithBankKeeper(bankKeeper types.BankKeeper) Keeper {
	k.bankKeeper = bankKeeper
	return k
}

// WithAuthzKeeper is a TEST ONLY func that returns a copy of this marker keeper but with the provided authz keeper instead.
func (k Keeper) WithAuthzKeeper(authzKeeper types.AuthzKeeper) Keeper {
	k.authzKeeper = authzKeeper
	return k
}

// WithAttrKeeper is a TEST ONLY func that returns a copy of this marker keeper but with the provided attr keeper instead.
func (k Keeper) WithAttrKeeper(attrKeeper types.AttrKeeper) Keeper {
	k.attrKeeper = attrKeeper
	return k
}

// SetNewMarker is a TEST ONLY function that calls NewMarker, then SetMarker.
func (k Keeper) SetNewMarker(ctx sdk.Context, marker types.MarkerAccountI) {
	// When the tests were written, the SetMarker function would panic on error.
	// Rather than update all the tests to account for this, we simply maintain that panic behavior here.
	if err := k.SetMarker(ctx, k.NewMarker(ctx, marker)); err != nil {
		panic(err)
	}
}

// MergeAccess is a TEST ONLY exposure of mergeAccess.
func (k Keeper) MergeAccess(ctx sdk.Context, markerAddr sdk.AccAddress, grant types.AccessGrantI) error {
	return k.mergeAccess(ctx, markerAddr, grant)
}

// ValidateGrantForMarker is a TEST ONLY exposure of validateGrantForMarker.
func ValidateGrantForMarker(m types.MarkerAccountI, grant types.AccessGrantI) error {
	return validateGrantForMarker(m, grant)
}

// ValidateAccessControl is a TEST ONLY exposure of validateAccessControl.
func (k Keeper) ValidateAccessControl(ctx sdk.Context, m types.MarkerAccountI, without ...sdk.AccAddress) error {
	return k.validateAccessControl(ctx, m, without...)
}

// GetBeginBlockMarkerAddrs is a TEST ONLY function that returns all the addresses in the begin block index.
func (k Keeper) GetBeginBlockMarkerAddrs(ctx sdk.Context) []sdk.AccAddress {
	var rv []sdk.AccAddress
	err := k.beginBlockMarkers.Walk(ctx, nil, func(addr sdk.AccAddress) (bool, error) {
		rv = append(rv, addr)
		return false, nil
	})
	if err != nil {
		panic(err)
	}
	return rv
}

// AddBeginBlockEntry is a TEST ONLY function that adds an address to the begin block index.
func (k Keeper) AddBeginBlockEntry(ctx sdk.Context, addr sdk.AccAddress) {
	if err := k.beginBlockMarkers.Set(ctx, addr); err != nil {
		panic(err)
	}
}

// RemoveBeginBlockEntry is a TEST ONLY function that removes an address from the begin block index.
func (k Keeper) RemoveBeginBlockEntry(ctx sdk.Context, addr sdk.AccAddress) {
	if err := k.beginBlockMarkers.Remove(ctx, addr); err != nil {
		panic(err)
	}
}
