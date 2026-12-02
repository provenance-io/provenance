package keeper

import (
	"fmt"
	"math"
	"slices"

	vaulttypes "github.com/provlabs/vault/types"

	sdkmath "cosmossdk.io/math"
	storetypes "cosmossdk.io/store/types"
	"cosmossdk.io/x/feegrant"
	feegrantkeeper "cosmossdk.io/x/feegrant/keeper"

	"github.com/cosmos/cosmos-sdk/telemetry"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/query"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	ibctypes "github.com/cosmos/ibc-go/v10/modules/apps/transfer/types"
	clienttypes "github.com/cosmos/ibc-go/v10/modules/core/02-client/types"

	"github.com/provenance-io/provenance/x/exchange"
	"github.com/provenance-io/provenance/x/marker/types"
)

// GetMarkerByDenom looks up marker with the given denom. The returned marker's
// AccessControl is always empty — see GetMarkerByDenomWithPerms if you need the
// marker's permissions, or use the dedicated permission methods directly
// (HasAccess, ValidateHasAccess, GetMarkerAccessList, etc).
func (k Keeper) GetMarkerByDenom(ctx sdk.Context, denom string) (types.MarkerAccountI, error) {
	defer telemetry.MeasureSince(telemetry.Now(), types.ModuleName, "get_marker_by_denom")

	addr, err := types.MarkerAddress(denom)
	if err != nil {
		return nil, err
	}
	m, err := k.GetMarker(ctx, addr)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, fmt.Errorf("marker %s not found for address: %s", denom, addr)
	}
	return m, nil
}

// AddMarkerAccount persists marker to the account keeper store.
func (k Keeper) AddMarkerAccount(ctx sdk.Context, marker types.MarkerAccountI) error {
	defer telemetry.MeasureSince(telemetry.Now(), types.ModuleName, "add_marker_account")

	if err := marker.ValidateWithAccessControl(); err != nil {
		return err
	}
	markerAddress := types.MustGetMarkerAddress(marker.GetDenom())

	if !marker.GetAddress().Equals(markerAddress) {
		return fmt.Errorf("marker address does not match expected %s for denom %s", markerAddress, marker.GetDenom())
	}

	// Should not exist yet (or if exists must not be a marker and must have a zero sequence number)
	mac := k.authKeeper.GetAccount(ctx, markerAddress)
	if mac != nil {
		_, ok := mac.(types.MarkerAccountI)
		if ok {
			return fmt.Errorf("marker address already exists for %s", markerAddress)
		} else if mac.GetSequence() > 0 {
			// account exists, is not a marker, and has been signed for
			return fmt.Errorf("account at %s is not a marker account", markerAddress.String())
		}
		// Any other type of account gets overwritten with the marker account.
	}

	// set base account number
	marker = k.NewMarker(ctx, marker)

	if err := marker.ValidateWithAccessControl(); err != nil {
		return err
	}

	// Get rid of any denom metadata that might exist from a previous incarnation of this marker.
	// We do this here (instead of when canceling or deleting a marker) so that the old one
	// sticks around, in case we need the info from it.
	if err := k.bankKeeper.DeleteDenomMetaData(ctx, marker.GetDenom()); err != nil {
		return err
	}

	if err := k.SetMarker(ctx, marker); err != nil {
		return err
	}

	markerAddEvent := types.NewEventMarkerAdd(
		marker.GetSupply().Denom,
		marker.GetAddress().String(),
		marker.GetSupply().Amount.String(),
		marker.GetStatus().String(),
		marker.GetManager().String(),
		marker.GetMarkerType().String(),
	)

	return ctx.EventManager().EmitTypedEvent(markerAddEvent)
}

// AddAccess adds the provided AccessGrant to the marker of the caller is allowed to make changes
func (k Keeper) AddAccess(
	ctx sdk.Context, caller sdk.AccAddress, denom string, grant types.AccessGrantI,
) error {
	defer telemetry.MeasureSince(telemetry.Now(), types.ModuleName, "add_access")

	// (if marker does not exist then fail)
	m, err := k.GetMarkerByDenom(ctx, denom)
	if err != nil {
		return fmt.Errorf("marker not found for %s: %w", denom, err)
	}
	switch m.GetStatus() {
	// marker is fixed/active, assert permission to make changes by checking for Grant Permission
	case types.StatusFinalized, types.StatusActive:
		if (!caller.Equals(m.GetManager()) || m.GetStatus() != types.StatusFinalized) &&
			!k.HasAccess(ctx, m.GetAddress(), caller, types.Access_Admin) {
			return fmt.Errorf("%s is not authorized to make access list changes against finalized/active %s marker",
				caller, m.GetDenom())
		}
		fallthrough
	case types.StatusProposed:
		mgr := m.GetManager()
		// Check to see if fromAddr is the creator (and status is proposed against fallthrough case)
		if !mgr.Equals(caller) && m.GetStatus() == types.StatusProposed {
			return fmt.Errorf("updates to pending marker %s can only be made by %s", m.GetDenom(), mgr)
		}
		if err = k.mergeAccess(ctx, m.GetAddress(), grant); err != nil {
			return fmt.Errorf("access grant failed: %w", err)
		}
		if err = validateGrantForMarker(m, grant); err != nil {
			return err
		}
		if err = k.SetAccess(ctx, m.GetAddress(), grant.GetAddress(), grant.GetAccessList()); err != nil {
			return err
		}
	// Undefined, Cancelled, Destroyed -- no modifications are supported in these states
	default:
		return fmt.Errorf("marker in %s state can not be modified", m.GetStatus())
	}

	markerAddAccessEvent := types.NewEventMarkerAddAccess(grant, denom, caller.String())

	return ctx.EventManager().EmitTypedEvent(markerAddAccessEvent)
}

