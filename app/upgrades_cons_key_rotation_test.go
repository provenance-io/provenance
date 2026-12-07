package app

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	abci "github.com/cometbft/cometbft/abci/types"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	cmttypes "github.com/cometbft/cometbft/types"

	"cosmossdk.io/math"
	upgradetypes "cosmossdk.io/x/upgrade/types"

	cryptocodec "github.com/cosmos/cosmos-sdk/crypto/codec"
	"github.com/cosmos/cosmos-sdk/crypto/keys/ed25519"
	kmultisig "github.com/cosmos/cosmos-sdk/crypto/keys/multisig"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/bech32"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	"github.com/cosmos/cosmos-sdk/x/bank/testutil"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	slashingtypes "github.com/cosmos/cosmos-sdk/x/slashing/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	"github.com/provenance-io/provenance/internal/pioconfig"
)

const consKeyRotationTestChainID = "cons-key-rotation-test"

type ConsKeyRotationTestSuite struct {
	suite.Suite

	app *App
	ctx sdk.Context

	logBuffer bytes.Buffer
}

func TestConsKeyRotationTestSuite(t *testing.T) {
	suite.Run(t, new(ConsKeyRotationTestSuite))
}

func (s *ConsKeyRotationTestSuite) SetupTest() {
	defer SetLoggerMaker(SetLoggerMaker(BufferedInfoLoggerMaker(&s.logBuffer)))
	s.app = Setup(s.T())
	s.logBuffer.Reset()
	s.ctx = s.app.BaseApp.NewContextLegacy(false, cmtproto.Header{
		ChainID: consKeyRotationTestChainID,
		Height:  10,
		Time:    time.Now().UTC(),
	})
	// The test genesis sets evidence max age equal to the unbonding time, which trips the evidence age check.
	s.setEvidenceMaxAge(48*time.Hour, 100)
}

func (s *ConsKeyRotationTestSuite) setEvidenceMaxAge(d time.Duration, blocks int64) {
	cp, err := s.app.ConsensusParamsKeeper.ParamsStore.Get(s.ctx)
	s.Require().NoError(err, "get consensus params")
	s.Require().NotNil(cp.Evidence, "evidence params")
	cp.Evidence.MaxAgeDuration = d
	cp.Evidence.MaxAgeNumBlocks = blocks
	s.Require().NoError(s.app.ConsensusParamsKeeper.ParamsStore.Set(s.ctx, cp), "set consensus params")
}

// createBondedValidator creates a validator with a fresh ed25519 consensus key and bonds it.
func (s *ConsKeyRotationTestSuite) createBondedValidator(power int64) (stakingtypes.Validator, *ed25519.PrivKey) {
	return s.createBondedValidatorWithKey(power, ed25519.GenPrivKey())
}

func (s *ConsKeyRotationTestSuite) createBondedValidatorWithKey(power int64, consKey *ed25519.PrivKey) (stakingtypes.Validator, *ed25519.PrivKey) {
	val, consKey := s.createUnbondedValidatorWithKey(power, consKey)
	sk := s.app.StakingKeeper
	valAddr := s.GetOperator(val)

	_, err := sk.ApplyAndReturnValidatorSetUpdates(s.ctx)
	s.Require().NoError(err, "ApplyAndReturnValidatorSetUpdates")

	val, err = sk.GetValidator(s.ctx, valAddr)
	s.Require().NoError(err, "GetValidator after bonding")
	s.Require().True(val.IsBonded(), "validator is bonded")
	consAddr := sdk.ConsAddress(consKey.PubKey().Address())
	s.Require().True(s.app.SlashingKeeper.HasValidatorSigningInfo(s.ctx, consAddr), "signing info exists")
	_, err = s.app.SlashingKeeper.GetPubkey(s.ctx, consKey.PubKey().Address())
	s.Require().NoError(err, "pubkey relation exists")
	return val, consKey
}

// createUnbondedValidator creates a validator that has never been bonded, so it has no signing info.
// Its only delegation is the operator's self-delegation, which is what MsgUnjail checks.
func (s *ConsKeyRotationTestSuite) createUnbondedValidator(power int64) (stakingtypes.Validator, *ed25519.PrivKey) {
	return s.createUnbondedValidatorWithKey(power, ed25519.GenPrivKey())
}

func (s *ConsKeyRotationTestSuite) createUnbondedValidatorWithKey(power int64, consKey *ed25519.PrivKey) (stakingtypes.Validator, *ed25519.PrivKey) {
	return s.createUnbondedValidatorWithPubKey(power, consKey.PubKey()), consKey
}

func (s *ConsKeyRotationTestSuite) createUnbondedValidatorWithPubKey(power int64, consPk cryptotypes.PubKey) stakingtypes.Validator {
	sk := s.app.StakingKeeper
	valAddr := sdk.ValAddress(secp256k1.GenPrivKey().PubKey().Address())

	val, err := stakingtypes.NewValidator(valAddr.String(), consPk, stakingtypes.NewDescription(valAddr.String(), "", "", "", ""))
	s.Require().NoError(err, "NewValidator")
	s.Require().NoError(sk.SetValidator(s.ctx, val), "SetValidator")
	s.Require().NoError(sk.SetValidatorByConsAddr(s.ctx, val), "SetValidatorByConsAddr")
	s.Require().NoError(sk.SetNewValidatorByPowerIndex(s.ctx, val), "SetNewValidatorByPowerIndex")
	s.Require().NoError(sk.Hooks().AfterValidatorCreated(s.ctx, valAddr), "AfterValidatorCreated")

	bondDenom, err := sk.BondDenom(s.ctx)
	s.Require().NoError(err, "BondDenom")
	tokens := sk.TokensFromConsensusPower(s.ctx, power)
	delAddr := sdk.AccAddress(valAddr)
	s.Require().NoError(testutil.FundAccount(s.ctx, s.app.BankKeeper, delAddr, sdk.NewCoins(sdk.NewCoin(bondDenom, tokens))), "FundAccount")
	_, err = sk.Delegate(s.ctx, delAddr, tokens, stakingtypes.Unbonded, val, true)
	s.Require().NoError(err, "Delegate")

	val, err = sk.GetValidator(s.ctx, valAddr)
	s.Require().NoError(err, "GetValidator after delegating")
	return val
}

func b64Key(pk cryptotypes.PubKey) string {
	return base64.StdEncoding.EncodeToString(pk.Bytes())
}

func newConsPubKey() cryptotypes.PubKey {
	return ed25519.GenPrivKey().PubKey()
}

func consAddrOf(pk cryptotypes.PubKey) sdk.ConsAddress {
	return sdk.ConsAddress(pk.Address())
}

func (s *ConsKeyRotationTestSuite) rotate(table map[string][]consKeyRotation) string {
	s.logBuffer.Reset()
	s.Require().NotPanics(func() { rotateConsensusKeys(s.ctx, s.app, table) }, "rotateConsensusKeys")
	out := s.logBuffer.String()
	s.T().Cleanup(func() {
		if s.T().Failed() {
			s.T().Logf("rotateConsensusKeys log output:\n%s", out)
		}
	})
	return out
}

func (s *ConsKeyRotationTestSuite) rotatedEvents() []sdk.Event {
	var rv []sdk.Event
	for _, ev := range s.ctx.EventManager().Events() {
		if ev.Type == "consensus_key_rotated" {
			rv = append(rv, ev)
		}
	}
	return rv
}

// consKeyState is the state a rotation of one validator may touch.
type consKeyState struct {
	Validator              *stakingtypes.Validator
	OldIndexed, NewIndexed string
	OldPubkey, NewPubkey   bool
	OldInfo, NewInfo       *slashingtypes.ValidatorSigningInfo
	OldMissed, NewMissed   int
}

func (s *ConsKeyRotationTestSuite) snapshot(op sdk.ValAddress, oldPk, newPk cryptotypes.PubKey) consKeyState {
	var st consKeyState
	if v, err := s.app.StakingKeeper.GetValidator(s.ctx, op); err == nil {
		st.Validator = &v
	}
	indexed := func(pk cryptotypes.PubKey) string {
		v, err := s.app.StakingKeeper.GetValidatorByConsAddr(s.ctx, consAddrOf(pk))
		if err != nil {
			return ""
		}
		return v.OperatorAddress
	}
	hasPubkey := func(pk cryptotypes.PubKey) bool {
		_, err := s.app.SlashingKeeper.GetPubkey(s.ctx, pk.Address())
		return err == nil
	}
	info := func(pk cryptotypes.PubKey) *slashingtypes.ValidatorSigningInfo {
		i, err := s.app.SlashingKeeper.GetValidatorSigningInfo(s.ctx, consAddrOf(pk))
		if err != nil {
			return nil
		}
		return &i
	}
	missed := func(pk cryptotypes.PubKey) int {
		m, err := s.app.SlashingKeeper.GetValidatorMissedBlocks(s.ctx, consAddrOf(pk))
		s.Require().NoError(err, "GetValidatorMissedBlocks")
		return len(m)
	}
	st.OldIndexed, st.NewIndexed = indexed(oldPk), indexed(newPk)
	st.OldPubkey, st.NewPubkey = hasPubkey(oldPk), hasPubkey(newPk)
	st.OldInfo, st.NewInfo = info(oldPk), info(newPk)
	st.OldMissed, st.NewMissed = missed(oldPk), missed(newPk)
	return st
}

func (s *ConsKeyRotationTestSuite) TestRotate_HappyPath() {
	val, oldPriv := s.createBondedValidator(10)
	op := s.GetOperator(val)
	oldPk, newPk := oldPriv.PubKey(), newConsPubKey()
	oldAddr, newAddr := consAddrOf(oldPk), consAddrOf(newPk)

	jailedUntil := time.Unix(1_700_000_000, 0).UTC()
	oldInfo, err := s.app.SlashingKeeper.GetValidatorSigningInfo(s.ctx, oldAddr)
	s.Require().NoError(err, "old signing info")
	oldInfo.IndexOffset = 7
	oldInfo.MissedBlocksCounter = 3
	oldInfo.JailedUntil = jailedUntil
	s.Require().NoError(s.app.SlashingKeeper.SetValidatorSigningInfo(s.ctx, oldAddr, oldInfo))
	_, err = s.app.StakingKeeper.ApplyAndReturnValidatorSetUpdates(s.ctx)
	s.Require().NoError(err, "ApplyAndReturnValidatorSetUpdates")
	s.Require().NoError(s.app.SlashingKeeper.SetMissedBlockBitmapValue(s.ctx, oldAddr, 2, true))
	s.Require().NoError(s.app.SlashingKeeper.SetMissedBlockBitmapValue(s.ctx, oldAddr, 5, true))
	s.Require().NoError(s.app.SlashingKeeper.SetMissedBlockBitmapValue(s.ctx, newAddr, 4, true))

	s.ctx = s.ctx.WithBlockHeight(100)
	logOut := s.rotate(map[string][]consKeyRotation{
		consKeyRotationTestChainID: {{Operator: op.String(), OldPubKey: b64Key(oldPk), NewPubKey: b64Key(newPk)}},
	})

	applied := s.assertRotated(val, oldPk, newPk, jailedUntil)
	s.Assert().Nil(applied.SquatterPlaceholder, "applied SquatterPlaceholder")
	s.Assert().Contains(logOut, op.String(), "log names operator")
	s.Assert().Contains(logOut, oldAddr.String(), "log names old address")
	s.Assert().Contains(logOut, newAddr.String(), "log names new address")
	s.Assert().NotContains(logOut, "ERR", "log has no errors")
}

