package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"time"

	abci "github.com/cometbft/cometbft/abci/types"
	cmtprotocrypto "github.com/cometbft/cometbft/proto/tendermint/crypto"

	evidencetypes "cosmossdk.io/x/evidence/types"

	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	cryptocodec "github.com/cosmos/cosmos-sdk/crypto/codec"
	"github.com/cosmos/cosmos-sdk/crypto/keys/ed25519"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/bech32"
	slashingtypes "github.com/cosmos/cosmos-sdk/x/slashing/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
)

// TODO: Delete this file when removing the hibiscus upgrade.

// consKeyRotation is one table entry. Pubkeys are base64 ed25519, as in `provenanced tendermint show-validator`.
type consKeyRotation struct {
	Operator  string // valoper bech32
	OldPubKey string
	NewPubKey string
}

// consKeyRotations is keyed by chain id.
var consKeyRotations = map[string][]consKeyRotation{
	"pio-mainnet-1": {
		{
			Operator:  "pbvaloper1n3r4awn30h65v3g4vudc3flec6slk0m93zldqp",
			OldPubKey: "NkEGMz2tkjvmtJUToD6N46P4uITbWdzjuDHSSzcQIGE=",
			NewPubKey: "d5dGGbGcloabCMon5jbEj00M4sJvKwZiDFhdt1KcquM=",
		},
		{
			Operator:  "pbvaloper19las05t2lhx88ku07qesxdnlpmzcj3c6dne6wz",
			OldPubKey: "2sG/K6fhCariedbOUmNYb9k//d+aJge1zJJ781Ebi9A=",
			NewPubKey: "SdOpifauZUeO2yIKnNq7HFB/onQYF0yPiSzg7h3BL6M=",
		},
		{
			Operator:  "pbvaloper1kc99epky40lvjclxhj7f4em7jtk0qns8hhk2px",
			OldPubKey: "77U5XL1dcCgOn+Y9Vqe4eFLZqSpFg7u0dP+MvI5VWT0=",
			NewPubKey: "rTO7GwAPhvGqnBlrQ0lM2ss11ghVeoMdiiLRbl03dxA=",
		},
		{
			Operator:  "pbvaloper1j9ad0elz28djyz58qv6tlst2ytg5xschh7ywxk",
			OldPubKey: "IyfNM9zh7/Rzsby4YNSkeTuVXbLe8IO/CxNY5KEmzoA=",
			NewPubKey: "iBC19tNCHC7tZ/7GlodZ5WjdbFLHk7h0sdFaQJuDdR0=",
		},
		{
			Operator:  "pbvaloper1966q3gqs5gdhcggkg0754rg4qwave3lmsrt3ju",
			OldPubKey: "IA5/JiVcz4X2Muo6R5v66R6SJfgNb1y6BUSfUer9k68=",
			NewPubKey: "/R/m/mlrLM9zBph95GU5+6/VTizLXAFRZMZnYE8pH8E=",
		},
	},
	"pio-testnet-1": {
		{
			Operator:  "tpvaloper1as6nc0xwkn3423gykrlk629lmlslymyz6h4lk3",
			OldPubKey: "8YX7PINaWkJetmEJOClXKA26gibXYoUfU6b0E/LNLVg=",
			NewPubKey: "Pl9+KueklT3oWBWoYEAdQdq0IFV6mEsk5/7iRbv8hvY=",
		},
	},
}

type parsedConsKeyRotation struct {
	Operator             sdk.ValAddress
	OldPubKey, NewPubKey cryptotypes.PubKey
}