// RemoveAccess delete the AccessGrant for the specified user from the marker if the caller is allowed to make changes
func (k Keeper) RemoveAccess(ctx sdk.Context, caller sdk.AccAddress, denom string, remove sdk.AccAddress) error {
	defer telemetry.MeasureSince(telemetry.Now(), types.ModuleName, "remove_access")

	// (if marker does not exist then fail)
	m, err := k.GetMarkerByDenom(ctx, denom)
	if err != nil {
		return fmt.Errorf("marker not found for %s: %w", denom, err)
	}
	switch m.GetStatus() {
	// marker is fixed/active, assert permission to make changes by checking for Grant Permission
	case types.StatusFinalized, types.StatusActive:
		if (!caller.Equals(m.GetManager()) || m.GetStatus() != types.StatusFinalized) &&
			!k.HasAccess(ctx, m.GetAddress(), caller, types.Access_Admin) {
			return fmt.Errorf("%s is not authorized to make access list changes against finalized/active %s marker",
				caller, m.GetDenom())
		}
		fallthrough
	case types.StatusProposed:
		mgr := m.GetManager()
		// Check to see if fromAddr is the creator (and status is proposed against fallthrough case)
		if !mgr.Equals(caller) && m.GetStatus() == types.StatusProposed {
			return fmt.Errorf("updates to pending marker %s can only be made by %s", m.GetDenom(), mgr.String())
		}
		if err = k.validateAccessControl(ctx, m, remove); err != nil {
			return err
		}
		if err := k.RevokeAccessEntry(ctx, m.GetAddress(), remove); err != nil {
			return err
		}
	// Undefined, Cancelled, Destroyed -- no modifications are supported in these states
	default:
		return fmt.Errorf("marker in %s state can not be modified", m.GetStatus())
	}

	markerDeleteAccessEvent := types.NewEventMarkerDeleteAccess(remove.String(), denom, caller.String())

	return ctx.EventManager().EmitTypedEvent(markerDeleteAccessEvent)
}

// WithdrawCoins removes the specified coins from the MarkerAccount (both marker denominated coins and coins as assets
// are supported here). If recipient is empty, the coins are moved to the caller's account.
func (k Keeper) WithdrawCoins(
	ctx sdk.Context, caller sdk.AccAddress, recipient sdk.AccAddress, denom string, coins sdk.Coins,
) error {
	defer telemetry.MeasureSince(telemetry.Now(), types.ModuleName, "withdraw_coins")

	// (if marker does not exist then fail)
	m, err := k.GetMarkerByDenom(ctx, denom)
	if err != nil {
		return fmt.Errorf("marker not found for %s: %w", denom, err)
	}
	if err = k.ValidateHasAccess(ctx, m.GetAddress(), caller, types.Access_Withdraw); err != nil {
		return err
	}

	// If going to a restricted marker, the admin must have deposit access on that marker too.
	if err = k.validateSendToMarker(ctx, recipient, caller); err != nil {
		return err
	}

	// Check to see if marker is active. The coins created by a marker can only be withdrawn when it is active.
	// Any other coins that may be present (collateralized assets?) can be withdrawn with any status.
	if m.GetStatus() != types.StatusActive {
		markerAmt := coins.AmountOf(denom)
		if !markerAmt.IsZero() {
			return fmt.Errorf("cannot withdraw marker created coins from a marker that is not in Active status")
		}
	}

	if recipient.Empty() {
		recipient = caller
	}

	if k.bankKeeper.BlockedAddr(recipient) {
		return fmt.Errorf("%s is not allowed to receive funds", recipient)
	}
	// The send below skips the send restrictions, so coins of other markers held in this marker's account
	// are checked here against their own marker's rules, with the caller as the transfer agent.
	toMarker, _ := k.GetMarker(ctx, recipient)
	for _, coin := range coins {
		if coin.Denom == m.GetDenom() {
			continue
		}
		if err = k.validateSendDenom(ctx, m.GetAddress(), recipient, []sdk.AccAddress{caller}, coin.Denom, toMarker); err != nil {
			return fmt.Errorf("cannot withdraw %s from %s marker: %w", coin.Denom, m.GetDenom(), err)
		}
	}
	if err := k.bankKeeper.SendCoins(types.WithBypass(ctx), m.GetAddress(), recipient, coins); err != nil {
		return err
	}

	markerWithdrawEvent := types.NewEventMarkerWithdraw(coins.String(), denom, caller.String(), recipient.String())

	return ctx.EventManager().EmitTypedEvent(markerWithdrawEvent)
}