// assertRotated checks the state after rotating val, a bonded validator, from oldPk to newPk at height 100,
// and returns the applied entry.
func (s *ConsKeyRotationTestSuite) assertRotated(val stakingtypes.Validator, oldPk, newPk cryptotypes.PubKey, jailedUntil time.Time) appliedConsKeyRotation {
	op := s.GetOperator(val)
	oldAddr, newAddr := consAddrOf(oldPk), consAddrOf(newPk)

	after, err := s.app.StakingKeeper.GetValidator(s.ctx, op)
	s.Require().NoError(err, "GetValidator after rotation")
	curPk, err := after.ConsPubKey()
	s.Require().NoError(err, "ConsPubKey")
	s.Assert().True(curPk.Equals(newPk), "validator consensus pubkey is the new key")

	for name, addr := range map[string]sdk.ConsAddress{"new": newAddr, "old": oldAddr} {
		got, err := s.app.StakingKeeper.GetValidatorByConsAddr(s.ctx, addr)
		if s.Assert().NoError(err, "GetValidatorByConsAddr(%s)", name) {
			s.Assert().Equal(op.String(), got.OperatorAddress, "GetValidatorByConsAddr(%s)", name)
		}
	}

	_, err = s.app.SlashingKeeper.GetPubkey(s.ctx, newPk.Address())
	s.Assert().NoError(err, "GetPubkey(new)")
	_, err = s.app.SlashingKeeper.GetPubkey(s.ctx, oldPk.Address())
	s.Assert().Error(err, "GetPubkey(old)")

	newInfo, err := s.app.SlashingKeeper.GetValidatorSigningInfo(s.ctx, newAddr)
	if s.Assert().NoError(err, "signing info at new") {
		s.Assert().Equal(newAddr.String(), newInfo.Address, "new info Address")
		s.Assert().Equal(int64(100), newInfo.StartHeight, "new info StartHeight")
		s.Assert().Zero(newInfo.IndexOffset, "new info IndexOffset")
		s.Assert().Zero(newInfo.MissedBlocksCounter, "new info MissedBlocksCounter")
		s.Assert().False(newInfo.Tombstoned, "new info Tombstoned")
		s.Assert().True(jailedUntil.Equal(newInfo.JailedUntil), "new info JailedUntil: %s", newInfo.JailedUntil)
	}
	stub, err := s.app.SlashingKeeper.GetValidatorSigningInfo(s.ctx, oldAddr)
	if s.Assert().NoError(err, "signing info at old") {
		s.Assert().False(stub.Tombstoned, "old info Tombstoned")
		s.Assert().Equal(int64(100), stub.StartHeight, "old info StartHeight")
		s.Assert().Zero(stub.IndexOffset, "old info IndexOffset")
		s.Assert().Zero(stub.MissedBlocksCounter, "old info MissedBlocksCounter")
	}
	missed, err := s.app.SlashingKeeper.GetValidatorMissedBlocks(s.ctx, oldAddr)
	s.Require().NoError(err, "GetValidatorMissedBlocks(old)")
	s.Assert().Empty(missed, "missed blocks at old")
	missedNew, err := s.app.SlashingKeeper.GetValidatorMissedBlocks(s.ctx, newAddr)
	s.Require().NoError(err, "GetValidatorMissedBlocks(new)")
	s.Assert().Empty(missedNew, "missed blocks at new")

	s.Assert().Equal(val.Tokens, after.Tokens, "tokens")
	s.Assert().Equal(val.DelegatorShares, after.DelegatorShares, "delegator shares")
	s.Assert().Equal(val.Status, after.Status, "status")
	s.Assert().Equal(val.Jailed, after.Jailed, "jailed")
	s.Assert().Equal(val.Commission, after.Commission, "commission")

	var applied appliedConsKeyRotation
	if s.Assert().Len(s.app.consKeyRotationsApplied, 1, "consKeyRotationsApplied") {
		applied = s.app.consKeyRotationsApplied[0]
		s.Assert().Equal(op, applied.Operator, "applied Operator")
		s.Assert().True(applied.OldPubKey.Equals(oldPk), "applied OldPubKey")
		s.Assert().True(applied.NewPubKey.Equals(newPk), "applied NewPubKey")
		s.Assert().True(applied.WasInSet, "applied WasInSet")
	}
	s.Assert().Equal(int64(100), s.app.consKeyRotationsHeight, "consKeyRotationsHeight")

	events := s.rotatedEvents()
	if s.Assert().Len(events, 1, "consensus_key_rotated events") {
		attrs := map[string]string{}
		for _, a := range events[0].Attributes {
			attrs[a.Key] = a.Value
		}
		s.Assert().Equal(map[string]string{
			"operator":    op.String(),
			"old_address": oldAddr.String(),
			"new_address": newAddr.String(),
		}, attrs, "event attributes")
	}
	return applied
}

// setupSquatter creates a bonded validator to rotate and a second validator registered with its new key.
func (s *ConsKeyRotationTestSuite) setupSquatter(bondSquatter bool) (val stakingtypes.Validator, oldPk, newPk cryptotypes.PubKey, squatterOp sdk.ValAddress) {
	val, oldPriv := s.createBondedValidator(10)
	newPriv := ed25519.GenPrivKey()
	var squatter stakingtypes.Validator
	if bondSquatter {
		squatter, _ = s.createBondedValidatorWithKey(5, newPriv)
	} else {
		squatter, _ = s.createUnbondedValidatorWithKey(5, newPriv)
	}
	squatterOp = s.GetOperator(squatter)
	got, err := s.app.StakingKeeper.GetValidatorByConsAddr(s.ctx, consAddrOf(newPriv.PubKey()))
	s.Require().NoError(err, "GetValidatorByConsAddr(new) before rotation")
	s.Require().Equal(squatterOp.String(), got.OperatorAddress, "squatter indexed at new address before rotation")
	return val, oldPriv.PubKey(), newPriv.PubKey(), squatterOp
}

// assertEvicted checks that the rotation completed and the squatter was moved to its placeholder at wantCounter for good.
func (s *ConsKeyRotationTestSuite) assertEvicted(val stakingtypes.Validator, oldPk, newPk cryptotypes.PubKey, squatterOp sdk.ValAddress, logOut string, wantInSet bool, wantCounter uint64) {
	applied := s.assertRotated(val, oldPk, newPk, time.Unix(0, 0).UTC())

	placeholder := squatterPlaceholderPubKey(squatterOp, wantCounter)
	placeholderAddr := consAddrOf(placeholder)
	squatter, err := s.app.StakingKeeper.GetValidator(s.ctx, squatterOp)
	s.Require().NoError(err, "GetValidator(squatter)")
	s.Assert().True(squatter.Jailed, "squatter Jailed")
	squatterPk, err := squatter.ConsPubKey()
	s.Require().NoError(err, "squatter ConsPubKey")
	s.Assert().True(squatterPk.Equals(placeholder), "squatter consensus pubkey is the placeholder")

	indexed, err := s.app.StakingKeeper.GetValidatorByConsAddr(s.ctx, placeholderAddr)
	if s.Assert().NoError(err, "GetValidatorByConsAddr(placeholder)") {
		s.Assert().Equal(squatterOp.String(), indexed.OperatorAddress, "GetValidatorByConsAddr(placeholder)")
	}
	info, err := s.app.SlashingKeeper.GetValidatorSigningInfo(s.ctx, placeholderAddr)
	if s.Assert().NoError(err, "signing info at placeholder") {
		s.Assert().True(info.Tombstoned, "placeholder info Tombstoned")
	}
	s.Assert().ErrorIs(s.app.SlashingKeeper.Unjail(s.ctx, squatterOp), slashingtypes.ErrValidatorJailed, "Unjail(squatter)")

	if s.Assert().NotNil(applied.SquatterPlaceholder, "applied SquatterPlaceholder") {
		s.Assert().True(applied.SquatterPlaceholder.Equals(placeholder), "applied SquatterPlaceholder")
	}
	s.Assert().Equal(wantInSet, applied.SquatterWasInSet, "applied SquatterWasInSet")

	var evictLine string
	for _, line := range splitLogOutput(logOut) {
		if strings.Contains(line, "ERR") && strings.Contains(line, squatterOp.String()) &&
			strings.Contains(line, consAddrOf(newPk).String()) && strings.Contains(line, s.GetOperator(val).String()) {
			evictLine = line
		}
	}
	s.Assert().NotEmpty(evictLine, "error log naming the squatter, the new address and the mapped operator")
}

func (s *ConsKeyRotationTestSuite) TestSquatter_Unbonded() {
	val, oldPk, newPk, squatterOp := s.setupSquatter(false)

	s.ctx = s.ctx.WithBlockHeight(100)
	logOut := s.rotateOne(s.GetOperator(val), oldPk, newPk)

	s.assertEvicted(val, oldPk, newPk, squatterOp, logOut, false, 0)
}

func (s *ConsKeyRotationTestSuite) TestSquatter_Bonded() {
	val, oldPk, newPk, squatterOp := s.setupSquatter(true)
	s.Require().NoError(s.app.SlashingKeeper.SetMissedBlockBitmapValue(s.ctx, consAddrOf(newPk), 3, true), "squatter missed block")

	s.ctx = s.ctx.WithBlockHeight(100)
	logOut := s.rotateOne(s.GetOperator(val), oldPk, newPk)

	s.assertEvicted(val, oldPk, newPk, squatterOp, logOut, true, 0)

	_, err := s.app.StakingKeeper.EndBlocker(s.ctx)
	s.Require().NoError(err, "EndBlocker")
	squatter, err := s.app.StakingKeeper.GetValidator(s.ctx, squatterOp)
	s.Require().NoError(err, "GetValidator(squatter) after EndBlocker")
	s.Assert().Equal(stakingtypes.Unbonding, squatter.Status, "squatter status after EndBlocker")
}

func (s *ConsKeyRotationTestSuite) TestSquatter_AlreadyJailed() {
	val, oldPk, newPk, squatterOp := s.setupSquatter(true)
	s.Require().NoError(s.app.StakingKeeper.Jail(s.ctx, consAddrOf(newPk)), "Jail(squatter)")

	s.ctx = s.ctx.WithBlockHeight(100)
	logOut := s.rotateOne(s.GetOperator(val), oldPk, newPk)

	s.assertEvicted(val, oldPk, newPk, squatterOp, logOut, true, 0)
}

