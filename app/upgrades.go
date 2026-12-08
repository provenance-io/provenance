package app

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"time"

	storetypes "cosmossdk.io/store/types"
	"cosmossdk.io/x/feegrant"
	feegrantkeeper "cosmossdk.io/x/feegrant/keeper"
	upgradetypes "cosmossdk.io/x/upgrade/types"

	"github.com/cosmos/cosmos-sdk/baseapp"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	vesting "github.com/cosmos/cosmos-sdk/x/auth/vesting/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	ibctmmigrations "github.com/cosmos/ibc-go/v10/modules/light-clients/07-tendermint/migrations"

	vaulttypes "github.com/provlabs/vault/types"

	"github.com/provenance-io/provenance/x/exchange"
	metadatatypes "github.com/provenance-io/provenance/x/metadata/types"
)

// appUpgrade is an internal structure for defining all things for an upgrade.
type appUpgrade struct {
	// Added contains names of modules being added during an upgrade.
	Added []string
	// Deleted contains names of modules being removed during an upgrade.
	Deleted []string
	// Renamed contains info on modules being renamed during an upgrade.
	Renamed []storetypes.StoreRename
	// Handler is a function to execute during an upgrade.
	Handler func(sdk.Context, *App, module.VersionMap) (module.VersionMap, error)
}

// upgrades is where we define things that need to happen during an upgrade.
// If no Handler is defined for an entry, a no-op upgrade handler is still registered.
// If there's nothing that needs to be done for an upgrade, there still needs to be an
// entry in this map, but it can just be {}.
//
// If something is happening in the rc upgrade(s) that isn't being applied in the non-rc,
// or vice versa, please add comments explaining why in both entries.
//
// On the same line as the key, there should be a comment indicating the software version.
// Entries should be in chronological/alphabetical order, earliest first.
// I.e. Brand-new flowers should be added to the bottom with the rcs first, then the non-rc.
var upgrades = map[string]appUpgrade{
	"hibiscus-rc1": { // Upgrade for v1.32.0-rc1
		Deleted: []string{"trigger"},
		Handler: func(ctx sdk.Context, app *App, vm module.VersionMap) (module.VersionMap, error) {
			var err error
			if vm, err = runModuleMigrations(ctx, app, vm); err != nil {
				return nil, err
			}

			if err = pruneIBCExpiredConsensusStates(ctx, app); err != nil {
				return nil, err
			}

			removeInactiveValidatorDelegations(ctx, app)

			rotateConsensusKeys(ctx, app, consKeyRotations)

			if err = convertFinishedVestingAccountsToBase(ctx, app); err != nil {
				return nil, err
			}

			if err = removeOrphanedFeeGrants(ctx, app); err != nil {
				return nil, err
			}

			fixFeegrantRevokeList(ctx, app)

			if err = deleteScopelessSessions(ctx, app); err != nil {
				return nil, err
			}

			createExchangeModuleAccount(ctx, app)

			return vm, nil
		},
	},
	"hibiscus": { // Upgrade for v1.32.0
		Deleted: []string{"trigger"},
		Handler: func(ctx sdk.Context, app *App, vm module.VersionMap) (module.VersionMap, error) {
			var err error
			if vm, err = runModuleMigrations(ctx, app, vm); err != nil {
				return nil, err
			}

			if err = pruneIBCExpiredConsensusStates(ctx, app); err != nil {
				return nil, err
			}

			removeInactiveValidatorDelegations(ctx, app)

			rotateConsensusKeys(ctx, app, consKeyRotations)

			if err = convertFinishedVestingAccountsToBase(ctx, app); err != nil {
				return nil, err
			}

			if err = removeOrphanedFeeGrants(ctx, app); err != nil {
				return nil, err
			}

			fixFeegrantRevokeList(ctx, app)

			if err = deleteScopelessSessions(ctx, app); err != nil {
				return nil, err
			}

			createExchangeModuleAccount(ctx, app)

			prepareAffectedAccountsForRecovery(ctx, app, getAffectedAccountsForRecovery())

			unsanctionAccounts(ctx, app, getAccountsToUnsanction())

			enableGovOnlyVaultCreation(ctx, app)

			return vm, nil
		},
	},
}

// InstallCustomUpgradeHandlers sets upgrade handlers for all entries in the upgrades map.
func InstallCustomUpgradeHandlers(app *App) {
	// Register all explicit appUpgrades
	for name, upgrade := range upgrades {
		// If the handler has been defined, add it here, otherwise, use no-op.
		var handler upgradetypes.UpgradeHandler
		if upgrade.Handler == nil {
			handler = func(goCtx context.Context, plan upgradetypes.Plan, versionMap module.VersionMap) (module.VersionMap, error) {
				ctx := sdk.UnwrapSDKContext(goCtx)
				ctx.Logger().Info(fmt.Sprintf("Applying no-op upgrade to %q", plan.Name))
				ctx.EventManager().EmitEvent(sdk.NewEvent("upgrade", sdk.NewAttribute("name", plan.Name)))
				return versionMap, nil
			}
		} else {
			ref := upgrade
			handler = func(goCtx context.Context, plan upgradetypes.Plan, vm module.VersionMap) (module.VersionMap, error) {
				ctx := sdk.UnwrapSDKContext(goCtx)
				ctx.Logger().Info(fmt.Sprintf("Starting upgrade to %q", plan.Name), "version-map", vm)
				ctx.EventManager().EmitEvent(sdk.NewEvent("upgrade", sdk.NewAttribute("name", plan.Name)))
				newVM, err := ref.Handler(ctx, app, vm)
				if err != nil {
					ctx.Logger().Error(fmt.Sprintf("Failed to upgrade to %q", plan.Name), "error", err)
				} else {
					ctx.Logger().Info(fmt.Sprintf("Successfully upgraded to %q", plan.Name), "version-map", newVM)
				}
				return newVM, err
			}
		}

		app.UpgradeKeeper.SetUpgradeHandler(name, handler)
	}
}