// MintCoin increases the Supply of a coin by interacting with the supply keeper for the adjustment,
// updating the marker's record of expected total supply, and transferring the created coin to the MarkerAccount
// for holding pending further action.
func (k Keeper) MintCoin(ctx sdk.Context, caller sdk.AccAddress, coin sdk.Coin) error {
	defer telemetry.MeasureSince(telemetry.Now(), types.ModuleName, "mint_coin")

	// (if marker does not exist then fail)
	m, err := k.GetMarkerByDenom(ctx, coin.Denom)
	if err != nil {
		return fmt.Errorf("marker not found for %s: %w", coin.Denom, err)
	}
	if err = k.ValidateHasAccess(ctx, m.GetAddress(), caller, types.Access_Mint); err != nil {
		return err
	}

	switch {
	// For proposed, finalized accounts we allow adjusting the total_supply of the marker but we do not
	// mint actual coin.
	case m.GetStatus() == types.StatusProposed || m.GetStatus() == types.StatusFinalized:
		total := m.GetSupply().Add(coin)
		if err = k.validateSupplyWithinMax(ctx, total.Amount); err != nil {
			return err
		}
		if err = m.SetSupply(total); err != nil {
			return err
		}
		if err = m.Validate(); err != nil {
			return err
		}
		if err := k.SetMarker(ctx, m); err != nil {
			return err
		}
	case m.GetStatus() != types.StatusActive:
		return fmt.Errorf("cannot mint coin for a marker that is not in Active status")
	default:
		// Increase the tracked supply value for the marker.
		err = k.IncreaseSupply(ctx, m, coin)
		if err != nil {
			return err
		}
	}

	markerMintEvent := types.NewEventMarkerMint(coin.Amount.String(), coin.Denom, caller.String())

	return ctx.EventManager().EmitTypedEvent(markerMintEvent)
}

// BurnCoin removes supply from the marker by burning coins held within the marker acccount.
func (k Keeper) BurnCoin(ctx sdk.Context, caller sdk.AccAddress, coin sdk.Coin) error {
	defer telemetry.MeasureSince(telemetry.Now(), types.ModuleName, "burn_coin")

	// (if marker does not exist then fail)
	m, err := k.GetMarkerByDenom(ctx, coin.Denom)
	if err != nil {
		return fmt.Errorf("marker not found for %s: %w", coin.Denom, err)
	}
	if err = k.ValidateHasAccess(ctx, m.GetAddress(), caller, types.Access_Burn); err != nil {
		return err
	}

	switch {
	// For proposed, finalized accounts we allow adjusting the total_supply of the marker but we do not
	// burn actual coin.
	case m.GetStatus() == types.StatusProposed || m.GetStatus() == types.StatusFinalized:
		total := m.GetSupply().Sub(coin)
		if err = m.SetSupply(total); err != nil {
			return err
		}
		if err = m.Validate(); err != nil {
			return err
		}
		if err = k.validateAccessControl(ctx, m); err != nil {
			return err
		}
		if err := k.SetMarker(ctx, m); err != nil {
			return err
		}
	case m.GetStatus() != types.StatusActive:
		return fmt.Errorf("cannot burn coin for a marker that is not in Active status")
	default:
		err = k.DecreaseSupply(ctx, m, coin)
		if err != nil {
			return err
		}
	}

	markerBurnEvent := types.NewEventMarkerBurn(coin.Amount.String(), coin.Denom, caller.String())

	return ctx.EventManager().EmitTypedEvent(markerBurnEvent)
}

// Returns the current supply in network according to the bank module for the given marker
func (k Keeper) CurrentCirculation(ctx sdk.Context, marker types.MarkerAccountI) sdkmath.Int {
	return k.bankKeeper.GetSupply(ctx, marker.GetDenom()).Amount
}

// Retures the current escrow balance for the marker base account
func (k Keeper) CurrentEscrow(ctx sdk.Context, marker types.MarkerAccountI) sdk.Coins {
	return k.bankKeeper.GetAllBalances(ctx, marker.GetAddress())
}

// AdjustCirculation will mint/burn coin if required to ensure desired supply matches amount in circulation
func (k Keeper) AdjustCirculation(ctx sdk.Context, marker types.MarkerAccountI, desiredSupply sdk.Coin) error {
	defer telemetry.MeasureSince(telemetry.Now(), types.ModuleName, "adjust_circulation")

	currentSupply := k.bankKeeper.GetSupply(ctx, marker.GetDenom()).Amount
	if desiredSupply.Denom != marker.GetDenom() {
		return fmt.Errorf("invalid denom for desired supply")
	}
	ctx = types.WithBypass(ctx)
	if desiredSupply.Amount.GT(currentSupply) { // not enough coin in circulation, mint more.
		offset := sdk.NewCoin(marker.GetDenom(), desiredSupply.Amount.Sub(currentSupply))
		ctx.Logger().Info(
			fmt.Sprintf("Adjusting %s circulation: increasing supply by %s",
				marker.GetDenom(), offset))
		if err := k.bankKeeper.MintCoins(ctx, types.CoinPoolName, sdk.NewCoins(offset)); err != nil {
			return err
		}
		if err := k.bankKeeper.SendCoinsFromModuleToAccount(
			ctx, types.CoinPoolName, marker.GetAddress(), sdk.NewCoins(offset),
		); err != nil {
			return err
		}
	} else if desiredSupply.Amount.LT(currentSupply) { // too much coin in circulation, attempt to burn from marker account.
		offset := sdk.NewCoin(marker.GetDenom(), currentSupply.Sub(desiredSupply.Amount))
		ctx.Logger().Info(
			fmt.Sprintf("Adjusting %s circulation: decreasing supply by %s",
				marker.GetDenom(), offset))
		if err := k.bankKeeper.SendCoinsFromAccountToModule(
			ctx, marker.GetAddress(), types.CoinPoolName, sdk.NewCoins(offset),
		); err != nil {
			return fmt.Errorf("could not send coin %v from marker account to module account: %w", offset, err)
		}
		// Perform controlled burn
		if err := k.bankKeeper.BurnCoins(ctx, types.CoinPoolName, sdk.NewCoins(offset)); err != nil {
			return fmt.Errorf("could not burn coin %v %w", offset, err)
		}
	}
	return nil
}