func (s *ConsKeyRotationTestSuite) TestSquatter_DelegatorCanUndelegate() {
	val, oldPk, newPk, squatterOp := s.setupSquatter(true)
	sk := s.app.StakingKeeper
	bondDenom, err := sk.BondDenom(s.ctx)
	s.Require().NoError(err, "BondDenom")
	tokens := sk.TokensFromConsensusPower(s.ctx, 2)
	delAddr := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
	s.Require().NoError(testutil.FundAccount(s.ctx, s.app.BankKeeper, delAddr, sdk.NewCoins(sdk.NewCoin(bondDenom, tokens))), "FundAccount")
	squatter, err := sk.GetValidator(s.ctx, squatterOp)
	s.Require().NoError(err, "GetValidator(squatter)")
	shares, err := sk.Delegate(s.ctx, delAddr, tokens, stakingtypes.Unbonded, squatter, true)
	s.Require().NoError(err, "Delegate")

	s.ctx = s.ctx.WithBlockHeight(100)
	s.rotateOne(s.GetOperator(val), oldPk, newPk)
	s.Require().Len(s.app.consKeyRotationsApplied, 1, "consKeyRotationsApplied")

	_, amount, err := sk.Undelegate(s.ctx, delAddr, squatterOp, shares)
	s.Require().NoError(err, "Undelegate")
	s.Assert().Equal(tokens, amount, "undelegated amount")
}

func (s *ConsKeyRotationTestSuite) rotateOne(op sdk.ValAddress, oldPk, newPk cryptotypes.PubKey) string {
	return s.rotate(map[string][]consKeyRotation{
		consKeyRotationTestChainID: {{Operator: op.String(), OldPubKey: b64Key(oldPk), NewPubKey: b64Key(newPk)}},
	})
}

func (s *ConsKeyRotationTestSuite) TestRotate_Tombstoned() {
	val, oldPriv := s.createBondedValidator(10)
	op := s.GetOperator(val)
	oldPk, newPk := oldPriv.PubKey(), newConsPubKey()
	oldAddr, newAddr := consAddrOf(oldPk), consAddrOf(newPk)

	s.Require().NoError(s.app.StakingKeeper.Jail(s.ctx, oldAddr), "Jail")
	_, err := s.app.StakingKeeper.Slash(s.ctx, oldAddr, s.ctx.BlockHeight(), 10, math.LegacyNewDecWithPrec(5, 2))
	s.Require().NoError(err, "Slash")
	oldInfo, err := s.app.SlashingKeeper.GetValidatorSigningInfo(s.ctx, oldAddr)
	s.Require().NoError(err, "old signing info")
	oldInfo.Tombstoned = true
	oldInfo.JailedUntil = time.Unix(253402300799, 0).UTC() // evidence's DoubleSignJailEndTime
	s.Require().NoError(s.app.SlashingKeeper.SetValidatorSigningInfo(s.ctx, oldAddr, oldInfo))
	slashed, err := s.app.StakingKeeper.GetValidator(s.ctx, op)
	s.Require().NoError(err, "GetValidator after slash")
	s.Require().True(slashed.Tokens.LT(val.Tokens), "tokens were slashed")
	_, err = s.app.StakingKeeper.ApplyAndReturnValidatorSetUpdates(s.ctx)
	s.Require().NoError(err, "ApplyAndReturnValidatorSetUpdates")

	s.ctx = s.ctx.WithBlockHeight(100)
	logOut := s.rotateOne(op, oldPk, newPk)
	s.Assert().NotContains(logOut, "ERR", "log has no errors")

	newInfo, err := s.app.SlashingKeeper.GetValidatorSigningInfo(s.ctx, newAddr)
	if s.Assert().NoError(err, "signing info at new") {
		s.Assert().False(newInfo.Tombstoned, "new info Tombstoned")
		s.Assert().True(s.ctx.BlockTime().Equal(newInfo.JailedUntil), "new info JailedUntil %s, want block time %s", newInfo.JailedUntil, s.ctx.BlockTime())
	}
	after, err := s.app.StakingKeeper.GetValidator(s.ctx, op)
	s.Require().NoError(err, "GetValidator after rotation")
	s.Assert().True(after.Jailed, "validator still jailed")
	s.Assert().Equal(slashed.Tokens, after.Tokens, "tokens are not restored")
	if s.Assert().Len(s.app.consKeyRotationsApplied, 1, "consKeyRotationsApplied") {
		s.Assert().False(s.app.consKeyRotationsApplied[0].WasInSet, "applied WasInSet")
	}

	later := s.ctx.WithBlockTime(s.ctx.BlockTime().Add(time.Second))
	s.Require().NoError(s.app.SlashingKeeper.Unjail(later, op), "Unjail one second later")
	unjailed, err := s.app.StakingKeeper.GetValidator(later, op)
	s.Require().NoError(err, "GetValidator after unjail")
	s.Assert().False(unjailed.Jailed, "validator unjailed")
}

func (s *ConsKeyRotationTestSuite) TestRotate_DowntimeJailed() {
	val, oldPriv := s.createBondedValidator(10)
	op := s.GetOperator(val)
	oldPk, newPk := oldPriv.PubKey(), newConsPubKey()
	oldAddr, newAddr := consAddrOf(oldPk), consAddrOf(newPk)

	jailedUntil := s.ctx.BlockTime().Add(time.Hour)
	s.Require().NoError(s.app.StakingKeeper.Jail(s.ctx, oldAddr), "Jail")
	oldInfo, err := s.app.SlashingKeeper.GetValidatorSigningInfo(s.ctx, oldAddr)
	s.Require().NoError(err, "old signing info")
	oldInfo.JailedUntil = jailedUntil
	s.Require().NoError(s.app.SlashingKeeper.SetValidatorSigningInfo(s.ctx, oldAddr, oldInfo))

	s.ctx = s.ctx.WithBlockHeight(100)
	logOut := s.rotateOne(op, oldPk, newPk)
	s.Assert().NotContains(logOut, "ERR", "log has no errors")

	after, err := s.app.StakingKeeper.GetValidator(s.ctx, op)
	s.Require().NoError(err, "GetValidator after rotation")
	s.Assert().True(after.Jailed, "validator still jailed")
	newInfo, err := s.app.SlashingKeeper.GetValidatorSigningInfo(s.ctx, newAddr)
	if s.Assert().NoError(err, "signing info at new") {
		s.Assert().False(newInfo.Tombstoned, "new info Tombstoned")
		s.Assert().True(jailedUntil.Equal(newInfo.JailedUntil), "new info JailedUntil %s, want %s", newInfo.JailedUntil, jailedUntil)
	}

	s.Assert().Error(s.app.SlashingKeeper.Unjail(s.ctx, op), "Unjail before the jail period ends")
	later := s.ctx.WithBlockTime(jailedUntil)
	s.Assert().NoError(s.app.SlashingKeeper.Unjail(later, op), "Unjail after the jail period")
}

func (s *ConsKeyRotationTestSuite) TestRotate_OldKeyReRegisteredAfterRemoval() {
	val, oldPriv := s.createBondedValidator(10)
	op := s.GetOperator(val)
	oldPk, newPk := oldPriv.PubKey(), newConsPubKey()
	oldAddr := consAddrOf(oldPk)
	sk := s.app.StakingKeeper

	s.ctx = s.ctx.WithBlockHeight(100)
	s.rotateOne(op, oldPk, newPk)
	s.Require().Len(s.app.consKeyRotationsApplied, 1, "consKeyRotationsApplied")

	delAddr := sdk.AccAddress(op)
	del, err := sk.GetDelegation(s.ctx, delAddr, op)
	s.Require().NoError(err, "GetDelegation")
	_, _, err = sk.Undelegate(s.ctx, delAddr, op, del.Shares)
	s.Require().NoError(err, "Undelegate")
	_, err = sk.ApplyAndReturnValidatorSetUpdates(s.ctx)
	s.Require().NoError(err, "ApplyAndReturnValidatorSetUpdates")
	unbonding, err := sk.UnbondingTime(s.ctx)
	s.Require().NoError(err, "UnbondingTime")
	s.ctx = s.ctx.WithBlockHeight(200).WithBlockTime(s.ctx.BlockTime().Add(unbonding + time.Second))
	s.Require().NoError(sk.UnbondAllMatureValidators(s.ctx), "UnbondAllMatureValidators")
	_, err = sk.GetValidator(s.ctx, op)
	s.Require().ErrorIs(err, stakingtypes.ErrNoValidatorFound, "rotated validator is removed")
	// MsgCreateValidator rejects a pubkey only when this lookup succeeds.
	_, err = sk.GetValidatorByConsAddr(s.ctx, oldAddr)
	s.Require().Error(err, "GetValidatorByConsAddr(old) after removal")

	s.createBondedValidatorWithKey(5, oldPriv)
	s.Assert().False(s.app.SlashingKeeper.IsTombstoned(s.ctx, oldAddr), "re-registered old key is tombstoned, so its equivocations would be ignored")
}

func (s *ConsKeyRotationTestSuite) TestRotate_Unbonded() {
	val, oldPriv := s.createUnbondedValidator(10)
	s.Require().True(val.IsUnbonded(), "validator is unbonded")
	s.assertRotatesWithoutSigningInfo(val, oldPriv)
}

func (s *ConsKeyRotationTestSuite) TestRotate_Unbonding() {
	val, oldPriv := s.createUnbondedValidator(10)
	val.Status = stakingtypes.Unbonding
	val.UnbondingHeight = 5
	val.UnbondingTime = s.ctx.BlockTime().Add(time.Hour)
	s.Require().NoError(s.app.StakingKeeper.SetValidator(s.ctx, val), "SetValidator")
	s.assertRotatesWithoutSigningInfo(val, oldPriv)
}

func (s *ConsKeyRotationTestSuite) assertRotatesWithoutSigningInfo(val stakingtypes.Validator, oldPriv *ed25519.PrivKey) {
	op := s.GetOperator(val)
	oldPk, newPk := oldPriv.PubKey(), newConsPubKey()
	oldAddr, newAddr := consAddrOf(oldPk), consAddrOf(newPk)
	s.Require().False(s.app.SlashingKeeper.HasValidatorSigningInfo(s.ctx, oldAddr), "no signing info before rotation")

	s.ctx = s.ctx.WithBlockHeight(100)
	logOut := s.rotateOne(op, oldPk, newPk)
	s.Assert().NotContains(logOut, "ERR", "log has no errors")

	after, err := s.app.StakingKeeper.GetValidator(s.ctx, op)
	s.Require().NoError(err, "GetValidator after rotation")
	curPk, err := after.ConsPubKey()
	s.Require().NoError(err, "ConsPubKey")
	s.Assert().True(curPk.Equals(newPk), "validator consensus pubkey is the new key")
	s.Assert().Equal(val.Status, after.Status, "status")

	newInfo, err := s.app.SlashingKeeper.GetValidatorSigningInfo(s.ctx, newAddr)
	if s.Assert().NoError(err, "signing info at new") {
		s.Assert().Equal(int64(100), newInfo.StartHeight, "new info StartHeight")
		s.Assert().False(newInfo.Tombstoned, "new info Tombstoned")
		s.Assert().True(time.Unix(0, 0).UTC().Equal(newInfo.JailedUntil), "new info JailedUntil %s", newInfo.JailedUntil)
	}
	stub, err := s.app.SlashingKeeper.GetValidatorSigningInfo(s.ctx, oldAddr)
	if s.Assert().NoError(err, "signing info at old") {
		s.Assert().False(stub.Tombstoned, "old info Tombstoned")
	}
	if s.Assert().Len(s.app.consKeyRotationsApplied, 1, "consKeyRotationsApplied") {
		s.Assert().False(s.app.consKeyRotationsApplied[0].WasInSet, "applied WasInSet")
	}
}

