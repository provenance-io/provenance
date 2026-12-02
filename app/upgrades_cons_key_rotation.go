package app

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/crypto/keys/ed25519"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	slashingtypes "github.com/cosmos/cosmos-sdk/x/slashing/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
)

// consKeyRotation is one table entry. Pubkeys are base64 ed25519, as in `provenanced tendermint show-validator`.
type consKeyRotation struct {
	Operator  string // valoper bech32
	OldPubKey string
	NewPubKey string
}

// consKeyRotations is keyed by chain id.
var consKeyRotations = map[string][]consKeyRotation{}

type parsedConsKeyRotation struct {
	Operator             sdk.ValAddress
	OldPubKey, NewPubKey cryptotypes.PubKey
}

// parseConsKeyRotations returns the usable entries and one error per rejected entry.
// Entries sharing an operator or a pubkey (in any role) are all rejected, since the
// intended rotation is ambiguous. Never panics on bad input.
func parseConsKeyRotations(entries []consKeyRotation) ([]parsedConsKeyRotation, []error) {
	type result struct {
		parsed parsedConsKeyRotation
		err    error
	}
	results := make([]result, len(entries))
	// Counted on decoded values: base64 and bech32 both have several spellings of one value.
	operatorCount := map[string]int{}
	keyCount := map[string]int{}
	for i, e := range entries {
		p, err := parseConsKeyRotation(e)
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

func parseConsKeyRotation(e consKeyRotation) (parsedConsKeyRotation, error) {
	operator, err := sdk.ValAddressFromBech32(e.Operator)
	if err != nil {
		return parsedConsKeyRotation{}, fmt.Errorf("invalid operator %q: %w", e.Operator, err)
	}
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

// rotateConsensusKeys applies the entries for ctx.ChainID() from table and records the result on app.
// Bad entries are logged and skipped; it never returns an error or panics.
func rotateConsensusKeys(ctx sdk.Context, app *App, table map[string][]consKeyRotation) {
	app.consKeyRotationsApplied = nil
	app.consKeyRotationsHeight = ctx.BlockHeight()

	entries := table[ctx.ChainID()]
	if len(entries) == 0 {
		return
	}
	ctx.Logger().Info(fmt.Sprintf("Rotating consensus keys: %d entries.", len(entries)))
	checkEvidenceMaxAge(ctx, app)

	parsed, errs := parseConsKeyRotations(entries)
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

// checkEvidenceMaxAge logs an error if evidence can outlive a removed validator's old-key alias.
// A rotated validator can be fully removed after the unbonding time, and evidence for an
// alias that no longer resolves makes BeginBlock error.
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
	if cp.Evidence.MaxAgeDuration >= unbonding {
		ctx.Logger().Error(fmt.Sprintf("Consensus key rotation: evidence max age duration %s is not shorter than unbonding time %s "+
			"(evidence max age blocks %d, check it too); old consensus address aliases may dangle while evidence for them is still valid.",
			cp.Evidence.MaxAgeDuration, unbonding, cp.Evidence.MaxAgeNumBlocks))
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

	holder, err := app.StakingKeeper.GetValidatorByConsAddr(ctx, newAddr)
	switch {
	case err == nil && holder.OperatorAddress != val.OperatorAddress:
		return skip("new consensus address %s is already used by validator %s", newAddr, holder.OperatorAddress)
	case err != nil && !errors.Is(err, stakingtypes.ErrNoValidatorFound):
		return skip("could not look up new consensus address %s: %v", newAddr, err)
	}

	power, err := app.StakingKeeper.GetLastValidatorPower(ctx, op)
	if err != nil {
		return skip("could not get last validator power: %v", err)
	}

	cacheCtx, write := ctx.CacheContext()
	if err = applyConsKeyRotation(cacheCtx, app, val, r); err != nil {
		return skip("%v", err)
	}
	write()

	ctx.Logger().Info(fmt.Sprintf("Rotated consensus key of validator %s from %s to %s.", op, oldAddr, newAddr))
	return appliedConsKeyRotation{
		Operator:  op,
		OldPubKey: r.OldPubKey,
		NewPubKey: r.NewPubKey,
		WasInSet:  power > 0,
	}, true
}

// applyConsKeyRotation rewrites staking and slashing state for one validator.
// The old address keeps its staking index entry and gets a tombstoned signing info but no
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
		// State cannot tell a leak-caused tombstone from any other; all are forgiven so the operator can MsgUnjail.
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
	stub := slashingtypes.NewValidatorSigningInfo(oldAddr, ctx.BlockHeight(), 0, time.Unix(0, 0).UTC(), true, 0)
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