// IncreaseSupply will mint coins to the marker module coin pool account, then send these to the marker account
func (k Keeper) IncreaseSupply(ctx sdk.Context, marker types.MarkerAccountI, coin sdk.Coin) error {
	defer telemetry.MeasureSince(telemetry.Now(), types.ModuleName, "increase_supply")

	inCirculation := sdk.NewCoin(marker.GetDenom(), k.bankKeeper.GetSupply(ctx, marker.GetDenom()).Amount)
	total := inCirculation.Add(coin)
	if err := k.validateSupplyWithinMax(ctx, total.Amount); err != nil {
		return err
	}

	// If the marker has a fixed supply then adjust the supply to match the new total
	if marker.HasFixedSupply() {
		if err := marker.SetSupply(total); err != nil {
			return err
		}
		if err := marker.Validate(); err != nil {
			return err
		}
		if err := k.SetMarker(ctx, marker); err != nil {
			return err
		}
	}

	return k.AdjustCirculation(ctx, marker, total)
}

// DecreaseSupply will move a given amount of coin from the marker to the markermodule coin pool account then burn it.
func (k Keeper) DecreaseSupply(ctx sdk.Context, marker types.MarkerAccountI, coin sdk.Coin) error {
	defer telemetry.MeasureSince(telemetry.Now(), types.ModuleName, "decrease_supply")

	inCirculation := sdk.NewCoin(marker.GetDenom(), k.bankKeeper.GetSupply(ctx, marker.GetDenom()).Amount)

	// Ensure the request will not send the total supply below zero
	if inCirculation.IsLT(coin) {
		return fmt.Errorf("cannot reduce marker total supply below zero %s, %v", coin.Denom, coin.Amount)
	}
	// ensure the current marker account is holding enough coin to cover burn request
	escrow := k.bankKeeper.GetBalance(ctx, marker.GetAddress(), marker.GetDenom())
	if !escrow.Amount.GTE(coin.Amount) {
		return fmt.Errorf("marker account contains insufficient funds to burn %s, %v", coin.Denom, coin.Amount)
	}
	// Update the supply (abort if this can not be done)
	inCirculation = inCirculation.Sub(coin)
	if marker.HasFixedSupply() {
		if err := marker.SetSupply(inCirculation); err != nil {
			return err
		}
		if err := marker.Validate(); err != nil {
			return err
		}
		// Finalize supply update in marker record
		if err := k.SetMarker(ctx, marker); err != nil {
			return err
		}
	}

	// Adjust circulation to match configured supply.
	if err := k.AdjustCirculation(ctx, marker, inCirculation); err != nil {
		panic(err)
	}

	return nil
}

// FinalizeMarker sets the state of the marker to finalized, mints the associated supply, assigns the minted coin to
// the marker accounts, and if successful emits an EventMarkerFinalize event to transition the state to active
func (k Keeper) FinalizeMarker(ctx sdk.Context, caller sdk.Address, denom string) error {
	defer telemetry.MeasureSince(telemetry.Now(), types.ModuleName, "finalize")

	// (if marker does not exist then fail)
	m, err := k.GetMarkerByDenom(ctx, denom)
	if err != nil {
		return fmt.Errorf("marker not found for %s: %w", denom, err)
	}
	// Only the manger can finalize a marker
	if !m.GetManager().Equals(caller) {
		return fmt.Errorf("%s does not have permission to finalize %s markeraccount", caller, m.GetDenom())
	}

	// status must currently be set to proposed
	if m.GetStatus() != types.StatusProposed {
		return fmt.Errorf("can only finalize markeraccounts in the Proposed status")
	}
	// Amount to mint is typically the defined supply however...
	supplyRequest := m.GetSupply()

	// Any pre-existing coin amounts for our denom need to be removed from our amount to mint
	preexistingCoin := sdk.NewCoin(m.GetDenom(), k.bankKeeper.GetSupply(ctx, m.GetDenom()).Amount)

	// If the requested total is less than the existing total, the supply invariant would halt the chain if activated
	if supplyRequest.IsLT(preexistingCoin) {
		return fmt.Errorf("marker supply %v has been defined as less than pre-existing"+
			" supply %v, can not finalize marker", supplyRequest, preexistingCoin)
	}

	var navs []types.NetAssetValue
	err = k.IterateNetAssetValues(ctx, m.GetAddress(), func(nav types.NetAssetValue) (stop bool) {
		navs = append(navs, nav)
		return false
	})
	if err != nil {
		return err
	}

	// transition to finalized state ... then to active once mint is complete
	if err = m.SetStatus(types.StatusFinalized); err != nil {
		return fmt.Errorf("could not transition marker account state to finalized: %w", err)
	}
	if err := m.Validate(); err != nil {
		return err
	}
	if err := k.validateAccessControl(ctx, m); err != nil {
		return err
	}
	if err := k.SetMarker(ctx, m); err != nil {
		return err
	}

	// record status as finalized.
	markerFinalizeEvent := types.NewEventMarkerFinalize(denom, caller.String())

	return ctx.EventManager().EmitTypedEvent(markerFinalizeEvent)
}