func (s *ConsKeyRotationTestSuite) TestRotate_SkippedEntries() {
	missingOp := sdk.ValAddress(secp256k1.GenPrivKey().PubKey().Address())
	missingOld, missingNew := newConsPubKey(), newConsPubKey()

	wrongVal, wrongPriv := s.createBondedValidator(10)
	wrongOp := s.GetOperator(wrongVal)
	wrongOld, wrongNew := newConsPubKey(), newConsPubKey()

	goodVal, goodPriv := s.createBondedValidator(10)
	goodOp := s.GetOperator(goodVal)
	goodNew := newConsPubKey()

	beforeMissing := s.snapshot(missingOp, missingOld, missingNew)
	beforeWrong := s.snapshot(wrongOp, wrongPriv.PubKey(), wrongNew)

	s.ctx = s.ctx.WithBlockHeight(100)
	logOut := s.rotate(map[string][]consKeyRotation{
		consKeyRotationTestChainID: {
			{Operator: missingOp.String(), OldPubKey: b64Key(missingOld), NewPubKey: b64Key(missingNew)},
			{Operator: wrongOp.String(), OldPubKey: b64Key(wrongOld), NewPubKey: b64Key(wrongNew)},
			{Operator: goodOp.String(), OldPubKey: b64Key(goodPriv.PubKey()), NewPubKey: b64Key(goodNew)},
		},
	})

	errLines := map[string]string{}
	for _, line := range splitLogOutput(logOut) {
		if !strings.Contains(line, "ERR") {
			continue
		}
		s.Assert().NotContains(line, goodOp.String(), "error log line names the good validator")
		for _, op := range []sdk.ValAddress{missingOp, wrongOp} {
			if strings.Contains(line, op.String()) {
				errLines[op.String()] = line
			}
		}
	}
	s.Assert().Contains(errLines, missingOp.String(), "error log naming missing validator")
	s.Assert().Contains(errLines, wrongOp.String(), "error log naming validator with mismatched key")

	s.Assert().Equal(beforeMissing, s.snapshot(missingOp, missingOld, missingNew), "missing validator state")
	s.Assert().Equal(beforeWrong, s.snapshot(wrongOp, wrongPriv.PubKey(), wrongNew), "mismatched validator state")

	goodAfter, err := s.app.StakingKeeper.GetValidator(s.ctx, goodOp)
	s.Require().NoError(err, "GetValidator(good)")
	goodPk, err := goodAfter.ConsPubKey()
	s.Require().NoError(err, "ConsPubKey(good)")
	s.Assert().True(goodPk.Equals(goodNew), "good validator rotated")
	if s.Assert().Len(s.app.consKeyRotationsApplied, 1, "consKeyRotationsApplied") {
		s.Assert().Equal(goodOp, s.app.consKeyRotationsApplied[0].Operator, "applied operator")
	}
	s.Assert().Len(s.rotatedEvents(), 1, "consensus_key_rotated events")
}

func (s *ConsKeyRotationTestSuite) TestRotate_Idempotent() {
	val, oldPriv := s.createBondedValidator(10)
	op := s.GetOperator(val)
	oldPk, newPk := oldPriv.PubKey(), newConsPubKey()
	table := map[string][]consKeyRotation{
		consKeyRotationTestChainID: {{Operator: op.String(), OldPubKey: b64Key(oldPk), NewPubKey: b64Key(newPk)}},
	}

	s.ctx = s.ctx.WithBlockHeight(100)
	s.rotate(table)
	s.Require().Len(s.app.consKeyRotationsApplied, 1, "consKeyRotationsApplied after first run")
	afterFirst := s.snapshot(op, oldPk, newPk)

	s.ctx = s.ctx.WithBlockHeight(101).WithEventManager(sdk.NewEventManager())
	logOut := s.rotate(table)

	s.Assert().Equal(afterFirst, s.snapshot(op, oldPk, newPk), "state after second run")
	s.Assert().NotContains(logOut, "ERR", "second run logs no error")
	s.Assert().Empty(s.app.consKeyRotationsApplied, "consKeyRotationsApplied after second run")
	s.Assert().Equal(int64(101), s.app.consKeyRotationsHeight, "consKeyRotationsHeight after second run")
	s.Assert().Empty(s.rotatedEvents(), "consensus_key_rotated events on second run")
}

func (s *ConsKeyRotationTestSuite) TestRotate_OtherChainID() {
	val, oldPriv := s.createBondedValidator(10)
	op := s.GetOperator(val)
	oldPk, newPk := oldPriv.PubKey(), newConsPubKey()
	before := s.snapshot(op, oldPk, newPk)

	logOut := s.rotate(map[string][]consKeyRotation{
		"some-other-chain": {{Operator: op.String(), OldPubKey: b64Key(oldPk), NewPubKey: b64Key(newPk)}},
	})

	s.Assert().Equal(before, s.snapshot(op, oldPk, newPk), "state")
	s.Assert().Equal([]string{"INF No consensus keys to rotate. module=baseapp"}, splitLogOutput(logOut), "log lines")
	s.Assert().Empty(s.app.consKeyRotationsApplied, "consKeyRotationsApplied")
	s.Assert().Empty(s.rotatedEvents(), "consensus_key_rotated events")
}

func (s *ConsKeyRotationTestSuite) TestRotate_EvidenceAgeWarning() {
	val, oldPriv := s.createBondedValidator(10)
	op := s.GetOperator(val)
	table := map[string][]consKeyRotation{
		consKeyRotationTestChainID: {{Operator: op.String(), OldPubKey: b64Key(oldPriv.PubKey()), NewPubKey: b64Key(newConsPubKey())}},
	}
	unbonding, err := s.app.StakingKeeper.UnbondingTime(s.ctx)
	s.Require().NoError(err, "UnbondingTime")

	evidenceLines := func(logOut string) (info, errLine string) {
		for _, line := range splitLogOutput(logOut) {
			switch {
			case strings.Contains(line, "ERR") && strings.Contains(line, "evidence"):
				errLine = line
			case strings.Contains(line, "INF") && strings.Contains(line, "evidence"):
				info = line
			}
		}
		return info, errLine
	}
	assertInfo := func(info string, maxAge time.Duration, blocks int64) {
		if s.Assert().NotEmpty(info, "info log about evidence age limits") {
			s.Assert().Contains(info, maxAge.String(), "info log includes MaxAgeDuration")
			s.Assert().Contains(info, fmt.Sprint(blocks), "info log includes MaxAgeNumBlocks")
			s.Assert().Contains(info, unbonding.String(), "info log includes unbonding time")
			s.Assert().Contains(info, "confirm", "info log asks the operator to confirm")
		}
	}

	s.setEvidenceMaxAge(unbonding-time.Hour, 100)
	info, errLine := evidenceLines(s.rotate(table))
	assertInfo(info, unbonding-time.Hour, 100)
	s.Assert().Empty(errLine, "max age shorter than unbonding: no error log about evidence")

	s.setEvidenceMaxAge(unbonding, 12345)
	info, errLine = evidenceLines(s.rotate(table))
	assertInfo(info, unbonding, 12345)
	s.Assert().NotEmpty(errLine, "max age equal to unbonding: error log about evidence max age")
}

func (s *ConsKeyRotationTestSuite) TestRotate_EvidenceParamsNil() {
	val, oldPriv := s.createBondedValidator(10)
	op := s.GetOperator(val)
	table := map[string][]consKeyRotation{
		consKeyRotationTestChainID: {{Operator: op.String(), OldPubKey: b64Key(oldPriv.PubKey()), NewPubKey: b64Key(newConsPubKey())}},
	}
	cp, err := s.app.ConsensusParamsKeeper.ParamsStore.Get(s.ctx)
	s.Require().NoError(err, "get consensus params")
	cp.Evidence = nil
	s.Require().NoError(s.app.ConsensusParamsKeeper.ParamsStore.Set(s.ctx, cp), "set consensus params")

	logOut := s.rotate(table)
	for _, line := range splitLogOutput(logOut) {
		s.Assert().NotContains(line, "evidence", "log line with nil evidence params")
	}
	s.Assert().Contains(logOut, "Rotated 1 of 1 consensus keys.", "rotation still runs")
}

var consKeyRotationChainPrefixes = map[string]string{
	"pio-mainnet-1": AccountAddressPrefixMainNet + "valoper",
	"pio-testnet-1": AccountAddressPrefixTestNet + "valoper",
}

func consKeyRotationTableProblems(table map[string][]consKeyRotation) []string {
	var problems []string
	for chainID, entries := range table {
		valoperPrefix, known := consKeyRotationChainPrefixes[chainID]
		if !known {
			problems = append(problems, fmt.Sprintf("unknown chain id %q", chainID))
			continue
		}
		if len(entries) == 0 {
			problems = append(problems, fmt.Sprintf("%s: no entries", chainID))
			continue
		}
		parsed, errs := parseConsKeyRotations(entries, valoperPrefix)
		for _, err := range errs {
			problems = append(problems, fmt.Sprintf("%s: %v", chainID, err))
		}
		if len(errs) == 0 && len(parsed) != len(entries) {
			problems = append(problems, fmt.Sprintf("%s: parsed %d of %d entries", chainID, len(parsed), len(entries)))
		}
	}
	return problems
}

func TestConsKeyRotationsTable(t *testing.T) {
	assert.Empty(t, consKeyRotationTableProblems(consKeyRotations), "consKeyRotations")
}