// GetUpgradeStoreLoader creates an StoreLoader for use in an upgrade.
// Returns nil if no upgrade info is found or the upgrade doesn't need a store loader.
func GetUpgradeStoreLoader(app *App, info upgradetypes.Plan) baseapp.StoreLoader {
	upgrade, found := upgrades[info.Name]
	if !found {
		return nil
	}

	if len(upgrade.Renamed) == 0 && len(upgrade.Deleted) == 0 && len(upgrade.Added) == 0 {
		app.Logger().Info("No store upgrades required",
			"plan", info.Name,
			"height", info.Height,
		)
		return nil
	}

	storeUpgrades := storetypes.StoreUpgrades{
		Added:   upgrade.Added,
		Renamed: upgrade.Renamed,
		Deleted: upgrade.Deleted,
	}
	app.Logger().Info("Store upgrades",
		"plan", info.Name,
		"height", info.Height,
		"upgrade.added", storeUpgrades.Added,
		"upgrade.deleted", storeUpgrades.Deleted,
		"upgrade.renamed", storeUpgrades.Renamed,
	)
	return upgradetypes.UpgradeStoreLoader(info.Height, &storeUpgrades)
}

// runModuleMigrations wraps standard logging around the call to app.mm.RunMigrations.
// In most cases, it should be the first thing done during a migration.
//
// If state is updated prior to this migration, you run the risk of writing state using
// a new format when the migration is expecting all state to be in the old format.
func runModuleMigrations(ctx sdk.Context, app *App, vm module.VersionMap) (module.VersionMap, error) {
	// Even if this function is no longer called, do not delete it. Keep it around for the next time it's needed.
	ctx.Logger().Info("Starting module migrations. This may take a significant amount of time to complete. Do not restart node.")
	newVM, err := app.mm.RunMigrations(ctx, app.configurator, vm)
	if err != nil {
		ctx.Logger().Error("Module migrations encountered an error.", "error", err)
		return nil, err
	}
	ctx.Logger().Info("Module migrations completed.")
	return newVM, nil
}

// removeInactiveValidatorDelegations unbonds all delegations from inactive validators, triggering their removal from the validator set.
// This should be applied in most upgrades.
func removeInactiveValidatorDelegations(ctx sdk.Context, app *App) {
	ctx.Logger().Info("Removing inactive validator delegations.")

	sParams, perr := app.StakingKeeper.GetParams(ctx)
	if perr != nil {
		ctx.Logger().Error(fmt.Sprintf("Could not get staking params: %v.", perr))
		return
	}

	unbondingTimeParam := sParams.UnbondingTime
	ctx.Logger().Info(fmt.Sprintf("Threshold: %d days", int64(unbondingTimeParam.Hours()/24)))

	validators, verr := app.StakingKeeper.GetAllValidators(ctx)
	if verr != nil {
		ctx.Logger().Error(fmt.Sprintf("Could not get all validators: %v.", verr))
		return
	}

	removalCount := 0
	for _, validator := range validators {
		if validator.IsUnbonded() {
			inactiveDuration := ctx.BlockTime().Sub(validator.UnbondingTime)
			if inactiveDuration >= unbondingTimeParam {
				ctx.Logger().Info(fmt.Sprintf("Validator %v has been inactive (unbonded) for %d days and will be removed.", validator.OperatorAddress, int64(inactiveDuration.Hours()/24)))
				valAddress, err := sdk.ValAddressFromBech32(validator.OperatorAddress)
				if err != nil {
					ctx.Logger().Error(fmt.Sprintf("Invalid operator address: %s: %v.", validator.OperatorAddress, err))
					continue
				}

				delegations, err := app.StakingKeeper.GetValidatorDelegations(ctx, valAddress)
				if err != nil {
					ctx.Logger().Error(fmt.Sprintf("Could not delegations for validator %s: %v.", valAddress, err))
					continue
				}

				for _, delegation := range delegations {
					ctx.Logger().Info(fmt.Sprintf("Undelegate delegator %v from validator %v of all shares (%v).", delegation.DelegatorAddress, validator.OperatorAddress, delegation.GetShares()))
					var delAddr sdk.AccAddress
					delegator := delegation.GetDelegatorAddr()
					delAddr, err = sdk.AccAddressFromBech32(delegator)
					if err != nil {
						ctx.Logger().Error(fmt.Sprintf("Failed to undelegate delegator %s from validator %s: could not parse delegator address: %v.", delegator, valAddress.String(), err))
						continue
					}
					_, _, err = app.StakingKeeper.Undelegate(ctx, delAddr, valAddress, delegation.GetShares())
					if err != nil {
						ctx.Logger().Error(fmt.Sprintf("Failed to undelegate delegator %s from validator %s: %v.", delegator, valAddress.String(), err))
						continue
					}
				}
				removalCount++
			}
		}
	}

	ctx.Logger().Info(fmt.Sprintf("A total of %d inactive (unbonded) validators have had all their delegators removed.", removalCount))
}

// pruneIBCExpiredConsensusStates prunes expired consensus states for IBC.
// This should be applied in most upgrades.
func pruneIBCExpiredConsensusStates(ctx sdk.Context, app *App) error {
	ctx.Logger().Info("Pruning expired consensus states for IBC.")
	_, err := ibctmmigrations.PruneExpiredConsensusStates(ctx, app.appCodec, app.IBCKeeper.ClientKeeper)
	if err != nil {
		ctx.Logger().Error(fmt.Sprintf("Unable to prune expired consensus states, error: %s.", err))
		return err
	}
	ctx.Logger().Info("Done pruning expired consensus states for IBC.")
	return nil
}