// ActivateMarker transitions a marker into the active status, enforcing permissions, supply constraints, and minting
// any supply as required.
func (k Keeper) ActivateMarker(ctx sdk.Context, caller sdk.Address, denom string) error {
	defer telemetry.MeasureSince(telemetry.Now(), types.ModuleName, "activate")

	m, err := k.GetMarkerByDenom(ctx, denom)
	if err != nil {
		return fmt.Errorf("marker not found for %s: %w", denom, err)
	}
	// Only the manger can activate a marker
	if !m.GetManager().Equals(caller) {
		return fmt.Errorf("%s does not have permission to activate %s markeraccount", caller, m.GetDenom())
	}

	// must be in finalized state ... mint required supply amounts.
	if m.GetStatus() != types.StatusFinalized {
		return fmt.Errorf("can only activate markeraccounts in the Finalized status")
	}

	// Amount to mint is typically the defined supply however...
	supplyRequest := m.GetSupply()
	if err = k.validateSupplyWithinMax(ctx, supplyRequest.Amount); err != nil {
		return err
	}

	// Any pre-existing coin amounts for our denom need to be removed from our amount to mint
	preexistingCoin := sdk.NewCoin(m.GetDenom(), k.bankKeeper.GetSupply(ctx, m.GetDenom()).Amount)

	// If the requested total is less than the existing total, the supply invariant would halt the chain if activated
	if supplyRequest.IsLT(preexistingCoin) {
		return fmt.Errorf("marker supply %v has been defined as less than pre-existing"+
			" supply %v, can not finalize marker", supplyRequest, preexistingCoin)
	}

	// Ensure the supply amount requested is minted and placed in the marker's account
	if err = k.AdjustCirculation(ctx, m, supplyRequest); err != nil {
		return err
	}

	// With the coin supply minted and assigned to the marker we can transition to the Active state.
	// this will enable the Invariant supply enforcement constraint.
	if err = m.SetStatus(types.StatusActive); err != nil {
		return fmt.Errorf("could not set marker status to active: %w", err)
	}
	if err := m.Validate(); err != nil {
		return err
	}
	// record status as active
	if err := k.SetMarker(ctx, m); err != nil {
		return err
	}

	markerActivateEvent := types.NewEventMarkerActivate(denom, caller.String())

	return ctx.EventManager().EmitTypedEvent(markerActivateEvent)
}

// CancelMarker prepares transition to deleted state.
func (k Keeper) CancelMarker(ctx sdk.Context, caller sdk.AccAddress, denom string) error {
	defer telemetry.MeasureSince(telemetry.Now(), types.ModuleName, "cancel")

	m, err := k.GetMarkerByDenom(ctx, denom)
	if err != nil {
		return fmt.Errorf("marker not found for %s: %w", denom, err)
	}

	switch m.GetStatus() {
	case types.StatusFinalized, types.StatusActive:
		// for active or finalized markers the caller must be assigned permission to perform this action.
		if err = k.ValidateHasAccess(ctx, m.GetAddress(), caller, types.Access_Delete); err != nil {
			return err
		}
		// for finalized/active we need to ensure the full coin supply has been recalled as it will all be burned.
		totalSupply := k.bankKeeper.GetSupply(ctx, m.GetDenom()).Amount
		escrow := k.bankKeeper.GetBalance(ctx, m.GetAddress(), m.GetDenom())
		inCirculation := totalSupply.Sub(escrow.Amount)
		if inCirculation.GT(sdkmath.ZeroInt()) {
			// changing to %v
			return fmt.Errorf("cannot cancel marker with %v minted coin in circulation out of %v total."+
				" ensure marker account holds the entire supply of %s", inCirculation, totalSupply, denom)
		}
	case types.StatusProposed:
		// for a proposed marker either the manager or someone assigned `delete` can perform this action.
		if !k.HasAccess(ctx, m.GetAddress(), caller, types.Access_Delete) && !m.GetManager().Equals(caller) {
			return fmt.Errorf("%s does not have %s access on %s marker and is not the manager",
				caller, types.Access_Delete, m.GetDenom())
		}
	case types.StatusCancelled:
		return nil // nothing to be done here.
	default:
		return fmt.Errorf("marker must be proposed, finalized, or active status to be cancelled")
	}
	if err = m.SetStatus(types.StatusCancelled); err != nil {
		return fmt.Errorf("could not update marker status: %w", err)
	}
	if err := m.Validate(); err != nil {
		return err
	}
	if err := k.SetMarker(ctx, m); err != nil {
		return err
	}

	markerCancelEvent := types.NewEventMarkerCancel(denom, caller.String())

	return ctx.EventManager().EmitTypedEvent(markerCancelEvent)
}