func TestConsKeyRotationsTable_Checks(t *testing.T) {
	entryWithPrefix := func(prefix string) consKeyRotation {
		op, err := bech32.ConvertAndEncode(prefix, ed25519.GenPrivKey().PubKey().Address())
		require.NoError(t, err, "ConvertAndEncode(%q)", prefix)
		return consKeyRotation{Operator: op, OldPubKey: b64Key(newConsPubKey()), NewPubKey: b64Key(newConsPubKey())}
	}
	mainnetEntry := entryWithPrefix("pbvaloper")
	testnetEntry := entryWithPrefix("tpvaloper")
	badPubKey := entryWithPrefix("tpvaloper")
	badPubKey.OldPubKey = "not base64!"

	t.Run("valid table", func(t *testing.T) {
		table := map[string][]consKeyRotation{
			"pio-mainnet-1": {mainnetEntry},
			"pio-testnet-1": {testnetEntry},
		}
		assert.Empty(t, consKeyRotationTableProblems(table), "problems")
	})

	tests := []struct {
		name  string
		table map[string][]consKeyRotation
		want  string
	}{
		{"unknown chain id", map[string][]consKeyRotation{"pio-mainet-1": {mainnetEntry}}, "unknown chain id"},
		{"empty entry list", map[string][]consKeyRotation{"pio-testnet-1": {}}, "no entries"},
		{"unparseable pubkey", map[string][]consKeyRotation{"pio-testnet-1": {badPubKey}}, "invalid old pubkey"},
		{"wrong operator prefix", map[string][]consKeyRotation{"pio-mainnet-1": {testnetEntry}}, "prefix"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			problems := consKeyRotationTableProblems(tc.table)
			assert.Contains(t, strings.Join(problems, "\n"), tc.want, "problems")
		})
	}
}

func (s *ConsKeyRotationTestSuite) GetOperator(val stakingtypes.Validator) sdk.ValAddress {
	op, err := sdk.ValAddressFromBech32(val.OperatorAddress)
	s.Require().NoError(err, "ValAddressFromBech32(%q)", val.OperatorAddress)
	return op
}

func TestParseConsKeyRotations(t *testing.T) {
	valoperPrefix := sdk.GetConfig().GetBech32ValidatorAddrPrefix()
	newKey := func() string {
		return base64.StdEncoding.EncodeToString(ed25519.GenPrivKey().PubKey().Bytes())
	}
	newOp := func() string {
		return sdk.ValAddress(ed25519.GenPrivKey().PubKey().Address()).String()
	}
	entry := func() consKeyRotation {
		return consKeyRotation{Operator: newOp(), OldPubKey: newKey(), NewPubKey: newKey()}
	}

	t.Run("valid entry parses", func(t *testing.T) {
		e := entry()
		got, errs := parseConsKeyRotations([]consKeyRotation{e}, valoperPrefix)
		require.Empty(t, errs)
		require.Len(t, got, 1)
		assert.Equal(t, e.Operator, got[0].Operator.String())
		assert.Equal(t, e.OldPubKey, base64.StdEncoding.EncodeToString(got[0].OldPubKey.Bytes()))
		assert.Equal(t, e.NewPubKey, base64.StdEncoding.EncodeToString(got[0].NewPubKey.Bytes()))
	})

	t.Run("empty input", func(t *testing.T) {
		got, errs := parseConsKeyRotations(nil, valoperPrefix)
		assert.Empty(t, got)
		assert.Empty(t, errs)
	})

	tests := []struct {
		name    string
		mutate  func(e *consKeyRotation)
		wantErr string
	}{
		{"bad bech32 operator", func(e *consKeyRotation) { e.Operator = "notbech32" }, "operator"},
		{"wrong operator prefix", func(e *consKeyRotation) {
			op, err := bech32.ConvertAndEncode("tpvaloper", ed25519.GenPrivKey().PubKey().Address())
			require.NoError(t, err, "ConvertAndEncode")
			e.Operator = op
		}, "prefix"},
		{"bad base64 old", func(e *consKeyRotation) { e.OldPubKey = "!!!not-base64!!!" }, "old"},
		{"bad base64 new", func(e *consKeyRotation) { e.NewPubKey = "!!!not-base64!!!" }, "new"},
		{"short old key", func(e *consKeyRotation) {
			e.OldPubKey = base64.StdEncoding.EncodeToString(make([]byte, 31))
		}, "old"},
		{"long new key", func(e *consKeyRotation) {
			e.NewPubKey = base64.StdEncoding.EncodeToString(make([]byte, 33))
		}, "new"},
		{"old equals new", func(e *consKeyRotation) { e.NewPubKey = e.OldPubKey }, "identical"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := entry()
			tc.mutate(&e)
			got, errs := parseConsKeyRotations([]consKeyRotation{e}, valoperPrefix)
			assert.Empty(t, got)
			require.Len(t, errs, 1)
			assert.ErrorContains(t, errs[0], tc.wantErr)
		})
	}

	setOld := func(s string, e *consKeyRotation) { e.OldPubKey = s }
	setNew := func(s string, e *consKeyRotation) { e.NewPubKey = s }
	dupTests := []struct {
		name string
		a, b func(shared string, e *consKeyRotation)
	}{
		{"old/old", setOld, setOld},
		{"new/new", setNew, setNew},
		{"old/new", setOld, setNew},
		{"new/old", setNew, setOld},
	}
	for _, tc := range dupTests {
		t.Run("shared pubkey "+tc.name, func(t *testing.T) {
			shared := newKey()
			e1, e2, good := entry(), entry(), entry()
			tc.a(shared, &e1)
			tc.b(shared, &e2)
			got, errs := parseConsKeyRotations([]consKeyRotation{e1, good, e2}, valoperPrefix)
			require.Len(t, got, 1)
			assert.Equal(t, good.Operator, got[0].Operator.String())
			assert.Len(t, errs, 2)
		})
	}

	t.Run("duplicate operator rejects both", func(t *testing.T) {
		e1, e2, good := entry(), entry(), entry()
		e2.Operator = e1.Operator
		got, errs := parseConsKeyRotations([]consKeyRotation{e1, e2, good}, valoperPrefix)
		require.Len(t, got, 1)
		assert.Equal(t, good.Operator, got[0].Operator.String())
		assert.Len(t, errs, 2)
	})

	t.Run("mix of good and bad", func(t *testing.T) {
		good1, good2 := entry(), entry()
		badOp := entry()
		badOp.Operator = "nope"
		same := entry()
		same.NewPubKey = same.OldPubKey
		got, errs := parseConsKeyRotations([]consKeyRotation{good1, badOp, good2, same}, valoperPrefix)
		require.Len(t, got, 2)
		assert.Equal(t, good1.Operator, got[0].Operator.String())
		assert.Equal(t, good2.Operator, got[1].Operator.String())
		assert.Len(t, errs, 2)
	})

	t.Run("alternate spellings of one key or operator still collide", func(t *testing.T) {
		const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
		flipTrailingBits := func(k string) string {
			i := len(k) - 2 // last char before the single '=' padding
			j := strings.IndexByte(alphabet, k[i]) ^ 1
			return k[:i] + string(alphabet[j]) + k[i+1:]
		}
		shared := newKey()
		spellings := map[string]string{
			"newline":       shared + "\n",
			"trailing bits": flipTrailingBits(shared),
		}
		for name, alt := range spellings {
			e1, e2 := entry(), entry()
			e1.OldPubKey = shared
			e2.NewPubKey = alt
			got, errs := parseConsKeyRotations([]consKeyRotation{e1, e2}, valoperPrefix)
			assert.Empty(t, got, name)
			assert.Len(t, errs, 2, name)
		}

		e1, e2 := entry(), entry()
		e2.Operator = strings.ToUpper(e1.Operator)
		got, errs := parseConsKeyRotations([]consKeyRotation{e1, e2}, valoperPrefix)
		assert.Empty(t, got, "uppercase operator")
		assert.Len(t, errs, 2, "uppercase operator")
	})
}

func (s *ConsKeyRotationTestSuite) TestSquatter_PlaceholderAlreadyTaken() {
	val, oldPk, newPk, squatterOp := s.setupSquatter(true)
	taken := squatterPlaceholderPubKey(squatterOp, 0)
	takenAddr := consAddrOf(taken)
	s2 := s.createUnbondedValidatorWithPubKey(5, taken)
	s2Op := s.GetOperator(s2)
	_, err := s.app.StakingKeeper.ApplyAndReturnValidatorSetUpdates(s.ctx)
	s.Require().NoError(err, "ApplyAndReturnValidatorSetUpdates")
	s2Info, err := s.app.SlashingKeeper.GetValidatorSigningInfo(s.ctx, takenAddr)
	s.Require().NoError(err, "S2 signing info before rotation")
	s.Require().False(s2Info.Tombstoned, "S2 signing info Tombstoned before rotation")

	s.ctx = s.ctx.WithBlockHeight(100)
	logOut := s.rotateOne(s.GetOperator(val), oldPk, newPk)

	s.assertEvicted(val, oldPk, newPk, squatterOp, logOut, true, 1)

	s2After, err := s.app.StakingKeeper.GetValidator(s.ctx, s2Op)
	s.Require().NoError(err, "GetValidator(S2)")
	s2Pk, err := s2After.ConsPubKey()
	s.Require().NoError(err, "S2 ConsPubKey")
	s.Assert().True(s2Pk.Equals(taken), "S2 consensus pubkey untouched")
	indexed, err := s.app.StakingKeeper.GetValidatorByConsAddr(s.ctx, takenAddr)
	if s.Assert().NoError(err, "GetValidatorByConsAddr(S2)") {
		s.Assert().Equal(s2Op.String(), indexed.OperatorAddress, "index at S2's address")
	}
	s2InfoAfter, err := s.app.SlashingKeeper.GetValidatorSigningInfo(s.ctx, takenAddr)
	if s.Assert().NoError(err, "S2 signing info after rotation") {
		s.Assert().Equal(s2Info, s2InfoAfter, "S2 signing info")
	}
}

func (s *ConsKeyRotationTestSuite) TestSquatter_PlaceholderHasStaleSigningInfo() {
	val, oldPk, newPk, squatterOp := s.setupSquatter(false)
	staleAddr := consAddrOf(squatterPlaceholderPubKey(squatterOp, 0))
	stale := slashingtypes.NewValidatorSigningInfo(staleAddr, 3, 0, time.Unix(0, 0).UTC(), false, 0)
	s.Require().NoError(s.app.SlashingKeeper.SetValidatorSigningInfo(s.ctx, staleAddr, stale), "stale signing info")

	s.ctx = s.ctx.WithBlockHeight(100)
	logOut := s.rotateOne(s.GetOperator(val), oldPk, newPk)

	s.assertEvicted(val, oldPk, newPk, squatterOp, logOut, false, 1)
	got, err := s.app.SlashingKeeper.GetValidatorSigningInfo(s.ctx, staleAddr)
	if s.Assert().NoError(err, "stale signing info after rotation") {
		s.Assert().Equal(stale, got, "stale signing info untouched")
	}
	_, err = s.app.StakingKeeper.GetValidatorByConsAddr(s.ctx, staleAddr)
	s.Assert().ErrorIs(err, stakingtypes.ErrNoValidatorFound, "no validator indexed at counter 0")
}