// parseConsKeyRotations returns the usable entries and one error per rejected entry.
// Entries sharing an operator or a pubkey (in any role) are all rejected, since the
// intended rotation is ambiguous. Never panics on bad input. Operators must carry valoperPrefix,
// which is passed rather than read from the global config so the table can be checked per chain.
func parseConsKeyRotations(entries []consKeyRotation, valoperPrefix string) ([]parsedConsKeyRotation, []error) {
	type result struct {
		parsed parsedConsKeyRotation
		err    error
	}
	results := make([]result, len(entries))
	// Counted on decoded values: base64 and bech32 both have several spellings of one value.
	operatorCount := map[string]int{}
	keyCount := map[string]int{}
	for i, e := range entries {
		p, err := parseConsKeyRotation(e, valoperPrefix)
		results[i] = result{parsed: p, err: err}
		if err != nil {
			continue
		}
		operatorCount[string(p.Operator)]++
		keyCount[string(p.OldPubKey.Bytes())]++
		keyCount[string(p.NewPubKey.Bytes())]++
	}

	var parsed []parsedConsKeyRotation
	var errs []error
	for i, r := range results {
		err := r.err
		if err == nil {
			switch {
			case operatorCount[string(r.parsed.Operator)] > 1:
				err = fmt.Errorf("operator %s appears in more than one entry", entries[i].Operator)
			case keyCount[string(r.parsed.OldPubKey.Bytes())] > 1:
				err = fmt.Errorf("old pubkey %s appears in more than one entry", entries[i].OldPubKey)
			case keyCount[string(r.parsed.NewPubKey.Bytes())] > 1:
				err = fmt.Errorf("new pubkey %s appears in more than one entry", entries[i].NewPubKey)
			}
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("entry %d: %w", i, err))
			continue
		}
		parsed = append(parsed, r.parsed)
	}
	return parsed, errs
}

func parseConsKeyRotation(e consKeyRotation, valoperPrefix string) (parsedConsKeyRotation, error) {
	hrp, bz, err := bech32.DecodeAndConvert(e.Operator)
	if err != nil {
		return parsedConsKeyRotation{}, fmt.Errorf("invalid operator %q: %w", e.Operator, err)
	}
	if hrp != valoperPrefix {
		return parsedConsKeyRotation{}, fmt.Errorf("invalid operator %q: prefix %q, want %q", e.Operator, hrp, valoperPrefix)
	}
	if err = sdk.VerifyAddressFormat(bz); err != nil {
		return parsedConsKeyRotation{}, fmt.Errorf("invalid operator %q: %w", e.Operator, err)
	}
	operator := sdk.ValAddress(bz)
	oldKey, err := parseConsPubKey(e.OldPubKey)
	if err != nil {
		return parsedConsKeyRotation{}, fmt.Errorf("invalid old pubkey: %w", err)
	}
	newKey, err := parseConsPubKey(e.NewPubKey)
	if err != nil {
		return parsedConsKeyRotation{}, fmt.Errorf("invalid new pubkey: %w", err)
	}
	if bytes.Equal(oldKey.Bytes(), newKey.Bytes()) {
		return parsedConsKeyRotation{}, fmt.Errorf("old and new pubkeys are identical for operator %s", e.Operator)
	}
	return parsedConsKeyRotation{Operator: operator, OldPubKey: oldKey, NewPubKey: newKey}, nil
}

func parseConsPubKey(b64 string) (cryptotypes.PubKey, error) {
	bz, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, fmt.Errorf("not base64: %w", err)
	}
	if len(bz) != ed25519.PubKeySize {
		return nil, fmt.Errorf("length %d, want %d", len(bz), ed25519.PubKeySize)
	}
	return &ed25519.PubKey{Key: bz}, nil
}

type appliedConsKeyRotation struct {
	Operator             sdk.ValAddress
	OldPubKey, NewPubKey cryptotypes.PubKey
	WasInSet             bool               // had LastValidatorPower when the handler ran
	SquatterPlaceholder  cryptotypes.PubKey // nil when there was no squatter
	SquatterWasInSet     bool
}