// DeleteMarker burns the entire coin supply, ensure no assets are pooled, and marks the current instance of the
// marker as destroyed.
func (k Keeper) DeleteMarker(ctx sdk.Context, caller sdk.AccAddress, denom string) error {
	defer telemetry.MeasureSince(telemetry.Now(), types.ModuleName, "delete")

	m, err := k.GetMarkerByDenom(ctx, denom)
	if err != nil {
		return fmt.Errorf("marker not found for %s: %w", denom, err)
	}

	// either the manager [set if a proposed marker was cancelled] or someone assigned `delete` can perform this action
	if !k.HasAccess(ctx, m.GetAddress(), caller, types.Access_Delete) && !m.GetManager().Equals(caller) {
		return fmt.Errorf("%s does not have %s access on %s marker and is not the manager",
			caller, types.Access_Delete, m.GetDenom())
	}

	// status must currently be set to cancelled
	if m.GetStatus() != types.StatusCancelled {
		return fmt.Errorf("can only delete marker accounts in the Cancelled status")
	}

	// require full supply of coin for marker to be contained within the marker account (no outstanding delegations)
	mAddr := m.GetAddress()
	totalSupply := k.bankKeeper.GetSupply(ctx, denom).Amount
	escrow := k.bankKeeper.GetAllBalances(ctx, mAddr)
	inCirculation := totalSupply.Sub(escrow.AmountOf(denom))
	if inCirculation.GT(sdkmath.ZeroInt()) {
		// use %v since %d doesn't apply to Int (wraps big.Int)
		return fmt.Errorf("cannot delete marker with %v minted coin in circulation out of %v total."+
			" ensure marker account holds the entire supply of %s", inCirculation, totalSupply, denom)
	}

	err = k.DecreaseSupply(ctx, m, sdk.NewCoin(denom, totalSupply))
	if err != nil {
		return fmt.Errorf("could not decrease marker supply %s: %w", denom, err)
	}

	escrow = k.bankKeeper.GetAllBalances(ctx, mAddr)
	if !escrow.IsZero() {
		return fmt.Errorf("can not destroy marker due to balances in escrow: %s", escrow)
	}

	// Delete all the feegrants and authz grants issued by the marker.
	if err = k.removeFeeGrantsFromMarker(ctx, mAddr); err != nil {
		return fmt.Errorf("failed to remove fee grants issued by marker %s: %w", mAddr, err)
	}

	// get the updated state of the marker after supply burn...
	m, err = k.GetMarkerByDenom(ctx, denom)
	if err != nil {
		return fmt.Errorf("marker not found for %s: %w", denom, err)
	}
	if err = m.SetStatus(types.StatusDestroyed); err != nil {
		return fmt.Errorf("could not update marker status: %w", err)
	}
	if err := m.Validate(); err != nil {
		return err
	}
	if err := k.SetMarker(ctx, m); err != nil {
		return err
	}

	markerDeleteEvent := types.NewEventMarkerDelete(denom, caller.String())

	return ctx.EventManager().EmitTypedEvent(markerDeleteEvent)
}

// removeFeeGrantsFromMarker revokes all fee allowances that were granted by the given marker address.
func (k Keeper) removeFeeGrantsFromMarker(ctx sdk.Context, markerAddr sdk.AccAddress) error {
	granter := markerAddr.String()

	// The feegrant store is keyed by grantee first, so looking up allowances by granter scans every allowance.
	// We use an infinite gas meter for just the lookup so that cost doesn't depend on how many allowances exist
	// on chain. Gas is still charged for each revocation below. If a marker has too many allowances to revoke in
	// one Tx, they can be revoked using RevokeGrantAllowance before deleting the marker.
	// Don't use a limit of math.MaxUint64 here. The pagination adds 1 to it (overflowing to 0) which can cause
	// it to stop early. So we use math.MaxUint64-1 to get them all at once, but still follow the next key, just in case.
	lookupCtx := ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
	var grants []*feegrant.Grant
	var nextKey []byte
	for {
		resp, err := k.feegrantKeeper.AllowancesByGranter(lookupCtx, &feegrant.QueryAllowancesByGranterRequest{
			Granter:    granter,
			Pagination: &query.PageRequest{Key: nextKey, Limit: math.MaxUint64 - 1},
		})
		if err != nil {
			return fmt.Errorf("could not look up fee allowances: %w", err)
		}
		grants = append(grants, resp.Allowances...)
		if resp.Pagination == nil || len(resp.Pagination.NextKey) == 0 {
			break
		}
		nextKey = resp.Pagination.NextKey
	}

	if len(grants) == 0 {
		return nil
	}

	server := feegrantkeeper.NewMsgServerImpl(k.feegrantKeeper)
	for _, grant := range grants {
		msg := &feegrant.MsgRevokeAllowance{Granter: granter, Grantee: grant.Grantee}
		if _, err := server.RevokeAllowance(ctx, msg); err != nil {
			return fmt.Errorf("could not revoke fee allowance to %s: %w", grant.Grantee, err)
		}
	}

	return nil
}

// TransferCoin transfers restricted coins between to accounts when the administrator account holds the transfer
// access right and the marker type is restricted_coin
func (k Keeper) TransferCoin(ctx sdk.Context, from, to, admin sdk.AccAddress, amount sdk.Coin) error {
	defer telemetry.MeasureSince(telemetry.Now(), types.ModuleName, "transfer_coin")

	m, err := k.GetMarkerByDenom(ctx, amount.Denom)
	if err != nil {
		return fmt.Errorf("marker not found for %s: %w", amount.Denom, err)
	}

	if m.GetStatus() != types.StatusActive {
		return fmt.Errorf("marker status (%s) is not active, funds cannot be moved", m.GetStatus())
	}

	if m.GetMarkerType() != types.MarkerType_RestrictedCoin {
		return fmt.Errorf("marker type is not restricted_coin, brokered transfer not supported")
	}

	adminCanForceTransfer := k.HasAccess(ctx, m.GetAddress(), admin, types.Access_ForceTransfer)
	if !adminCanForceTransfer {
		if err := k.ValidateHasAccess(ctx, m.GetAddress(), admin, types.Access_Transfer); err != nil {
			return err
		}
	}

	// If going to a restricted marker, the admin must have deposit access on that marker too.
	if err = k.validateSendToMarker(ctx, to, admin); err != nil {
		return err
	}

	if !admin.Equals(from) {
		switch {
		case !m.AllowsForcedTransfer() || !adminCanForceTransfer:
			// Either force transfers of this denom aren't allowed, or the admin does not have
			// permission to do forced transfers. Only allow this if there's an authz grant.
			// We assume that a marker account cannot issue an authz grant.
			// That means we don't need to check for withdraw access on any from marker account here.
			// If the from is a marker account this authz check will fail and return an error.
			err = k.authzHandler(ctx, admin, from, to, amount, false)
			if err != nil {
				return err
			}
		case !k.canForceTransferFrom(ctx, from):
			return fmt.Errorf("funds are not allowed to be removed from %s", from)
		}
	}

	if k.bankKeeper.BlockedAddr(to) {
		return fmt.Errorf("%s is not allowed to receive funds", to)
	}

	// set context to having access to bypass attribute restriction test
	// send the coins between accounts (does not check send_enabled on coin denom)
	if err = k.bankKeeper.SendCoins(types.WithBypass(ctx), from, to, sdk.NewCoins(amount)); err != nil {
		return err
	}

	markerTransferEvent := types.NewEventMarkerTransfer(
		amount.Amount.String(),
		amount.Denom,
		admin.String(),
		to.String(),
		from.String(),
	)

	return ctx.EventManager().EmitTypedEvent(markerTransferEvent)
}

