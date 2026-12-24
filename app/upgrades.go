package app

import (
	"context"
	"fmt"

	storetypes "cosmossdk.io/store/types"
	upgradetypes "cosmossdk.io/x/upgrade/types"

	"github.com/cosmos/cosmos-sdk/baseapp"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	vestexported "github.com/cosmos/cosmos-sdk/x/auth/vesting/exported"
	vesting "github.com/cosmos/cosmos-sdk/x/auth/vesting/types"
	ibctmmigrations "github.com/cosmos/ibc-go/v10/modules/light-clients/07-tendermint/migrations"
	"github.com/provenance-io/provenance/x/sanction"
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
	"iris-rc1": { // Upgrade for v1.33.0-rc1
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

			return vm, nil
		},
	},
	"iris": { // Upgrade for v1.33.0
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
			// This is not done in the iris-rc1 (testnet) upgrade. The accounts are mainnet accounts.
			sweepAffectedAccounts(ctx, app, getAffectedAccountsForRecovery(), keplrRecoveryAccount)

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

// keplrRecoveryAccount is the account that the funds of the accounts affected by the Keplr/Web3auth incident are moved to.
const keplrRecoveryAccount = "pb12gskqd0qtwnhg7umn744rpn6032wsy67r6d5fm"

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

// sweepAffectedAccounts transfers all available funds from each account to the recovery account.
// Vesting accounts are unlocked first. If a full transfer fails, funds are sent coin by coin,
// skipping and logging failed transfers. Sanction restrictions are bypassed, and errors are logged
// without interrupting the upgrade.
func sweepAffectedAccounts(ctx sdk.Context, app *App, addrs []sdk.AccAddress, recoveryAddrStr string) {
	ctx.Logger().Info("Sweeping affected accounts into the recovery account.")
	if len(addrs) == 0 {
		// The addresses are only valid on mainnet, so there's nothing to do anywhere else.
		ctx.Logger().Info("No affected accounts to sweep.")
		return
	}
	recoveryAddr, err := sdk.AccAddressFromBech32(recoveryAddrStr)
	if err != nil {
		ctx.Logger().Error(fmt.Sprintf("Invalid recovery account %q: %s. No funds moved.", recoveryAddrStr, err.Error()))
		return
	}
	ctx.Logger().Info(fmt.Sprintf("Identified %d affected accounts to sweep into %s.", len(addrs), recoveryAddr))

	total := sdk.NewCoins()
	for _, addr := range addrs {
		if addr.Equals(recoveryAddr) {
			ctx.Logger().Info(fmt.Sprintf("Skipping %s because it is the recovery account.", addr))
			continue
		}
		unlockIfVesting(ctx, app, addr)
		total = total.Add(sweepAccount(ctx, app, addr, recoveryAddr)...)
	}

	ctx.Logger().Info(fmt.Sprintf("Done sweeping affected accounts into the recovery account. Total moved: %q.", total))
}

// unlockIfVesting converts the account to a base account if it's a vesting account, so all its funds can be moved.
func unlockIfVesting(ctx sdk.Context, app *App, addr sdk.AccAddress) {
	if _, isVesting := app.AccountKeeper.GetAccount(ctx, addr).(vestexported.VestingAccount); !isVesting {
		return
	}
	ctx.Logger().Info(fmt.Sprintf("Unlocking vesting account %s.", addr))

	_ = app.HoldKeeper.UnlockVestingAccount(ctx, addr)
}

// sweepAccount moves all the spendable funds from one account to the recovery account and returns what was moved.
func sweepAccount(ctx sdk.Context, app *App, addr, recoveryAddr sdk.AccAddress) sdk.Coins {
	balance := app.BankKeeper.GetAllBalances(ctx, addr)
	spendable := app.BankKeeper.SpendableCoins(ctx, addr)
	if notSpendable, hasNeg := balance.SafeSub(spendable...); !hasNeg && !notSpendable.IsZero() {
		ctx.Logger().Info(fmt.Sprintf("Account %s has funds that are not spendable and will not be moved: %q.", addr, notSpendable))
	}
	if spendable.IsZero() {
		ctx.Logger().Info(fmt.Sprintf("Account %s does not have any funds to move.", addr))
		return nil
	}

	err := sendForRecovery(ctx, app, addr, recoveryAddr, spendable)
	if err == nil {
		ctx.Logger().Info(fmt.Sprintf("Moved %q from %s.", spendable, addr))
		return spendable
	}
	ctx.Logger().Info(fmt.Sprintf("Could not move all funds from %s at once (%s). Trying one coin at a time.", addr, err.Error()))

	moved := sdk.NewCoins()
	for _, coin := range spendable {
		if err = sendForRecovery(ctx, app, addr, recoveryAddr, sdk.NewCoins(coin)); err != nil {
			ctx.Logger().Error(fmt.Sprintf("Failed to move %s from %s: %s.", coin, addr, err.Error()))
			continue
		}
		moved = moved.Add(coin)
	}
	if !moved.IsZero() {
		ctx.Logger().Info(fmt.Sprintf("Moved %q from %s.", moved, addr))
	}
	return moved
}

// sendForRecovery sends coins in an isolated cache context and bypasses sanction restrictions.
func sendForRecovery(ctx sdk.Context, app *App, from, to sdk.AccAddress, coins sdk.Coins) error {
	cacheCtx, writeCache := ctx.CacheContext()
	if err := app.BankKeeper.SendCoins(sanction.WithBypass(cacheCtx), from, to, coins); err != nil {
		return err
	}
	writeCache()
	return nil
}
