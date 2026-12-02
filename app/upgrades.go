package app

import (
	"bytes"
	"context"
	"fmt"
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
	ibctmmigrations "github.com/cosmos/ibc-go/v10/modules/light-clients/07-tendermint/migrations"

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