// mergeConsKeyRotationUpdates rewrites staking's updates for the upgrade block. powerOf returns the
// operator's LastValidatorPower and whether it has one.
//
// Staking emits nothing for a same-power key swap, and names a validator leaving the set by its
// current key, which for a rotated validator or an evicted squatter CometBFT has never seen.
func mergeConsKeyRotationUpdates(updates []abci.ValidatorUpdate, applied []appliedConsKeyRotation,
	powerOf func(sdk.ValAddress) (int64, bool)) ([]abci.ValidatorUpdate, error) {
	type rotationKeys struct {
		oldPk, newPk, placeholder cmtprotocrypto.PublicKey
		hasPlaceholder            bool
	}
	keys := make([]rotationKeys, len(applied))
	for i, a := range applied {
		var err error
		if keys[i].oldPk, err = cryptocodec.ToCmtProtoPublicKey(a.OldPubKey); err != nil {
			return nil, fmt.Errorf("validator %s old pubkey: %w", a.Operator, err)
		}
		if keys[i].newPk, err = cryptocodec.ToCmtProtoPublicKey(a.NewPubKey); err != nil {
			return nil, fmt.Errorf("validator %s new pubkey: %w", a.Operator, err)
		}
		if a.SquatterPlaceholder != nil {
			if keys[i].placeholder, err = cryptocodec.ToCmtProtoPublicKey(a.SquatterPlaceholder); err != nil {
				return nil, fmt.Errorf("validator %s squatter placeholder pubkey: %w", a.Operator, err)
			}
			keys[i].hasPlaceholder = true
		}
	}

	stakingNew := make([]*abci.ValidatorUpdate, len(applied))
	rv := make([]abci.ValidatorUpdate, 0, len(updates)+2*len(applied))
	for _, u := range updates {
		claimed := false
		for i, k := range keys {
			switch {
			case u.PubKey.Equal(k.newPk):
				stakingNew[i] = &u
				claimed = true
			// CometBFT never had the placeholder.
			case k.hasPlaceholder && u.PubKey.Equal(k.placeholder):
				claimed = true
			// No validator holds the old key, so staking cannot name it; dropped anyway since {old, 0} is appended.
			case applied[i].WasInSet && u.PubKey.Equal(k.oldPk):
				claimed = true
			}
		}
		if !claimed {
			rv = append(rv, u)
		}
	}

	for i, a := range applied {
		if a.WasInSet {
			rv = append(rv, abci.ValidatorUpdate{PubKey: keys[i].oldPk, Power: 0})
		}
		// CometBFT rejects zeroing a key it does not have, and it has the new key only if the squatter held it in the set.
		power, send := int64(0), a.SquatterWasInSet
		switch su := stakingNew[i]; {
		case su != nil:
			power = su.Power
			send = send || su.Power > 0
		case a.WasInSet:
			if p, ok := powerOf(a.Operator); ok && p > 0 {
				power, send = p, true
			}
		}
		if send {
			rv = append(rv, abci.ValidatorUpdate{PubKey: keys[i].newPk, Power: power})
		}
	}
	return rv, nil
}

// rotatedValidatorUpdates returns updates rewritten for the rotations applied in this block, or
// updates unchanged in any other block.
func rotatedValidatorUpdates(ctx sdk.Context, app *App, updates []abci.ValidatorUpdate) ([]abci.ValidatorUpdate, error) {
	if len(app.consKeyRotationsApplied) == 0 || ctx.BlockHeight() != app.consKeyRotationsHeight {
		return updates, nil
	}
	var powerErr error
	powerOf := func(op sdk.ValAddress) (int64, bool) {
		p, pErr := app.StakingKeeper.GetLastValidatorPower(ctx, op)
		if pErr != nil {
			powerErr = errors.Join(powerErr, fmt.Errorf("could not get last validator power of %s: %w", op, pErr))
		}
		return p, pErr == nil && p > 0
	}
	rv, err := mergeConsKeyRotationUpdates(updates, app.consKeyRotationsApplied, powerOf)
	if err = errors.Join(err, powerErr); err != nil {
		return nil, err
	}
	return rv, nil
}

// rotateConsensusKeys applies the entries for ctx.ChainID() from table and records the result on app.
// Bad entries are logged and skipped; it never returns an error or panics.
func rotateConsensusKeys(ctx sdk.Context, app *App, table map[string][]consKeyRotation) {
	app.consKeyRotationsApplied = nil
	app.consKeyRotationsHeight = ctx.BlockHeight()

	entries := table[ctx.ChainID()]
	if len(entries) == 0 {
		ctx.Logger().Info("No consensus keys to rotate.")
		return
	}
	ctx.Logger().Info(fmt.Sprintf("Rotating consensus keys: %d entries.", len(entries)))
	checkEvidenceMaxAge(ctx, app)

	parsed, errs := parseConsKeyRotations(entries, sdk.GetConfig().GetBech32ValidatorAddrPrefix())
	for _, err := range errs {
		ctx.Logger().Error(fmt.Sprintf("Skipping consensus key rotation %v.", err))
	}

	for _, r := range parsed {
		if applied, ok := rotateConsensusKey(ctx, app, r); ok {
			app.consKeyRotationsApplied = append(app.consKeyRotationsApplied, applied)
		}
	}
	ctx.Logger().Info(fmt.Sprintf("Rotated %d of %d consensus keys.", len(app.consKeyRotationsApplied), len(entries)))
}