// An earlier rotation leaves an alias at the old address; an entry whose new key is that address must not evict.
func (s *ConsKeyRotationTestSuite) TestSquatter_HolderIsAlias() {
	aliasVal, aliasPriv := s.createBondedValidator(10)
	aliasOp := s.GetOperator(aliasVal)
	aliasPk, aliasNew := aliasPriv.PubKey(), newConsPubKey()
	s.ctx = s.ctx.WithBlockHeight(100)
	s.rotateOne(aliasOp, aliasPk, aliasNew)
	s.Require().Len(s.app.consKeyRotationsApplied, 1, "first rotation applied")

	val, oldPriv := s.createBondedValidator(10)
	op := s.GetOperator(val)
	beforeAlias := s.snapshot(aliasOp, aliasPk, aliasNew)
	before := s.snapshot(op, oldPriv.PubKey(), aliasPk)
	s.Require().Equal(aliasOp.String(), before.NewIndexed, "alias indexed at the entry's new address")

	s.ctx = s.ctx.WithBlockHeight(101).WithEventManager(sdk.NewEventManager())
	logOut := s.rotateOne(op, oldPriv.PubKey(), aliasPk)

	s.Assert().Equal(beforeAlias, s.snapshot(aliasOp, aliasPk, aliasNew), "alias holder state")
	s.Assert().Equal(before, s.snapshot(op, oldPriv.PubKey(), aliasPk), "entry validator state")
	s.Assert().Empty(s.app.consKeyRotationsApplied, "consKeyRotationsApplied")
	s.Assert().Empty(s.rotatedEvents(), "consensus_key_rotated events")
	var skipLine string
	for _, line := range splitLogOutput(logOut) {
		if strings.Contains(line, "ERR") && strings.Contains(line, op.String()) {
			skipLine = line
		}
	}
	s.Assert().NotEmpty(skipLine, "error log naming the skipped entry's operator")
	s.Assert().NotContains(logOut, "Evicted", "log reports no eviction")
}

func cmtUpdate(t *testing.T, pk cryptotypes.PubKey, power int64) abci.ValidatorUpdate {
	t.Helper()
	cpk, err := cryptocodec.ToCmtProtoPublicKey(pk)
	require.NoError(t, err, "ToCmtProtoPublicKey")
	return abci.ValidatorUpdate{PubKey: cpk, Power: power}
}

// assertNoDuplicatePubKeys fails if updates names one pubkey twice, which CometBFT rejects.
func assertNoDuplicatePubKeys(t *testing.T, updates []abci.ValidatorUpdate) {
	t.Helper()
	seen := map[string]bool{}
	for i, u := range updates {
		bz, err := u.PubKey.Marshal()
		require.NoError(t, err, "updates[%d] PubKey.Marshal", i)
		assert.False(t, seen[string(bz)], "updates[%d] names a pubkey already in the list", i)
		seen[string(bz)] = true
	}
}

func TestMergeConsKeyRotationUpdates(t *testing.T) {
	op1 := sdk.ValAddress(secp256k1.GenPrivKey().PubKey().Address())
	op2 := sdk.ValAddress(secp256k1.GenPrivKey().PubKey().Address())
	old1, new1, ph1 := newConsPubKey(), newConsPubKey(), newConsPubKey()
	old2, new2 := newConsPubKey(), newConsPubKey()
	other1, other2 := newConsPubKey(), newConsPubKey()
	u := func(pk cryptotypes.PubKey, power int64) abci.ValidatorUpdate { return cmtUpdate(t, pk, power) }

	rotated := func(inSet bool) appliedConsKeyRotation {
		return appliedConsKeyRotation{Operator: op1, OldPubKey: old1, NewPubKey: new1, WasInSet: inSet}
	}
	squatted := func(inSet, squatterInSet bool) appliedConsKeyRotation {
		a := rotated(inSet)
		a.SquatterPlaceholder = ph1
		a.SquatterWasInSet = squatterInSet
		return a
	}

	tests := []struct {
		name    string
		updates []abci.ValidatorUpdate
		applied []appliedConsKeyRotation
		powers  map[string]int64
		want    []abci.ValidatorUpdate
	}{
		{
			name:    "in set, staking silent",
			applied: []appliedConsKeyRotation{rotated(true)},
			powers:  map[string]int64{op1.String(): 10},
			want:    []abci.ValidatorUpdate{u(old1, 0), u(new1, 10)},
		},
		{
			name:    "in set, staking emitted new with a new power",
			updates: []abci.ValidatorUpdate{u(new1, 12)},
			applied: []appliedConsKeyRotation{rotated(true)},
			powers:  map[string]int64{op1.String(): 12},
			want:    []abci.ValidatorUpdate{u(old1, 0), u(new1, 12)},
		},
		{
			name:    "in set, staking emitted new with zero power (left the set)",
			updates: []abci.ValidatorUpdate{u(new1, 0)},
			applied: []appliedConsKeyRotation{rotated(true)},
			want:    []abci.ValidatorUpdate{u(old1, 0)},
		},
		{
			name:    "not in set, staking silent",
			applied: []appliedConsKeyRotation{rotated(false)},
			want:    nil,
		},
		{
			name:    "not in set, staking emitted new (joined the set)",
			updates: []abci.ValidatorUpdate{u(new1, 7)},
			applied: []appliedConsKeyRotation{rotated(false)},
			powers:  map[string]int64{op1.String(): 7},
			want:    []abci.ValidatorUpdate{u(new1, 7)},
		},
		{
			name:    "bonded squatter, rotated validator in set",
			updates: []abci.ValidatorUpdate{u(ph1, 0)},
			applied: []appliedConsKeyRotation{squatted(true, true)},
			powers:  map[string]int64{op1.String(): 10},
			want:    []abci.ValidatorUpdate{u(old1, 0), u(new1, 10)},
		},
		{
			name:    "bonded squatter, rotated validator not in set",
			updates: []abci.ValidatorUpdate{u(ph1, 0)},
			applied: []appliedConsKeyRotation{squatted(false, true)},
			want:    []abci.ValidatorUpdate{u(new1, 0)},
		},
		{
			name:    "bonded squatter, rotated validator not in set but joined this block",
			updates: []abci.ValidatorUpdate{u(ph1, 0), u(new1, 9)},
			applied: []appliedConsKeyRotation{squatted(false, true)},
			powers:  map[string]int64{op1.String(): 9},
			want:    []abci.ValidatorUpdate{u(new1, 9)},
		},
		{
			name:    "bonded squatter, rotated validator in set but left this block",
			updates: []abci.ValidatorUpdate{u(new1, 0), u(ph1, 0)},
			applied: []appliedConsKeyRotation{squatted(true, true)},
			want:    []abci.ValidatorUpdate{u(old1, 0), u(new1, 0)},
		},
		{
			name:    "unbonded squatter, rotated validator in set",
			applied: []appliedConsKeyRotation{squatted(true, false)},
			powers:  map[string]int64{op1.String(): 10},
			want:    []abci.ValidatorUpdate{u(old1, 0), u(new1, 10)},
		},
		{
			name:    "unrelated validators' updates pass through untouched",
			updates: []abci.ValidatorUpdate{u(other1, 5), u(new1, 12), u(other2, 0)},
			applied: []appliedConsKeyRotation{rotated(true)},
			powers:  map[string]int64{op1.String(): 12},
			want:    []abci.ValidatorUpdate{u(other1, 5), u(other2, 0), u(old1, 0), u(new1, 12)},
		},
		{
			name:    "no rotations",
			updates: []abci.ValidatorUpdate{u(other1, 5), u(other2, 0)},
			want:    []abci.ValidatorUpdate{u(other1, 5), u(other2, 0)},
		},
		{
			name:    "several rotations in table order",
			updates: []abci.ValidatorUpdate{u(ph1, 0), u(other1, 3), u(new2, 4)},
			applied: []appliedConsKeyRotation{
				{Operator: op2, OldPubKey: old2, NewPubKey: new2, WasInSet: true},
				squatted(true, true),
			},
			powers: map[string]int64{op1.String(): 10, op2.String(): 4},
			want:   []abci.ValidatorUpdate{u(other1, 3), u(old2, 0), u(new2, 4), u(old1, 0), u(new1, 10)},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			powerOf := func(op sdk.ValAddress) (int64, bool) {
				p, ok := tc.powers[op.String()]
				return p, ok
			}
			got, err := mergeConsKeyRotationUpdates(tc.updates, tc.applied, powerOf)
			require.NoError(t, err, "mergeConsKeyRotationUpdates")
			if len(tc.want) == 0 {
				assert.Empty(t, got, "updates")
			} else {
				assert.Equal(t, tc.want, got, "updates")
			}
			assertNoDuplicatePubKeys(t, got)
		})
	}

	t.Run("unconvertible pubkey", func(t *testing.T) {
		bad := kmultisig.NewLegacyAminoPubKey(1, []cryptotypes.PubKey{newConsPubKey()})
		applied := []appliedConsKeyRotation{{Operator: op1, OldPubKey: old1, NewPubKey: new1, WasInSet: true, SquatterPlaceholder: bad}}
		_, err := mergeConsKeyRotationUpdates(nil, applied, func(sdk.ValAddress) (int64, bool) { return 10, true })
		assert.Error(t, err, "mergeConsKeyRotationUpdates")
	})
}

func (s *ConsKeyRotationTestSuite) TestEndBlocker_RotationUpdates() {
	bonded, bondedPriv := s.createBondedValidator(10)
	unbonding, unbondingPriv := s.createBondedValidator(10)
	s.Require().NoError(s.app.StakingKeeper.Jail(s.ctx, consAddrOf(unbondingPriv.PubKey())), "Jail")
	_, err := s.app.StakingKeeper.ApplyAndReturnValidatorSetUpdates(s.ctx)
	s.Require().NoError(err, "ApplyAndReturnValidatorSetUpdates")
	unbonding, err = s.app.StakingKeeper.GetValidator(s.ctx, s.GetOperator(unbonding))
	s.Require().NoError(err, "GetValidator(unbonding)")
	s.Require().Equal(stakingtypes.Unbonding, unbonding.Status, "unbonding validator status")
	bondedNew, unbondingNew := newConsPubKey(), newConsPubKey()

	s.ctx = s.ctx.WithBlockHeight(100)
	s.rotate(map[string][]consKeyRotation{
		consKeyRotationTestChainID: {
			{Operator: bonded.OperatorAddress, OldPubKey: b64Key(bondedPriv.PubKey()), NewPubKey: b64Key(bondedNew)},
			{Operator: unbonding.OperatorAddress, OldPubKey: b64Key(unbondingPriv.PubKey()), NewPubKey: b64Key(unbondingNew)},
		},
	})
	s.Require().Len(s.app.consKeyRotationsApplied, 2, "consKeyRotationsApplied")

	res, err := s.app.EndBlocker(s.ctx)
	s.Require().NoError(err, "EndBlocker at the upgrade height")
	t := s.T()
	s.Assert().Equal([]abci.ValidatorUpdate{cmtUpdate(t, bondedPriv.PubKey(), 0), cmtUpdate(t, bondedNew, 10)},
		res.ValidatorUpdates, "validator updates at the upgrade height")
	assertNoDuplicatePubKeys(t, res.ValidatorUpdates)

	s.ctx = s.ctx.WithBlockHeight(101)
	res, err = s.app.EndBlocker(s.ctx)
	s.Require().NoError(err, "EndBlocker at the next height")
	s.Assert().Empty(res.ValidatorUpdates, "validator updates at the next height")
}