// convertFinishedVestingAccountsToBase will turn completed vesting accounts into regular BaseAccounts.
// This should be applied in most upgrades.
func convertFinishedVestingAccountsToBase(ctx sdk.Context, app *App) error {
	ctx.Logger().Info("Converting completed vesting accounts into base accounts.")
	blockTime := ctx.BlockTime().UTC().Unix()
	var updatedAccts []sdk.AccountI
	err := app.AccountKeeper.Accounts.Walk(ctx, nil, func(_ sdk.AccAddress, acctI sdk.AccountI) (stop bool, err error) {
		var baseVestAcct *vesting.BaseVestingAccount
		switch acct := acctI.(type) {
		case *vesting.ContinuousVestingAccount:
			baseVestAcct = acct.BaseVestingAccount
		case *vesting.DelayedVestingAccount:
			baseVestAcct = acct.BaseVestingAccount
		case *vesting.PeriodicVestingAccount:
			baseVestAcct = acct.BaseVestingAccount
		default:
			// We don't care about permanent locked because they never end.
			// Nothing should ever be a *vesting.BaseVestingAccount, so we ignore those too.
			// All other accounts aren't a vesting account, so there's nothing to do with them here.
			return false, nil
		}

		if baseVestAcct.EndTime <= blockTime {
			updatedAccts = append(updatedAccts, baseVestAcct.BaseAccount)
		}
		return false, nil
	})
	if err != nil {
		return fmt.Errorf("error walking accounts: %w", err)
	}

	if len(updatedAccts) == 0 {
		ctx.Logger().Info("No completed vesting accounts found.")
	} else {
		ctx.Logger().Info(fmt.Sprintf("Found %d completed vesting accounts. Updating them now.", len(updatedAccts)))
		for _, acct := range updatedAccts {
			app.AccountKeeper.SetAccount(ctx, acct)
		}
	}

	ctx.Logger().Info("Done converting completed vesting accounts into base accounts.")
	return nil
}

// unlockVestingAccounts will convert the provided addrs from ContinuousVestingAccount to BaseAccount.
// This might be needed later, for another round of unlocks, so we're keeping it around in case.
func unlockVestingAccounts(ctx sdk.Context, app *App, addrs []sdk.AccAddress) {
	ctx.Logger().Info("Unlocking select vesting accounts.")

	ctx.Logger().Info(fmt.Sprintf("Identified %d accounts to unlock.", len(addrs)))
	for _, addr := range addrs {
		// We don't care about the error here because it's already logged, and we want to move on.
		_ = app.HoldKeeper.UnlockVestingAccount(ctx, addr)
	}

	ctx.Logger().Info("Done unlocking select vesting accounts.")
}

// Create a use of the standard helpers so that the linter neither complains about it not being used,
// nor complains about a nolint:unused directive that isn't needed because the function is used.
var (
	_ = runModuleMigrations
	_ = removeInactiveValidatorDelegations
	_ = pruneIBCExpiredConsensusStates
	_ = convertFinishedVestingAccountsToBase
	_ = unlockVestingAccounts
)

// removeOrphanedFeeGrants revokes all fee grants whose granter account no longer exists.
// These are left over from markers that were deleted before deleting a marker also revoked its fee grants.
// If not removed, they'd come back to life if a marker with the same denom were created again.
//
// It also deletes all self-grants (granter = grantee), orphaned or not. Those could only be created through
// the marker module's GrantAllowance endpoint (now prevented), are never used, and can't be revoked
// through the feegrant msg server. Leaving them would cause DeleteMarker to fail for such a marker.
// Self-grants are deleted directly from state; their expiration queue entries are left for
// fixFeegrantRevokeList (stale queue entries are harmless to the feegrant pruning anyway).
func removeOrphanedFeeGrants(ctx sdk.Context, app *App) error {
	ctx.Logger().Info("Removing orphaned fee grants.")

	var orphans []*feegrant.MsgRevokeAllowance
	var selfGrants []sdk.AccAddress
	var checkErr error
	err := app.FeeGrantKeeper.IterateAllFeeAllowances(ctx, func(grant feegrant.Grant) bool {
		granter, err := sdk.AccAddressFromBech32(grant.Granter)
		if err != nil {
			checkErr = fmt.Errorf("invalid granter %q (grantee %q): %w", grant.Granter, grant.Grantee, err)
			return true
		}
		switch {
		case grant.Granter == grant.Grantee:
			selfGrants = append(selfGrants, granter)
		case !app.AccountKeeper.HasAccount(ctx, granter):
			orphans = append(orphans, &feegrant.MsgRevokeAllowance{Granter: grant.Granter, Grantee: grant.Grantee})
		}
		return false
	})
	if err == nil {
		err = checkErr
	}
	if err != nil {
		return fmt.Errorf("error iterating fee grants: %w", err)
	}

	if len(selfGrants) == 0 {
		ctx.Logger().Info("No self fee grants found.")
	} else {
		ctx.Logger().Info(fmt.Sprintf("Found %d self fee grants. Deleting them now.", len(selfGrants)))
		store := ctx.KVStore(app.GetKey(feegrant.StoreKey))
		for _, addr := range selfGrants {
			store.Delete(feegrant.FeeAllowanceKey(addr, addr))
		}
	}

	if len(orphans) == 0 {
		ctx.Logger().Info("No orphaned fee grants found.")
	} else {
		ctx.Logger().Info(fmt.Sprintf("Found %d orphaned fee grants. Removing them now.", len(orphans)))
		server := feegrantkeeper.NewMsgServerImpl(app.FeeGrantKeeper)
		for _, msg := range orphans {
			if _, err = server.RevokeAllowance(ctx, msg); err != nil {
				return fmt.Errorf("could not revoke fee grant from %s to %s: %w", msg.Granter, msg.Grantee, err)
			}
		}
	}

	ctx.Logger().Info("Done removing orphaned fee grants.")
	return nil
}