// checkEvidenceMaxAge logs the evidence age limits and an error if evidence can outlive a removed validator's
// old-key alias. A rotated validator can be fully removed after the unbonding time, and evidence for an
// alias that no longer resolves makes BeginBlock error. Evidence is stale only once both its age in time
// and its age in blocks exceed their limits, so MaxAgeNumBlocks matters as much as MaxAgeDuration.
func checkEvidenceMaxAge(ctx sdk.Context, app *App) {
	cp, err := app.ConsensusParamsKeeper.ParamsStore.Get(ctx)
	if err != nil {
		ctx.Logger().Error(fmt.Sprintf("Could not get consensus params to check evidence max age: %v.", err))
		return
	}
	if cp.Evidence == nil {
		return
	}
	unbonding, err := app.StakingKeeper.UnbondingTime(ctx)
	if err != nil {
		ctx.Logger().Error(fmt.Sprintf("Could not get unbonding time to check evidence max age: %v.", err))
		return
	}
	ctx.Logger().Info(fmt.Sprintf("Consensus key rotation: evidence max age duration %s, evidence max age blocks %d, unbonding time %s. "+
		"The operator must confirm that both evidence limits elapse before a rotated validator could be removed.",
		cp.Evidence.MaxAgeDuration, cp.Evidence.MaxAgeNumBlocks, unbonding))
	if cp.Evidence.MaxAgeDuration >= unbonding {
		ctx.Logger().Error(fmt.Sprintf("Consensus key rotation: evidence max age duration %s is not shorter than unbonding time %s; "+
			"old consensus address aliases may dangle while evidence for them is still valid.",
			cp.Evidence.MaxAgeDuration, unbonding))
	}
}

// rotateConsensusKey checks and applies one entry, writing nothing unless all of it succeeds.
func rotateConsensusKey(ctx sdk.Context, app *App, r parsedConsKeyRotation) (appliedConsKeyRotation, bool) {
	op := r.Operator
	oldAddr, newAddr := sdk.ConsAddress(r.OldPubKey.Address()), sdk.ConsAddress(r.NewPubKey.Address())
	skip := func(format string, args ...interface{}) (appliedConsKeyRotation, bool) {
		ctx.Logger().Error(fmt.Sprintf("Skipping consensus key rotation for validator %s: %s.", op, fmt.Sprintf(format, args...)))
		return appliedConsKeyRotation{}, false
	}

	val, err := app.StakingKeeper.GetValidator(ctx, op)
	if err != nil {
		return skip("could not get validator: %v", err)
	}
	curPk, err := val.ConsPubKey()
	if err != nil {
		return skip("could not get current consensus pubkey: %v", err)
	}
	if curPk.Equals(r.NewPubKey) {
		ctx.Logger().Info(fmt.Sprintf("Validator %s already uses consensus address %s, nothing to rotate.", op, newAddr))
		return appliedConsKeyRotation{}, false
	}
	if !curPk.Equals(r.OldPubKey) {
		return skip("current consensus address %s is not the old address %s", sdk.ConsAddress(curPk.Address()), oldAddr)
	}

	var squatter *stakingtypes.Validator
	holder, err := app.StakingKeeper.GetValidatorByConsAddr(ctx, newAddr)
	switch {
	case err == nil && holder.OperatorAddress != val.OperatorAddress:
		holderPk, pkErr := holder.ConsPubKey()
		if pkErr != nil {
			return skip("could not get consensus pubkey of validator %s at new consensus address %s: %v", holder.OperatorAddress, newAddr, pkErr)
		}
		// An index entry left as an earlier rotation's old-address alias is not a squatter.
		if !holderPk.Equals(r.NewPubKey) {
			return skip("new consensus address %s is an alias of validator %s", newAddr, holder.OperatorAddress)
		}
		squatter = &holder
	case err != nil && !errors.Is(err, stakingtypes.ErrNoValidatorFound):
		return skip("could not look up new consensus address %s: %v", newAddr, err)
	}

	power, err := app.StakingKeeper.GetLastValidatorPower(ctx, op)
	if err != nil {
		return skip("could not get last validator power: %v", err)
	}

	applied := appliedConsKeyRotation{
		Operator:  op,
		OldPubKey: r.OldPubKey,
		NewPubKey: r.NewPubKey,
		WasInSet:  power > 0,
	}
	cacheCtx, write := ctx.CacheContext()
	if squatter != nil {
		applied.SquatterPlaceholder, applied.SquatterWasInSet, err = evictConsKeySquatter(cacheCtx, app, *squatter, r.NewPubKey)
		if err != nil {
			return skip("could not evict validator %s from new consensus address %s: %v", squatter.OperatorAddress, newAddr, err)
		}
	}
	if err = applyConsKeyRotation(cacheCtx, app, val, r); err != nil {
		return skip("%v", err)
	}
	write()

	if squatter != nil {
		ctx.Logger().Error(fmt.Sprintf("Evicted validator %s from consensus address %s, the new address of validator %s; it is jailed for good.",
			squatter.OperatorAddress, newAddr, op))
	}
	ctx.Logger().Info(fmt.Sprintf("Rotated consensus key of validator %s from %s to %s.", op, oldAddr, newAddr))
	return applied, true
}