const rotationUpgradeHeight = int64(6)

type rotationTestVal struct {
	op           sdk.ValAddress
	oldPk, newPk cryptotypes.PubKey // newPk is nil for a validator not in the table
}

type cometSetVal struct {
	addr  sdk.ConsAddress
	power int64
}

// rotationChain drives an App through FinalizeBlock and Commit the way CometBFT would, tracking the
// validator set CometBFT uses at each height: updates returned in block h take effect at h+2.
type rotationChain struct {
	t        *testing.T
	app      *App
	height   int64
	times    map[int64]time.Time
	sets     map[int64]map[string]cometSetVal // keyed by marshalled cmt proto pubkey
	proposer sdk.ConsAddress
	absent   func(h int64, addr sdk.ConsAddress) bool
}

// newRotationChain starts a chain whose genesis validators have power 1 and consensus keys pks,
// with block 1 finalized and committed.
func newRotationChain(t *testing.T, pks []cryptotypes.PubKey) *rotationChain {
	t.Helper()
	cmtVals := make([]*cmttypes.Validator, len(pks))
	genesisSet := map[string]cometSetVal{}
	for i, pk := range pks {
		cmtPk, err := cryptocodec.ToCmtPubKeyInterface(pk)
		require.NoError(t, err, "ToCmtPubKeyInterface")
		cmtVals[i] = cmttypes.NewValidator(cmtPk, 1)
		genesisSet[cmtPubKeyString(t, pk)] = cometSetVal{addr: consAddrOf(pk), power: 1}
	}
	senderPrivKey := secp256k1.GenPrivKey()
	acc := authtypes.NewBaseAccount(senderPrivKey.PubKey().Address().Bytes(), senderPrivKey.PubKey(), 0, 0)
	balance := banktypes.Balance{
		Address: acc.GetAddress().String(),
		Coins:   sdk.NewCoins(sdk.NewInt64Coin(sdk.DefaultBondDenom, 100_000_000_000_000)),
	}
	app := SetupWithGenesisValSet(t, consKeyRotationTestChainID, cmttypes.NewValidatorSet(cmtVals), []authtypes.GenesisAccount{acc}, balance)
	_, err := app.Commit()
	require.NoError(t, err, "Commit at height 1")

	c := &rotationChain{
		t:        t,
		app:      app,
		height:   1,
		times:    map[int64]time.Time{1: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)},
		sets:     map[int64]map[string]cometSetVal{},
		proposer: consAddrOf(pks[len(pks)-1]),
		absent:   func(int64, sdk.ConsAddress) bool { return false },
	}
	for h := int64(1); h <= 3; h++ {
		c.sets[h] = genesisSet
	}
	// The test genesis has no slashing signing infos; a real chain gets them from gentxs bonding in block 1.
	ctx := c.ctx()
	for _, pk := range pks {
		addr := consAddrOf(pk)
		require.False(t, app.SlashingKeeper.HasValidatorSigningInfo(ctx, addr), "genesis signing info for %s", addr)
		info := slashingtypes.NewValidatorSigningInfo(addr, 1, 0, time.Unix(0, 0).UTC(), false, 0)
		require.NoError(t, app.SlashingKeeper.SetValidatorSigningInfo(ctx, addr, info), "SetValidatorSigningInfo(%s)", addr)
	}
	return c
}

func cmtPubKeyString(t *testing.T, pk cryptotypes.PubKey) string {
	t.Helper()
	cpk := cmtUpdate(t, pk, 0).PubKey
	bz, err := cpk.Marshal()
	require.NoError(t, err, "cmt PublicKey Marshal")
	return string(bz)
}

// ctx returns a context on the committed state; writes to it land in the next block.
func (c *rotationChain) ctx() sdk.Context {
	return c.app.NewUncachedContext(false, cmtproto.Header{
		ChainID: consKeyRotationTestChainID,
		Height:  c.height,
		Time:    c.times[c.height],
	})
}

func (c *rotationChain) lastCommit(h int64) []abci.VoteInfo {
	set := c.sets[h-1]
	votes := make([]abci.VoteInfo, 0, len(set))
	for _, v := range set {
		flag := cmtproto.BlockIDFlagCommit
		if c.absent(h, v.addr) {
			flag = cmtproto.BlockIDFlagAbsent
		}
		votes = append(votes, abci.VoteInfo{Validator: abci.Validator{Address: v.addr, Power: v.power}, BlockIdFlag: flag})
	}
	sort.Slice(votes, func(i, j int) bool {
		if votes[i].Validator.Power != votes[j].Validator.Power {
			return votes[i].Validator.Power > votes[j].Validator.Power
		}
		return bytes.Compare(votes[i].Validator.Address, votes[j].Validator.Address) < 0
	})
	return votes
}

func (c *rotationChain) finalize(misbehavior []abci.Misbehavior) *abci.ResponseFinalizeBlock {
	c.t.Helper()
	h := c.height + 1
	c.times[h] = c.times[c.height].Add(5 * time.Second)
	res, err := c.app.FinalizeBlock(&abci.RequestFinalizeBlock{
		Height:            h,
		Time:              c.times[h],
		ProposerAddress:   c.proposer,
		DecidedLastCommit: abci.CommitInfo{Votes: c.lastCommit(h)},
		Misbehavior:       misbehavior,
	})
	require.NoError(c.t, err, "FinalizeBlock at height %d", h)
	_, err = c.app.Commit()
	require.NoError(c.t, err, "Commit at height %d", h)
	c.height = h

	assertNoDuplicatePubKeys(c.t, res.ValidatorUpdates)
	next := make(map[string]cometSetVal, len(c.sets[h+1]))
	for k, v := range c.sets[h+1] {
		next[k] = v
	}
	for i, u := range res.ValidatorUpdates {
		bz, err := u.PubKey.Marshal()
		require.NoError(c.t, err, "height %d updates[%d] PubKey.Marshal", h, i)
		if u.Power == 0 {
			_, ok := next[string(bz)]
			assert.True(c.t, ok, "height %d updates[%d] zeroes a pubkey CometBFT does not have", h, i)
			delete(next, string(bz))
			continue
		}
		pk, err := cryptocodec.FromCmtProtoPublicKey(u.PubKey)
		require.NoError(c.t, err, "height %d updates[%d] FromCmtProtoPublicKey", h, i)
		next[string(bz)] = cometSetVal{addr: consAddrOf(pk), power: u.Power}
	}
	c.sets[h+2] = next
	return res
}

func (c *rotationChain) misbehavior(typ abci.MisbehaviorType, pk cryptotypes.PubKey, h int64) abci.Misbehavior {
	return abci.Misbehavior{
		Type:             typ,
		Validator:        abci.Validator{Address: consAddrOf(pk), Power: 1},
		Height:           h,
		Time:             c.times[h],
		TotalVotingPower: 4,
	}
}

func (c *rotationChain) outstandingRewards(vals []rotationTestVal) map[string]sdk.DecCoins {
	rv := map[string]sdk.DecCoins{}
	for _, v := range vals {
		rewards, err := c.app.DistrKeeper.GetValidatorOutstandingRewardsCoins(c.ctx(), v.op)
		require.NoError(c.t, err, "GetValidatorOutstandingRewardsCoins(%s) at height %d", v.op, c.height)
		rv[v.op.String()] = rewards
	}
	return rv
}

type rotationUpgradeResult struct {
	chain       *rotationChain
	vals        []rotationTestVal // vals[0] and vals[1] are rotated
	before      map[string]stakingtypes.Validator
	updatesAtH  []abci.ValidatorUpdate
	rewardsAtH  map[string]sdk.DecCoins
	rewardsAtH1 map[string]sdk.DecCoins
}

// driveRotationUpgrade starts a four-validator chain and finalizes blocks through H+3, H being the hibiscus
// upgrade, which rotates the first two validators' keys. beforeUpgrade runs on committed state after block 1.
func driveRotationUpgrade(t *testing.T,
	beforeUpgrade func(c *rotationChain, vals []rotationTestVal),
	misbehavior func(c *rotationChain, h int64, vals []rotationTestVal) []abci.Misbehavior,
) *rotationUpgradeResult {
	t.Helper()
	const H = rotationUpgradeHeight

	pks := make([]cryptotypes.PubKey, 4)
	vals := make([]rotationTestVal, len(pks))
	for i := range pks {
		pks[i] = ed25519.GenPrivKey().PubKey()
		vals[i] = rotationTestVal{op: sdk.ValAddress(pks[i].Address()), oldPk: pks[i]}
	}
	vals[0].newPk, vals[1].newPk = newConsPubKey(), newConsPubKey()

	defer func(orig map[string][]consKeyRotation) { consKeyRotations = orig }(consKeyRotations)
	consKeyRotations = map[string][]consKeyRotation{consKeyRotationTestChainID: {
		{Operator: vals[0].op.String(), OldPubKey: b64Key(vals[0].oldPk), NewPubKey: b64Key(vals[0].newPk)},
		{Operator: vals[1].op.String(), OldPubKey: b64Key(vals[1].oldPk), NewPubKey: b64Key(vals[1].newPk)},
	}}

	c := newRotationChain(t, pks)
	rotatedOld := map[string]bool{consAddrOf(vals[0].oldPk).String(): true, consAddrOf(vals[1].oldPk).String(): true}
	// h is the block carrying the last commit, so these are the votes for H and H+1, which the rotated
	// validators miss while restarting on their new keys.
	c.absent = func(h int64, addr sdk.ConsAddress) bool {
		return (h == H+1 || h == H+2) && rotatedOld[addr.String()]
	}
	if beforeUpgrade != nil {
		beforeUpgrade(c, vals)
	}
	if misbehavior == nil {
		misbehavior = func(*rotationChain, int64, []rotationTestVal) []abci.Misbehavior { return nil }
	}

	for c.height < H-1 {
		c.finalize(misbehavior(c, c.height+1, vals))
	}

	r := &rotationUpgradeResult{chain: c, vals: vals, before: map[string]stakingtypes.Validator{}}
	ctx := c.ctx()
	for _, v := range vals {
		val, err := c.app.StakingKeeper.GetValidator(ctx, v.op)
		require.NoError(t, err, "GetValidator(%s) before the upgrade", v.op)
		r.before[v.op.String()] = val
	}
	// Scheduled only now: the upgrade module fails any earlier block once the plan's handler is installed.
	require.NoError(t, c.app.UpgradeKeeper.ScheduleUpgrade(ctx, upgradetypes.Plan{Name: "hibiscus", Height: H}), "ScheduleUpgrade")

	r.updatesAtH = c.finalize(misbehavior(c, H, vals)).ValidatorUpdates
	doneHeight, err := c.app.UpgradeKeeper.GetDoneHeight(c.ctx(), "hibiscus")
	require.NoError(t, err, "GetDoneHeight")
	require.Equal(t, H, doneHeight, "hibiscus done height")
	r.rewardsAtH = c.outstandingRewards(vals[:2])
	// The test genesis has no inflation, so block H+1 needs collected fees to have rewards to allocate.
	fees := sdk.NewCoins(sdk.NewInt64Coin(pioconfig.GetProvConfig().FeeDenom, 1_000_000))
	require.NoError(t, testutil.FundModuleAccount(c.ctx(), c.app.BankKeeper, authtypes.FeeCollectorName, fees), "FundModuleAccount(fee collector)")
	c.finalize(misbehavior(c, H+1, vals))
	r.rewardsAtH1 = c.outstandingRewards(vals[:2])
	c.finalize(misbehavior(c, H+2, vals))
	c.finalize(misbehavior(c, H+3, vals))
	return r
}