// fixFeegrantRevokeList rebuilds the x/feegrant expiration queue from the existing allowances.
// A bug in revokeAllowance deleted the wrong queue entry, leaving stale entries for revoked grants.
func fixFeegrantRevokeList(ctx sdk.Context, app *App) {
	ctx.Logger().Info("Fixing feegrant expiration queue.")
	store := ctx.KVStore(app.GetKey(feegrant.StoreKey))

	// Identify all the allowances that have an expiration.
	type queueEntry struct {
		grantKey []byte
		exp      *time.Time
	}
	var entries []queueEntry
	allowanceIter := storetypes.KVStorePrefixIterator(store, feegrant.FeeAllowanceKeyPrefix)
	for ; allowanceIter.Valid(); allowanceIter.Next() {
		var grant feegrant.Grant
		if err := app.appCodec.Unmarshal(allowanceIter.Value(), &grant); err != nil {
			ctx.Logger().Error("Could not unmarshal feegrant.", "key", allowanceIter.Key(), "error", err)
			continue
		}
		allowance, err := grant.GetGrant()
		if err != nil {
			ctx.Logger().Error("Could not get feegrant allowance.", "granter", grant.Granter, "grantee", grant.Grantee, "error", err)
			continue
		}
		exp, err := allowance.ExpiresAt()
		if err != nil {
			ctx.Logger().Error("Could not get feegrant expiration.", "granter", grant.Granter, "grantee", grant.Grantee, "error", err)
			continue
		}
		if exp != nil {
			// The queue entry uses the allowance key without its prefix byte.
			grantKey := bytes.Clone(allowanceIter.Key()[len(feegrant.FeeAllowanceKeyPrefix):])
			entries = append(entries, queueEntry{grantKey: grantKey, exp: exp})
		}
	}
	if err := allowanceIter.Close(); err != nil {
		ctx.Logger().Error("Could not close feegrant allowance iterator.", "error", err)
	}
	ctx.Logger().Info(fmt.Sprintf("Found %d feegrants with an expiration.", len(entries)))

	// Delete all existing queue entries.
	var queueKeys [][]byte
	queueIter := storetypes.KVStorePrefixIterator(store, feegrant.FeeAllowanceQueueKeyPrefix)
	for ; queueIter.Valid(); queueIter.Next() {
		queueKeys = append(queueKeys, bytes.Clone(queueIter.Key()))
	}
	if err := queueIter.Close(); err != nil {
		ctx.Logger().Error("Could not close feegrant queue iterator.", "error", err)
	}
	for _, key := range queueKeys {
		store.Delete(key)
	}
	ctx.Logger().Info(fmt.Sprintf("Deleted all (%d) existing feegrant expiration queue entries.", len(queueKeys)))

	// Add the correct queue entry for each allowance with an expiration.
	for _, entry := range entries {
		store.Set(feegrant.FeeAllowancePrefixQueue(entry.exp, entry.grantKey), []byte{})
	}

	ctx.Logger().Info(fmt.Sprintf("Wrote %d feegrant expiration queue entries.", len(entries)))
	ctx.Logger().Info("Done fixing feegrant expiration queue.")
}

// deleteScopelessSessions will delete any sessions that don't have an existing scope.
func deleteScopelessSessions(ctx sdk.Context, app *App) error {
	ctx.Logger().Info("Deleting sessions without a scope.")
	store := ctx.KVStore(app.GetKey(metadatatypes.StoreKey))

	// Identify the sessions to delete.
	var toDelete []metadatatypes.MetadataAddress
	err := app.MetadataKeeper.IterateSessions(ctx, nil, func(session metadatatypes.Session) (stop bool) {
		scopeID, err := session.SessionId.AsScopeAddress()
		if err != nil {
			ctx.Logger().Info("Could not get scope id from session id", "session id", session.SessionId.String())
		}
		if !store.Has(scopeID) {
			toDelete = append(toDelete, session.SessionId)
		}
		return false
	})
	if err != nil {
		return fmt.Errorf("error iterating sessions: %w", err)
	}

	// And delete them.
	if len(toDelete) == 0 {
		ctx.Logger().Info("No sessions found without a scope.")
	} else {
		ctx.Logger().Info(fmt.Sprintf("Found %d sessions without a scope.", len(toDelete)))
		for _, sessionID := range toDelete {
			store.Delete(sessionID)
			_ = ctx.EventManager().EmitTypedEvent(metadatatypes.NewEventSessionDeleted(sessionID))
		}
	}

	ctx.Logger().Info("Done deleting sessions without a scope.")
	return nil
}

// createExchangeModuleAccount makes sure the exchange module account exists and is a module account.
// If a non-module account already exists at that address (e.g. someone sent funds there), it is
// converted into the module account, keeping its account number and sequence (and balance).
func createExchangeModuleAccount(ctx sdk.Context, app *App) {
	ctx.Logger().Info("Creating exchange module account.")
	addr := authtypes.NewModuleAddress(exchange.ModuleName)
	acct := app.AccountKeeper.GetAccount(ctx, addr)
	switch acct.(type) {
	case nil:
		app.AccountKeeper.GetModuleAccount(ctx, exchange.ModuleName) // Creates and stores it.
		ctx.Logger().Info("Exchange module account created.")
	case sdk.ModuleAccountI:
		ctx.Logger().Info("Exchange module account already exists.")
	default:
		ctx.Logger().Info(fmt.Sprintf("Converting existing %T at %s into the exchange module account.", acct, addr))
		baseAcct := authtypes.NewBaseAccount(addr, nil, acct.GetAccountNumber(), acct.GetSequence())
		app.AccountKeeper.SetModuleAccount(ctx, authtypes.NewModuleAccount(baseAcct, exchange.ModuleName))
	}
	ctx.Logger().Info("Done creating exchange module account.")
}