// squatterPlaceholderPubKey is sha256("provenance/cons-key-rotation/squatter/" || operator || counter as 8 big-endian bytes)
// as an ed25519 pubkey. Nobody holds its private key, but anyone can register it as a validator's pubkey.
func squatterPlaceholderPubKey(operator sdk.ValAddress, counter uint64) cryptotypes.PubKey {
	msg := append([]byte("provenance/cons-key-rotation/squatter/"), operator...)
	msg = binary.BigEndian.AppendUint64(msg, counter)
	h := sha256.Sum256(msg)
	return &ed25519.PubKey{Key: h[:]}
}

// freeSquatterPlaceholder returns the first placeholder for operator whose address holds no staking index
// entry, pubkey relation or signing info. Placeholders are public, so one may be registered in advance, and
// overwriting another validator's index entry makes BeginBlock error once that validator is removed.
func freeSquatterPlaceholder(ctx sdk.Context, app *App, operator sdk.ValAddress) (cryptotypes.PubKey, error) {
	slashingStore := ctx.KVStore(app.GetKey(slashingtypes.StoreKey))
	for counter := uint64(0); ; counter++ {
		pk := squatterPlaceholderPubKey(operator, counter)
		addr := sdk.ConsAddress(pk.Address())
		_, err := app.StakingKeeper.GetValidatorByConsAddr(ctx, addr)
		switch {
		case err == nil:
			continue
		case !errors.Is(err, stakingtypes.ErrNoValidatorFound):
			return nil, fmt.Errorf("could not look up placeholder address %s: %w", addr, err)
		}
		// Direct reads: the keeper's GetPubkey reports a missing relation with an untyped error.
		if slashingStore.Has(slashingtypes.AddrPubkeyRelationKey(addr)) || slashingStore.Has(slashingtypes.ValidatorSigningInfoKey(addr)) {
			continue
		}
		return pk, nil
	}
}

// evictConsKeySquatter moves squatter off newPk. The squatter is jailed and moved to a free placeholder key with tombstoned signing info, so it can
// never unjail. Its state at newPk's address is left for the rotation to overwrite.
func evictConsKeySquatter(ctx sdk.Context, app *App, squatter stakingtypes.Validator, newPk cryptotypes.PubKey) (placeholder cryptotypes.PubKey, wasInSet bool, err error) {
	op, err := sdk.ValAddressFromBech32(squatter.OperatorAddress)
	if err != nil {
		return nil, false, fmt.Errorf("invalid squatter operator %q: %w", squatter.OperatorAddress, err)
	}
	power, err := app.StakingKeeper.GetLastValidatorPower(ctx, op)
	if err != nil {
		return nil, false, fmt.Errorf("could not get squatter's last validator power: %w", err)
	}
	if placeholder, err = freeSquatterPlaceholder(ctx, app, op); err != nil {
		return nil, false, err
	}

	if !squatter.Jailed {
		// Jail finds the validator through the index at newPk, so it must run before the key swap.
		if err = app.StakingKeeper.Jail(ctx, sdk.ConsAddress(newPk.Address())); err != nil {
			return nil, false, fmt.Errorf("could not jail squatter: %w", err)
		}
		if squatter, err = app.StakingKeeper.GetValidator(ctx, op); err != nil {
			return nil, false, fmt.Errorf("could not get squatter after jailing: %w", err)
		}
	}

	pkAny, err := codectypes.NewAnyWithValue(placeholder)
	if err != nil {
		return nil, false, fmt.Errorf("could not pack placeholder pubkey: %w", err)
	}
	squatter.ConsensusPubkey = pkAny
	if err = app.StakingKeeper.SetValidator(ctx, squatter); err != nil {
		return nil, false, fmt.Errorf("could not set squatter: %w", err)
	}
	if err = app.StakingKeeper.SetValidatorByConsAddr(ctx, squatter); err != nil {
		return nil, false, fmt.Errorf("could not index placeholder address: %w", err)
	}

	placeholderAddr := sdk.ConsAddress(placeholder.Address())
	info := slashingtypes.NewValidatorSigningInfo(placeholderAddr, ctx.BlockHeight(), 0, evidencetypes.DoubleSignJailEndTime, true, 0)
	if err = app.SlashingKeeper.SetValidatorSigningInfo(ctx, placeholderAddr, info); err != nil {
		return nil, false, fmt.Errorf("could not set placeholder signing info: %w", err)
	}
	return placeholder, power > 0, nil
}