// canForceTransferFrom returns true if funds can be forcefully transferred out of the provided address.
func (k Keeper) canForceTransferFrom(ctx sdk.Context, from sdk.AccAddress) bool {
	// If the account is a group address, then allow the force transfer.
	if k.groupChecker != nil && k.groupChecker.IsGroupAddress(ctx, from) {
		return true
	}

	// If acc is nil, there's no funds in it, so the transfer will fail anyway.
	// In that case, return true here so it can fail later with a more accurate message.
	acc := k.authKeeper.GetAccount(ctx, from)
	if acc == nil {
		return true
	}

	// We can't allow forced transfers from module accounts and smart contract accounts.
	// Doing so can result in a chain halt. Unfortunately, specifically checking if an
	// account is a smart contract account is expensive. Instead, we only allow the forced
	// transfers from accounts that have signed at least one Tx and therefore have a non-zero
	// sequence. This also prevents other force transfers that wouldn't cause problems, though.
	// For example, some funds got erroneously sent to a new account that no one has a key for.
	// If the forced transfer is absolutely required, use a governance proposal with a MsgSend.
	if acc.GetSequence() != 0 || acc.GetPubKey() != nil {
		return true
	}

	// Allow force transfers out of marker accounts, unless the marker is a vault's principal account.
	if marker, isMarker := acc.(types.MarkerAccountI); isMarker {
		return !k.isVaultPrincipalMarker(ctx, marker)
	}

	// Allow force transfers out of market accounts too.
	if _, isMarket := acc.(*exchange.MarketAccount); isMarket {
		return true
	}

	return false
}

// isVaultPrincipalMarker reports whether the marker is a vault's principal account.
// A vault's principal marker uses the vault's share denom, and the vault's address is derived from that denom.
func (k Keeper) isVaultPrincipalMarker(ctx sdk.Context, marker types.MarkerAccountI) bool {
	vaultAcc := k.authKeeper.GetAccount(ctx, vaulttypes.GetVaultAddress(marker.GetDenom()))
	if vaultAcc == nil {
		return false
	}
	_, isVault := vaultAcc.(vaulttypes.VaultAccountI)
	return isVault
}

// IbcTransferCoin transfers restricted coins between two chains when the administrator account holds the transfer
// access right and the marker type is restricted_coin
func (k Keeper) IbcTransferCoin(
	ctx sdk.Context,
	sourcePort, sourceChannel string,
	token sdk.Coin,
	sender, admin sdk.AccAddress,
	receiver string,
	timeoutHeight clienttypes.Height,
	timeoutTimestamp uint64,
	memo string,
) error {
	m, err := k.GetMarkerByDenom(ctx, token.Denom)
	if err != nil {
		return fmt.Errorf("marker not found for %s: %w", token.Denom, err)
	}
	if m.GetMarkerType() != types.MarkerType_RestrictedCoin {
		return fmt.Errorf("marker type is not restricted_coin, brokered transfer not supported")
	}
	if err = k.ValidateHasAccess(ctx, m.GetAddress(), admin, types.Access_Transfer); err != nil {
		return err
	}
	to, err := sdk.AccAddressFromBech32(receiver)
	if err != nil {
		return err
	}
	if !admin.Equals(sender) {
		err = k.authzHandler(ctx, admin, sender, to, token, true)
		if err != nil {
			return err
		}
	}

	// checking if escrow account has transfer auth, if not add it
	escrowAccount := ibctypes.GetEscrowAddress(sourcePort, sourceChannel)
	escrowPerms := k.GetAccess(ctx, m.GetAddress(), escrowAccount)
	if !slices.Contains(escrowPerms, types.Access_Transfer) {
		// Add transfer to whatever the escrow account already has (don't overwrite it).
		err = k.SetAccess(ctx, m.GetAddress(), escrowAccount, append(escrowPerms, types.Access_Transfer))
		if err != nil {
			return err
		}
	}

	msg := ibctypes.NewMsgTransfer(
		sourcePort, sourceChannel, token, sender.String(), receiver, timeoutHeight, timeoutTimestamp, memo,
	)
	if validationErr := msg.ValidateBasic(); validationErr != nil {
		return validationErr
	}
	_, err = k.ibcTransferServer.Transfer(types.WithBypass(ctx), msg)
	if err != nil {
		return err
	}

	markerIbcTransferEvent := types.NewEventMarkerIbcTransfer(
		token.Amount.String(),
		token.Denom,
		admin.String(),
		sender.String(),
	)

	return ctx.EventManager().EmitTypedEvent(markerIbcTransferEvent)
}