// prepareAffectedAccountsForRecovery handles the accounts affected by the Keplr/Web3auth incident. For each account, it:
//  1. Makes the account its own rewards withdraw address, so rewards go to the account itself.
//  2. Claims the outstanding rewards and starts undelegating everything that's staked.
//  3. Sanctions the account (some are already sanctioned).
//
// Once the unbonding finishes, a later upgrade can sweep their funds into the recovery account.
// Errors are logged and processing moves on, so one problem doesn't stop the rest.
// Vesting accounts in the list are not unlocked here; that will be done in the sweep upgrade.
func prepareAffectedAccountsForRecovery(ctx sdk.Context, app *App, addrs []sdk.AccAddress) {
	ctx.Logger().Info("Preparing affected accounts for recovery.")
	ctx.Logger().Info(fmt.Sprintf("Identified %d affected accounts.", len(addrs)))

	undelegated, sanctioned := 0, 0
	for _, addr := range addrs {
		resetWithdrawAddr(ctx, app, addr)
		undelegated += claimRewardsAndUndelegate(ctx, app, addr)
		if sanctionAddr(ctx, app, addr) {
			sanctioned++
		}
	}

	ctx.Logger().Info(fmt.Sprintf("Done preparing affected accounts for recovery. Delegations undelegated: %d. Accounts sanctioned: %d.", undelegated, sanctioned))
}

// resetWithdrawAddr makes the account its own rewards withdraw address, so that rewards go to the account itself.
// Removing the entry does this (the account is the default), and it works even if setting a withdraw address is disabled.
func resetWithdrawAddr(ctx sdk.Context, app *App, addr sdk.AccAddress) {
	withdrawAddr, err := app.DistrKeeper.GetDelegatorWithdrawAddr(ctx, addr)
	if err != nil {
		ctx.Logger().Error(fmt.Sprintf("Could not get the rewards withdraw address for %s: %v.", addr, err))
		return
	}
	if withdrawAddr.Equals(addr) {
		return
	}
	if err = app.DistrKeeper.DeleteDelegatorWithdrawAddr(ctx, addr, withdrawAddr); err != nil {
		ctx.Logger().Error(fmt.Sprintf("Could not reset the rewards withdraw address for %s: %v.", addr, err))
		return
	}
	ctx.Logger().Info(fmt.Sprintf("Reset the rewards withdraw address for %s (was %s).", addr, withdrawAddr))
}

// claimRewardsAndUndelegate claims the outstanding rewards and starts undelegating each of the account's delegations.
// Each step uses its own cache context so that a failure doesn't leave a partial change behind.
// Returns the number of delegations that were undelegated.
func claimRewardsAndUndelegate(ctx sdk.Context, app *App, addr sdk.AccAddress) int {
	delegations, err := app.StakingKeeper.GetDelegatorDelegations(ctx, addr, math.MaxUint16)
	if err != nil {
		ctx.Logger().Error(fmt.Sprintf("Could not get delegations for %s: %v.", addr, err))
		return 0
	}
	if len(delegations) == 0 {
		ctx.Logger().Info(fmt.Sprintf("Account %s does not have any delegations.", addr))
		return 0
	}

	bondDenom, err := app.StakingKeeper.BondDenom(ctx)
	if err != nil {
		ctx.Logger().Error(fmt.Sprintf("Could not get the bond denom: %v.", err))
		return 0
	}

	undelegated := 0
	for _, delegation := range delegations {
		valAddr, err := sdk.ValAddressFromBech32(delegation.ValidatorAddress)
		if err != nil {
			ctx.Logger().Error(fmt.Sprintf("Invalid validator address %q for %s: %v.", delegation.ValidatorAddress, addr, err))
			continue
		}

		rewardsCtx, writeRewards := ctx.CacheContext()
		rewards, err := app.DistrKeeper.WithdrawDelegationRewards(rewardsCtx, addr, valAddr)
		if err != nil {
			ctx.Logger().Error(fmt.Sprintf("Failed to claim rewards for %s from validator %s: %v.", addr, valAddr, err))
		} else {
			writeRewards()
			ctx.Logger().Info(fmt.Sprintf("Claimed rewards for %s from validator %s: %q.", addr, valAddr, rewards))
		}

		undelCtx, writeUndel := ctx.CacheContext()
		completionTime, amount, err := app.StakingKeeper.Undelegate(undelCtx, addr, valAddr, delegation.GetShares())
		if err != nil {
			ctx.Logger().Error(fmt.Sprintf("Failed to undelegate %s from validator %s: %v.", addr, valAddr, err))
			continue
		}
		writeUndel()
		undelegated++
		// The Undelegate keeper method doesn't emit this event (the msg server does), so we emit it here.
		ctx.EventManager().EmitEvent(sdk.NewEvent(
			stakingtypes.EventTypeUnbond,
			sdk.NewAttribute(stakingtypes.AttributeKeyValidator, valAddr.String()),
			sdk.NewAttribute(stakingtypes.AttributeKeyDelegator, addr.String()),
			sdk.NewAttribute(sdk.AttributeKeyAmount, sdk.NewCoin(bondDenom, amount).String()),
			sdk.NewAttribute(stakingtypes.AttributeKeyCompletionTime, completionTime.Format(time.RFC3339)),
		))
		ctx.Logger().Info(fmt.Sprintf("Undelegating %s from validator %s (amount: %s, shares: %s), completes at %s.",
			addr, valAddr, amount, delegation.GetShares(), completionTime.UTC().Format(time.RFC3339)))
	}
	return undelegated
}