// applyConsKeyRotation rewrites staking and slashing state for one validator.
// The old address keeps its staking index entry and gets a fresh signing info but no
// pubkey relation: votes for it still resolve, and evidence for it is ignored, never slashed.
func applyConsKeyRotation(ctx sdk.Context, app *App, val stakingtypes.Validator, r parsedConsKeyRotation) error {
	oldAddr, newAddr := sdk.ConsAddress(r.OldPubKey.Address()), sdk.ConsAddress(r.NewPubKey.Address())

	pkAny, err := codectypes.NewAnyWithValue(r.NewPubKey)
	if err != nil {
		return fmt.Errorf("could not pack new pubkey: %w", err)
	}
	val.ConsensusPubkey = pkAny
	if err = app.StakingKeeper.SetValidator(ctx, val); err != nil {
		return fmt.Errorf("could not set validator: %w", err)
	}
	if err = app.StakingKeeper.SetValidatorByConsAddr(ctx, val); err != nil {
		return fmt.Errorf("could not index new consensus address: %w", err)
	}

	if err = app.SlashingKeeper.AddPubkey(ctx, r.NewPubKey); err != nil {
		return fmt.Errorf("could not add new pubkey relation: %w", err)
	}
	oldInfo, err := app.SlashingKeeper.GetValidatorSigningInfo(ctx, oldAddr)
	jailedUntil := oldInfo.JailedUntil
	switch {
	case errors.Is(err, slashingtypes.ErrNoSigningInfoFound):
		jailedUntil = time.Unix(0, 0).UTC()
	case err != nil:
		return fmt.Errorf("could not get old signing info: %w", err)
	case oldInfo.Tombstoned:
		// State cannot tell why a mapped validator was tombstoned; all are forgiven so the operator can MsgUnjail.
		jailedUntil = ctx.BlockTime()
	}
	if err = app.SlashingKeeper.DeleteMissedBlockBitmap(ctx, newAddr); err != nil {
		return fmt.Errorf("could not delete new missed block bitmap: %w", err)
	}
	newInfo := slashingtypes.NewValidatorSigningInfo(newAddr, ctx.BlockHeight(), 0, jailedUntil, false, 0)
	if err = app.SlashingKeeper.SetValidatorSigningInfo(ctx, newAddr, newInfo); err != nil {
		return fmt.Errorf("could not set new signing info: %w", err)
	}
	// Votes for the old address arrive through H+2; a fresh start height keeps the stub under the downtime threshold.
	// Not tombstoned: once this validator is removed the old key can be registered again, and bonding
	// reuses this info, so a tombstone would make that validator's equivocations unpunishable.
	stub := slashingtypes.NewValidatorSigningInfo(oldAddr, ctx.BlockHeight(), 0, time.Unix(0, 0).UTC(), false, 0)
	if err = app.SlashingKeeper.SetValidatorSigningInfo(ctx, oldAddr, stub); err != nil {
		return fmt.Errorf("could not set old signing info stub: %w", err)
	}
	if err = app.SlashingKeeper.DeleteMissedBlockBitmap(ctx, oldAddr); err != nil {
		return fmt.Errorf("could not delete old missed block bitmap: %w", err)
	}
	// The keeper's delete is unexported.
	ctx.KVStore(app.GetKey(slashingtypes.StoreKey)).Delete(slashingtypes.AddrPubkeyRelationKey(oldAddr))

	ctx.EventManager().EmitEvent(sdk.NewEvent("consensus_key_rotated",
		sdk.NewAttribute("operator", r.Operator.String()),
		sdk.NewAttribute("old_address", oldAddr.String()),
		sdk.NewAttribute("new_address", newAddr.String()),
	))
	return nil
}