// authzHandler checks (and updates) the MarkerTransferAuthorization that from has granted to admin.
// If isIBC is true, a grant with an allow list is rejected because the counterparty chain (and any memo-based
// middleware there, e.g. packet forwarding) ultimately decides who receives the funds, so the allow list can't be enforced.
func (k Keeper) authzHandler(ctx sdk.Context, admin, from, to sdk.AccAddress, amount sdk.Coin, isIBC bool) error {
	markerAuth := types.MarkerTransferAuthorization{}
	authorization, expireTime := k.authzKeeper.GetAuthorization(ctx, admin, from, markerAuth.MsgTypeURL())
	if authorization == nil {
		return fmt.Errorf("%s account has not been granted authority to withdraw from %s account", admin, from)
	}
	if isIBC {
		if mta, ok := authorization.(*types.MarkerTransferAuthorization); ok && len(mta.AllowList) > 0 {
			return fmt.Errorf("%s account cannot ibc transfer funds from %s account using a grant with an allow list", admin, from)
		}
	}
	accept, err := authorization.Accept(ctx, &types.MsgTransferRequest{Amount: amount, ToAddress: to.String(), FromAddress: from.String()})
	switch {
	case err != nil:
		return err
	case !accept.Accept:
		return fmt.Errorf("authorization was not accepted for %s", admin)
	case accept.Delete:
		return k.authzKeeper.DeleteGrant(ctx, admin, from, markerAuth.MsgTypeURL())
	case accept.Updated != nil:
		return k.authzKeeper.SaveGrant(ctx, admin, from, accept.Updated, expireTime)
	}
	return nil
}

// SetMarkerDenomMetadata updates the denom metadata records for the current marker.
func (k Keeper) SetMarkerDenomMetadata(ctx sdk.Context, metadata banktypes.Metadata, caller sdk.AccAddress) error {
	defer telemetry.MeasureSince(telemetry.Now(), types.ModuleName, "set_marker_denom_metadata")

	if metadata.Base == "" {
		return fmt.Errorf("invalid metadata request, base denom must match existing marker")
	}
	marker, markerErr := k.GetMarkerByDenom(ctx, metadata.Base)
	if markerErr != nil {
		return fmt.Errorf("marker not found for %s: %w", metadata.Base, markerErr)
	}
	if !k.HasAccess(ctx, marker.GetAddress(), caller, types.Access_Admin) && !marker.GetManager().Equals(caller) {
		return fmt.Errorf("%s does not have %s access on %s marker and is not the manager",
			caller, types.Access_Admin, marker.GetDenom())
	}

	var existing *banktypes.Metadata
	if e, _ := k.bankKeeper.GetDenomMetaData(ctx, metadata.Base); len(e.Base) > 0 {
		existing = &e
	}

	if err := k.ValidateDenomMetadata(ctx, metadata, existing, marker.GetStatus()); err != nil {
		return err
	}

	// record the metadata with the bank
	return k.SetDenomMetaData(ctx, metadata, caller)
}

// SetDenomMetaData sets denom metadata to keeper and emits event
func (k Keeper) SetDenomMetaData(ctx sdk.Context, metadata banktypes.Metadata, caller sdk.AccAddress) error {
	k.bankKeeper.SetDenomMetaData(ctx, metadata)

	markerSetDenomMetaEvent := types.NewEventMarkerSetDenomMetadata(
		metadata,
		caller.String(),
	)

	return ctx.EventManager().EmitTypedEvent(markerSetDenomMetaEvent)
}

// validateSupplyWithinMax returns an error if the provided total supply is greater than the max_supply param.
func (k Keeper) validateSupplyWithinMax(ctx sdk.Context, total sdkmath.Int) error {
	maxAllowed := k.GetMaxSupply(ctx)
	if total.GT(maxAllowed) {
		return fmt.Errorf("requested supply %s exceeds maximum allowed value %s", total, maxAllowed)
	}
	return nil
}

// AddFinalizeAndActivateMarker adds marker, finalizes, and then activates it
func (k Keeper) AddFinalizeAndActivateMarker(ctx sdk.Context, marker types.MarkerAccountI) error {
	err := k.AddMarkerAccount(ctx, marker)
	if err != nil {
		return err
	}

	// Manager is the same as the manager in add marker request.
	err = k.FinalizeMarker(ctx, marker.GetManager(), marker.GetDenom())
	if err != nil {
		return err
	}

	return k.ActivateMarker(ctx, marker.GetManager(), marker.GetDenom())
}

// validateSendToMarker returns an error if the toAddr is a marker that requires deposit access
// (either because it's restricted, or because it opts in via require_deposit_access) but the admin
// doesn't have deposit access on it. This mirrors the destination check in SendRestrictionFn, which
// the callers of this func bypass by sending with types.WithBypass.
func (k Keeper) validateSendToMarker(ctx sdk.Context, toAddr, admin sdk.AccAddress) error {
	marker, _ := k.GetMarker(ctx, toAddr)
	if marker == nil {
		return nil
	}
	if marker.GetMarkerType() != types.MarkerType_RestrictedCoin && !marker.RequiresDepositAccess() {
		return nil
	}
	return k.ValidateHasAccess(ctx, marker.GetAddress(), admin, types.Access_Deposit)
}