// sanctionAddr makes sure the account is permanently sanctioned. If it's already sanctioned, it's left alone.
// Returns true if the account is sanctioned by this call.
func sanctionAddr(ctx sdk.Context, app *App, addr sdk.AccAddress) bool {
	if app.SanctionKeeper.IsSanctionedAddr(ctx, addr) && !hasTempSanctionEntry(ctx, app, addr) {
		ctx.Logger().Info(fmt.Sprintf("Account %s is already sanctioned.", addr))
		return false
	}

	sanctionCtx, writeSanction := ctx.CacheContext()
	if err := app.SanctionKeeper.SanctionAddresses(sanctionCtx, addr); err != nil {
		ctx.Logger().Error(fmt.Sprintf("Failed to sanction %s: %s.", addr, err.Error()))
		return false
	}
	writeSanction()
	ctx.Logger().Info(fmt.Sprintf("Sanctioned %s.", addr))
	return true
}

// hasTempSanctionEntry returns true if the address has any temporary (gov proposal) sanction or unsanction entries.
// Those are cleared by making the sanction permanent.
func hasTempSanctionEntry(ctx sdk.Context, app *App, addr sdk.AccAddress) bool {
	found := false
	app.SanctionKeeper.IterateTemporaryEntries(ctx, addr, func(_ sdk.AccAddress, _ uint64, _ bool) bool {
		found = true
		return true
	})
	return found
}