// assertCommon checks the updates in block H and the rewards in H+1.
func (r *rotationUpgradeResult) assertCommon(t *testing.T) {
	t.Helper()
	v0, v1 := r.vals[0], r.vals[1]
	assert.Equal(t, []abci.ValidatorUpdate{
		cmtUpdate(t, v0.oldPk, 0), cmtUpdate(t, v0.newPk, 1),
		cmtUpdate(t, v1.oldPk, 0), cmtUpdate(t, v1.newPk, 1),
	}, r.updatesAtH, "validator updates in block H")
	for _, v := range r.vals[:2] {
		op := v.op.String()
		feeDenom := pioconfig.GetProvConfig().FeeDenom
		assert.True(t, r.rewardsAtH1[op].AmountOf(feeDenom).GT(r.rewardsAtH[op].AmountOf(feeDenom)),
			"validator %s outstanding rewards in H+1: before %s, after %s", op, r.rewardsAtH[op], r.rewardsAtH1[op])
	}
}

func (r *rotationUpgradeResult) assertUntouched(t *testing.T, v rotationTestVal) {
	t.Helper()
	ctx := r.chain.ctx()
	val, err := r.chain.app.StakingKeeper.GetValidator(ctx, v.op)
	require.NoError(t, err, "GetValidator(%s)", v.op)
	assert.Equal(t, r.before[v.op.String()].Tokens, val.Tokens, "validator %s tokens", v.op)
	assert.False(t, val.Jailed, "validator %s jailed", v.op)
	info, err := r.chain.app.SlashingKeeper.GetValidatorSigningInfo(ctx, consAddrOf(v.newPk))
	if assert.NoError(t, err, "validator %s new signing info", v.op) {
		assert.False(t, info.Tombstoned, "validator %s new signing info tombstoned", v.op)
	}
}

func TestRotation_BlocksAroundUpgrade(t *testing.T) {
	const H = rotationUpgradeHeight
	oldKeyEvidence := func(typ abci.MisbehaviorType) func(c *rotationChain, h int64, vals []rotationTestVal) []abci.Misbehavior {
		return func(c *rotationChain, h int64, vals []rotationTestVal) []abci.Misbehavior {
			switch h {
			case H, H + 1, H + 3:
				// The old keys were in CometBFT's set through H+1.
				evHeight := min(h-1, H+1)
				return []abci.Misbehavior{c.misbehavior(typ, vals[0].oldPk, evHeight), c.misbehavior(typ, vals[1].oldPk, evHeight)}
			}
			return nil
		}
	}

	for _, typ := range []abci.MisbehaviorType{abci.MisbehaviorType_DUPLICATE_VOTE, abci.MisbehaviorType_LIGHT_CLIENT_ATTACK} {
		t.Run("old key "+typ.String(), func(t *testing.T) {
			r := driveRotationUpgrade(t, nil, oldKeyEvidence(typ))
			r.assertCommon(t)
			r.assertUntouched(t, r.vals[0])
			r.assertUntouched(t, r.vals[1])
		})
	}

	t.Run("new key DUPLICATE_VOTE", func(t *testing.T) {
		oldEv := oldKeyEvidence(abci.MisbehaviorType_DUPLICATE_VOTE)
		r := driveRotationUpgrade(t, nil, func(c *rotationChain, h int64, vals []rotationTestVal) []abci.Misbehavior {
			ev := oldEv(c, h, vals)
			if h == H+3 {
				// The new keys took effect at H+2.
				ev = append(ev, c.misbehavior(abci.MisbehaviorType_DUPLICATE_VOTE, vals[0].newPk, H+2))
			}
			return ev
		})
		r.assertCommon(t)
		r.assertUntouched(t, r.vals[1])

		v0 := r.vals[0]
		ctx := r.chain.ctx()
		val, err := r.chain.app.StakingKeeper.GetValidator(ctx, v0.op)
		require.NoError(t, err, "GetValidator(%s)", v0.op)
		before := r.before[v0.op.String()].Tokens
		fraction, err := r.chain.app.SlashingKeeper.SlashFractionDoubleSign(ctx)
		require.NoError(t, err, "SlashFractionDoubleSign")
		// One slash for the new-key infraction at power 1; the old-key evidence adds nothing.
		slashed := math.LegacyNewDecFromInt(r.chain.app.StakingKeeper.TokensFromConsensusPower(ctx, 1)).Mul(fraction).TruncateInt()
		require.True(t, slashed.IsPositive(), "expected slash amount %s", slashed)
		assert.Equal(t, before.Sub(slashed), val.Tokens, "validator tokens after one double-sign slash (before %s)", before)
		assert.True(t, val.Jailed, "validator jailed")
		info, err := r.chain.app.SlashingKeeper.GetValidatorSigningInfo(ctx, consAddrOf(v0.newPk))
		if assert.NoError(t, err, "new signing info") {
			assert.True(t, info.Tombstoned, "new signing info tombstoned")
		}
	})
}

func TestRotation_BlocksAroundUpgrade_BondedSquatter(t *testing.T) {
	const H = rotationUpgradeHeight
	const squatterPower = int64(3)
	var squatterOp sdk.ValAddress
	r := driveRotationUpgrade(t, func(c *rotationChain, vals []rotationTestVal) {
		ctx := c.ctx()
		sk := c.app.StakingKeeper
		squatterOp = sdk.ValAddress(secp256k1.GenPrivKey().PubKey().Address())
		val, err := stakingtypes.NewValidator(squatterOp.String(), vals[0].newPk, stakingtypes.NewDescription("squatter", "", "", "", ""))
		require.NoError(t, err, "NewValidator")
		require.NoError(t, sk.SetValidator(ctx, val), "SetValidator")
		require.NoError(t, sk.SetValidatorByConsAddr(ctx, val), "SetValidatorByConsAddr")
		require.NoError(t, sk.SetNewValidatorByPowerIndex(ctx, val), "SetNewValidatorByPowerIndex")
		require.NoError(t, sk.Hooks().AfterValidatorCreated(ctx, squatterOp), "AfterValidatorCreated")
		bondDenom, err := sk.BondDenom(ctx)
		require.NoError(t, err, "BondDenom")
		tokens := sk.TokensFromConsensusPower(ctx, squatterPower)
		delAddr := sdk.AccAddress(squatterOp)
		require.NoError(t, testutil.FundAccount(ctx, c.app.BankKeeper, delAddr, sdk.NewCoins(sdk.NewCoin(bondDenom, tokens))), "FundAccount")
		_, err = sk.Delegate(ctx, delAddr, tokens, stakingtypes.Unbonded, val, true)
		require.NoError(t, err, "Delegate")

		// The squatter holds no private key for the new pubkey, so nothing signs under it until it is the rotated validator's.
		squatterAddr := consAddrOf(vals[0].newPk)
		rotatedAbsent := c.absent
		c.absent = func(h int64, addr sdk.ConsAddress) bool {
			return rotatedAbsent(h, addr) || (h < H+3 && addr.Equals(squatterAddr))
		}
	}, nil)

	require.NotEmpty(t, squatterOp, "squatter created")
	c := r.chain
	v0 := r.vals[0]
	// Bonded in block 2, so CometBFT has it from height 4: in the last commits of 5 through H+2.
	for h := int64(5); h <= H+2; h++ {
		var power int64
		for _, vote := range c.lastCommit(h) {
			if bytes.Equal(vote.Validator.Address, consAddrOf(v0.newPk)) {
				power = vote.Validator.Power
			}
		}
		assert.Equal(t, squatterPower, power, "squatter power in the last commit of height %d", h)
	}

	r.assertCommon(t)
	ctx := c.ctx()
	squatter, err := c.app.StakingKeeper.GetValidator(ctx, squatterOp)
	require.NoError(t, err, "GetValidator(squatter)")
	squatterPk, err := squatter.ConsPubKey()
	require.NoError(t, err, "squatter ConsPubKey")
	require.False(t, squatterPk.Equals(v0.newPk), "squatter still uses the rotated validator's new pubkey")
	placeholder := cmtUpdate(t, squatterPk, 0).PubKey
	newPk := cmtUpdate(t, v0.newPk, 0).PubKey
	var newKeyUpdates []abci.ValidatorUpdate
	for _, u := range r.updatesAtH {
		assert.False(t, u.PubKey.Equal(placeholder), "block H names the squatter's placeholder key")
		if u.PubKey.Equal(newPk) {
			newKeyUpdates = append(newKeyUpdates, u)
		}
	}
	if assert.Len(t, newKeyUpdates, 1, "updates for the new key in block H") {
		assert.Equal(t, r.before[v0.op.String()].ConsensusPower(sdk.DefaultPowerReduction), newKeyUpdates[0].Power, "new key power in block H")
	}
	assert.Contains(t, r.updatesAtH, cmtUpdate(t, v0.oldPk, 0), "block H zeroes the old key")

	assert.True(t, squatter.Jailed, "squatter jailed")
	cacheCtx, _ := ctx.CacheContext()
	assert.ErrorIs(t, c.app.SlashingKeeper.Unjail(cacheCtx, squatterOp), slashingtypes.ErrValidatorJailed, "Unjail(squatter)")
	// Unjail returns the same error for an unexpired jail; only a tombstone makes it permanent.
	info, err := c.app.SlashingKeeper.GetValidatorSigningInfo(ctx, consAddrOf(squatterPk))
	if assert.NoError(t, err, "squatter signing info at its current consensus address") {
		assert.True(t, info.Tombstoned, "squatter signing info tombstoned")
	}

	val, err := c.app.StakingKeeper.GetValidator(ctx, v0.op)
	require.NoError(t, err, "GetValidator(rotated)")
	assert.False(t, val.Jailed, "rotated validator jailed")
	assert.Equal(t, r.before[v0.op.String()].Tokens, val.Tokens, "rotated validator tokens")
}