// affectedAccounts are the mainnet accounts affected by the Keplr/Web3auth hack.
var affectedAccounts = []string{
	"pb10dhufdhrhp7cyfdl9v04v2h4nfjl655dwl6tw5",
	"pb10m0k4a3tudk6mglc9nez5w9yjvgkk9kuxyhect",
	"pb1233l6c44ummv50al4efzcrwfvh89ueklcq4d5j",
	"pb136hcwk3yy9gu0mjdkta0xpqk2uk46fsf7chzlp",
	"pb13cheuscmdysqmlzkhm9hl5zdnch6tgt6yqsf40",
	"pb13g4v7a47eez5fv485fq4tpgzg0kashhn7st4eq",
	"pb13szm5vtkznukkuyhzcr9qrx37s24n4adxtjf6n",
	"pb13x72ulcpd9pzu4t0knzlv2rex27hqmep9x4t3z",
	"pb1457wthzvkpyyq58kfkwfg0f00r3jm4stlmvfay",
	"pb14tksu7rudhsxnaa2x9ul7ylfhzt3tcj3f4mwyu",
	"pb14vg0djl5z8sk7kvud0r88fy4dy2p6qnj4d2pck",
	"pb14x48ap47n887z5mewdpqffx7nynv8krzw4uxsm",
	"pb15trtfwrq8vxfv33ehapmuvzlv66yzghzdfczuh",
	"pb15y94k2ey5m2jl3z0z7ryrsn9zjkqthn7yk3vv9",
	"pb15zax0g9mze8x4a0e8s7wrjv8p83wrk588s3rnl",
	"pb162ef04dwqvn6ckhqcpksy9n34vv6qfyu5h32zj",
	"pb166jymkhyuyld6l63clhwrp2fup80rq645pt2ss",
	"pb167zv2s2a3rmmss5v4xef760t4axrzqmlp3dmks",
	"pb178e9gup6t2llppcavyhwvnsjhxjqxhshrr9ge0",
	"pb178n8r8wmkjy2e3ark3c2dhp4jma0r6zwspaskk",
	"pb17cjfcftezg6pv607qpvl8zxfuflrf2th3kkc9s",
	"pb1858ky5azl8npvfnrm65prql2l64lr9s6tznhpg",
	"pb18uqr0dpxk5668g0g7ksdlh2mxf0w9uplpupxgx",
	"pb19ls63g04jqsj40vq5fw4496cxjv73cfxnrh9st",
	"pb19mpc6k5n5gtwhwz4uc2ywlc450h9z327dn07qn",
	"pb1a4sl6tx2rj2dxvak9vnels9l0dpw4svek3ukv9",
	"pb1a63537rr8wchmruvcw32ydgvxve2lmp9h7eeas",
	"pb1adjd0eypn4hx8qwqy2jn86359fyxkxw7765djw",
	"pb1af0zhu6ydjywrz5vnd0mvwdc0egu3k0fdrt5yz",
	"pb1ah48ymmn6vkhx250n2wzuztsvd8tmztt0uwqjg",
	"pb1c0rrhgs6wffcgshulxqgkwkr86ekdkrk3nytgl",
	"pb1c0w7hlv3eje7gaues5me6vepzmec2r7gq7a836",
	"pb1c2w7sxnp423935c47zwv32rgmk2zmgt86ggmgg",
	"pb1d8nj8m75jyerru67mce8l7jm40jvakanyadxhq",
	"pb1djy6hxf5z9tfkqmgh7j3x63y2lm7agn8zda66g",
	"pb1dvvursnvyzwqp6glwgsw7ukdt9uvtezgpcv2u9",
	"pb1e37cfdzn4htuxny4ft5u29a95ps7vlkpehqxwn",
	"pb1e44up4dh3nw4vnveuh833gw5zzndy9ratzs70j",
	"pb1eqe6wylt9xe6lh0dnluxhz4tpsehpxllgu76es",
	"pb1euaw6xtnm3qwhw74sgq0qyq90uj2fyf2jayzgz",
	"pb1ey5aeyezjug2xzuswl9ahkhn0mycnrvzznl7c4",
	"pb1fe0h2y90yureh8exgvtaztqn0zg4se7avdgsw6",
	"pb1fwdj3p3l2l5tgfwgymg9suc44cks2fv8xhhxja",
	"pb1g2sf25d6lq86fcl9x5ca86246zz86upkh9kwtu",
	"pb1gxut3z9kvfw9jwmwlr7hu48k95lmaqn7alc290",
	"pb1h4zz3s6k6u590vfc65wg00rqd7ff7802ghyxfv",
	"pb1hgjagunj99g8azly94fj4ayw9knjulnnsvuz0x",
	"pb1hlzgtwjwqah045aw9j5wr4xgrha57ms95t6jky",
	"pb1hzed5ggvc09m3msfelquhwrflreplrf32ak0m8",
	"pb1j6dnlnmnape0dmk969u30ag4r666tludx3ynzv",
	"pb1j7mklk3k0fpfxazpqu78x7u8f5sgyel4syxu5a",
	"pb1japqw8aemhqg5m6prl7urycu57tw3xkcaqq9q8",
	"pb1jf8w46zcru6lrxs9r2chwa0d8zg82rh8gsjz53",
	"pb1jkc2nag8u6ysxungzh3dxactc0rv4lxadckdxw",
	"pb1k3sen7hjhya5fr9q0x2grstlcfw5nwrazl6h3m",
	"pb1kqh9v54k9qvrz5ggplndzlgynflk2n33g38fu4",
	"pb1kqyl4urdrrtz04etrfzjfp02hukw8m92a58nym",
	"pb1kwyfpky5kgpldgheeuy8uhmvq5jgsdy9atmhwt",
	"pb1lg5ymyng6pu6azyq2qhfgkmkd9z0uuvcrqqsxk",
	"pb1lhcew67pq26aw4el63vu2kutrwxq9dw56zamxc",
	"pb1lykg5zl0vevdq07ajf6vxrkd99t4qh37kw809k",
	"pb1m7347zj42fwsqvvdmpshwtdrcvl3xur4t6m0fg",
	"pb1malyv8tp7r6ju65srqnku4j9pcmenh233y52mc",
	"pb1n6kn9xfch93pv7sklmy93et7rw6zut9nl69eyh",
	"pb1n7nyga7ckkw3nf6halpy99llrmjsl4fcx2y7c9",
	"pb1nd86lwg7se890hau65eeq6ru9cxunc530npfap",
	"pb1nzc53djmqfs4ux86m4j0cfk4txduwddxmgvre5",
	"pb1p03zhztxeh0ewuhsq0mj8lnqfquhpp5sh6y8uw",
	"pb1p3u9ndwq3kr3p485n4s2vnh4aulava9jfjc03f",
	"pb1p6plpgxywgnsc4lmjgtkeh843uzwls3mvqv673",
	"pb1puu64sk0r9a3dk8jpdtzpptwph53qlhehla9xn",
	"pb1pvs7evstp2l8lkl5rfdv3z432ttxemh8ewl8tf",
	"pb1px4wet2jrvz9k992etnn8eu2qtqf8wt927sez6",
	"pb1q3dpka799kz96mnm56jygcqvqex8zd22ky9cej",
	"pb1qy3l7rna78d9ms5umy60eexd8qq2edmx4mxxj0",
	"pb1rwvuxvcw6qymnt5aq5gs2vlqdtw2uny4ggz4hn",
	"pb1t534t5ya7gaq052xkkrzvs5n7t0cux0xqn3tqv",
	"pb1t83w7z9al9f08ua9ja482m7jelgt0flughrckk",
	"pb1twlalj8u3gzuwf862gvk4pr86zmtwcse69ef5t",
	"pb1u2g3eyeqgdtfg4d0pyt2gz4wmvh2jv3rkpsuc5",
	"pb1u3mzvqrd4e2352ddeqa4k4rcpnrtgte8tkvrvn",
	"pb1u3vq2cmpt6r567qkej7hug97kykdl66u5jkmps",
	"pb1u76qyxjd9vguyvlfzctv3p5l3jxjd845hkr693",
	"pb1u7yec5t9c898jae9hxqnzf3x2ta34pvsnt4swl",
	"pb1uet45avyace0dg08gtfp5jyvpamwmm9vxrwxn3",
	"pb1v0mrpm2pu8fg84pd45sxgmqc9nj63qjffwjdr0",
	"pb1v7gzlntqr2l3rh568eua7mj7chfw4qr9qtylwr",
	"pb1vfwjkxdf8fdxkq4xrt7xx5c9a7pfhxyegmdfgk",
	"pb1vyuc2rhrr6c8t38l67qg6852q7ct7u45r46hts",
	"pb1vzxwrxxr9vk2gya33qs8f055d6zqt9wx3k9m9p",
	"pb1wdt8e0arlw4y2vqdnpk8urm8efem76e5uv7c7y",
	"pb1wgahmf863takdln7z7shfsw4xwn8tkp0ms3mwp",
	"pb1wnwwltj8xynmmres4mp0uvtm2xjzzjf89pg2xv",
	"pb1wwjpx3qggekue3lkrwumtxpy4wa86270v4xsg6",
	"pb1x9uhm9gymnvjkslnwcfemgw78enj93p90h3w0y",
	"pb1xcquwffc0efn34pazvlsrasvnu5ctunkt50j02",
	"pb1ypfzfcuf79rcyx4w8r78z67c0hgr82czwaapqh",
	"pb1ytmwk4qwphevacssnxaq2c773s0smpmr4e7agl",
	"pb1z2u2v2l5a2mwya2mdw9hylhas4mzqklk3cqdth",
	"pb1z5tq60s9zxu339j9pvdud4qeaued0xpt8jefpu",
	"pb1z9sk8k6apf9k0ruynmg2rh7fuf3zdg2cn58rxy",
	"pb1zq9krg9sjh76aplkk9j06yujtx7q4a65haw5a2",
	"pb10guhtjqtfqdn65adkwd3cxygrrerfshk0rslxp",
	"pb140hvdcqrzhp265wy8j63zfrmv3482v4plu5xu9",
	"pb14xjk6jtt6zgusy7xxgjmk65wesvnqnzv55c09v",
	"pb150k77kcf78wgptya8aup0ewsq9f36q88qqxquh",
	"pb1mm0l5shzfrax5wvu2fn9k6y76lh0t9cp8fm38a",
	"pb1mu2qgrxwvx3xnddzxl7v2lx85x57txkuch4ahk",
	"pb1qzj5annl964kur525vusnl9r2kshz7ejpj3pk0",
	"pb1v66ft459aq49av6utesfpzn55yq8k2dqz8kf9k",
	"pb10zcjky59ex432mlu040288q85xw5zy6uv07juc",
	"pb128atusl6p90u0pafe6pe8ytz7xywmpegmqscv8",
	"pb146n8wxge3n88wf7fsm5aqzn6cfr59u468utrkv",
	"pb14ads59fz58mpukdqsrvwsfwzrl48d72zr4rpfe",
	"pb14l7wkvcrca2z2qrmhukee62uumpt8wy4dktz83",
	"pb150mr6hc2uwc8symem43vf00rkyh0n8ymcxt668",
	"pb156snmzyew8d93jw9y27s552lzeje2qdpvxuz3v",
	"pb16qmrq4dxtyy7eagxf0vx4924e06qt4zxy6l49q",
	"pb1a69la5g4zp8nxxlynn0fdfsh94gj9rhqp789up",
	"pb1d4cmesd3ftlekkf6y4aktut87l6slyeuw0lvvp",
	"pb1djkltp58l2rwa4v58n2ppw8ev0tfc4ka7ndnhs",
	"pb1l3xvpz62ue94up4cukpn49xwskxs976mnpfpuz",
	"pb1lm47n3066fzps2kr90m4hkuxj9tpgne4a3uheg",
	"pb1lql8dml3wk8c6qznwethcj4z9w8858e52n2has",
	"pb1lw5dus8pku0frdzzsetyvtsmwng3etm2lemfq4",
	"pb1lywn55c76e3ctckcs7m2hzp7eul0etc3j8aelj",
	"pb1m9627wx87cthzty22c4mnqphftsm2tt09sh9wg",
	"pb1mldlel89d8r0lspxa3val3ufzkzmx47wvc5hft",
	"pb1nrc67y745v700jn5j6yymhes8jjamugzw56k8r",
	"pb1tmtpfl965s0mscqhgyfzxu02x28wym0lu5etxp",
}

// getAffectedAccountsForRecovery returns the affectedAccounts as addresses.
func getAffectedAccountsForRecovery() []sdk.AccAddress {
	rv := make([]sdk.AccAddress, 0, len(affectedAccounts))
	for _, str := range affectedAccounts {
		addr, err := sdk.AccAddressFromBech32(str)
		if err == nil {
			rv = append(rv, addr)
		}
	}

	return rv
}

// unsanctionAccounts removes the sanction (and any temporary sanction entries) from each of the provided accounts.
// Errors are logged and processing moves on, so one problem doesn't stop the rest.
func unsanctionAccounts(ctx sdk.Context, app *App, addrs []sdk.AccAddress) {
	ctx.Logger().Info("Unsanctioning accounts.")
	ctx.Logger().Info(fmt.Sprintf("Identified %d accounts to unsanction.", len(addrs)))

	unsanctioned := 0
	for _, addr := range addrs {
		if !app.SanctionKeeper.IsSanctionedAddr(ctx, addr) && !hasTempSanctionEntry(ctx, app, addr) {
			ctx.Logger().Info(fmt.Sprintf("Account %s is not sanctioned.", addr))
			continue
		}

		unsanctionCtx, writeUnsanction := ctx.CacheContext()
		if err := app.SanctionKeeper.UnsanctionAddresses(unsanctionCtx, addr); err != nil {
			ctx.Logger().Error(fmt.Sprintf("Failed to unsanction %s: %s.", addr, err.Error()))
			continue
		}
		writeUnsanction()
		unsanctioned++
		ctx.Logger().Info(fmt.Sprintf("Unsanctioned %s.", addr))
	}

	ctx.Logger().Info(fmt.Sprintf("Done unsanctioning accounts. Accounts unsanctioned: %d.", unsanctioned))
}

// accountsToUnsanction are the mainnet accounts to unsanction.
var accountsToUnsanction = []string{
	"pb12gskqd0qtwnhg7umn744rpn6032wsy67r6d5fm",
}

// getAccountsToUnsanction returns the accountsToUnsanction as addresses.
func getAccountsToUnsanction() []sdk.AccAddress {
	rv := make([]sdk.AccAddress, 0, len(accountsToUnsanction))
	for _, str := range accountsToUnsanction {
		// This will give an error if not on mainnet (where the HRP is "pb").
		// If that happens, we ignore the errors and essentially end up with an empty list.
		addr, err := sdk.AccAddressFromBech32(str)
		if err == nil {
			rv = append(rv, addr)
		}
	}

	return rv
}

// enableGovOnlyVaultCreation turns the vault module's gov_only_vault_creation param on for pio-mainnet-1.
// Errors are logged instead of returned, so a problem here doesn't halt the upgrade.
func enableGovOnlyVaultCreation(ctx sdk.Context, app *App) {
	if ctx.ChainID() != vaulttypes.MainnetChainID {
		ctx.Logger().Info(fmt.Sprintf("Skipping gov-only vault creation for chain %q.", ctx.ChainID()))
		return
	}
	ctx.Logger().Info("Enabling gov-only vault creation.")

	params, err := app.VaultKeeper.Params.Get(ctx)
	if err != nil {
		ctx.Logger().Error(fmt.Sprintf("Could not get vault params: %v.", err))
		return
	}

	if params.GovOnlyVaultCreation {
		ctx.Logger().Info("Gov-only vault creation is already enabled.")
		return
	}

	params.GovOnlyVaultCreation = true
	if err = app.VaultKeeper.Params.Set(ctx, params); err != nil {
		ctx.Logger().Error(fmt.Sprintf("Could not set vault params: %v.", err))
		return
	}

	ctx.Logger().Info("Done enabling gov-only vault creation.")
}
