package app

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	abci "github.com/cometbft/cometbft/abci/types"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"

	"cosmossdk.io/math"

	cryptocodec "github.com/cosmos/cosmos-sdk/crypto/codec"
	"github.com/cosmos/cosmos-sdk/crypto/keys/ed25519"
	kmultisig "github.com/cosmos/cosmos-sdk/crypto/keys/multisig"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/x/bank/testutil"
	slashingtypes "github.com/cosmos/cosmos-sdk/x/slashing/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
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
		s.Assert().True(stub.Tombstoned, "old info Tombstoned")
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
		s.Assert().True(stub.Tombstoned, "old info Tombstoned")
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
	s.Assert().NotContains(logOut, "ERR", "log has no errors")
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
	s.setEvidenceMaxAge(unbonding-time.Hour, 100)
	logOut := s.rotate(table)
	s.Assert().NotContains(logOut, "ERR", "max age shorter than unbonding: log has no errors")

	s.setEvidenceMaxAge(unbonding, 12345)
	logOut = s.rotate(table)
	var evidenceErr string
	for _, line := range splitLogOutput(logOut) {
		if strings.Contains(line, "ERR") && strings.Contains(line, "evidence") {
			evidenceErr = line
		}
	}
	if s.Assert().NotEmpty(evidenceErr, "max age equal to unbonding: error log about evidence max age") {
		s.Assert().Contains(evidenceErr, "12345", "error log includes MaxAgeNumBlocks")
	}
}

func (s *ConsKeyRotationTestSuite) GetOperator(val stakingtypes.Validator) sdk.ValAddress {
	op, err := sdk.ValAddressFromBech32(val.OperatorAddress)
	s.Require().NoError(err, "ValAddressFromBech32(%q)", val.OperatorAddress)
	return op
}

func TestParseConsKeyRotations(t *testing.T) {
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
		got, errs := parseConsKeyRotations([]consKeyRotation{e})
		require.Empty(t, errs)
		require.Len(t, got, 1)
		assert.Equal(t, e.Operator, got[0].Operator.String())
		assert.Equal(t, e.OldPubKey, base64.StdEncoding.EncodeToString(got[0].OldPubKey.Bytes()))
		assert.Equal(t, e.NewPubKey, base64.StdEncoding.EncodeToString(got[0].NewPubKey.Bytes()))
	})

	t.Run("empty input", func(t *testing.T) {
		got, errs := parseConsKeyRotations(nil)
		assert.Empty(t, got)
		assert.Empty(t, errs)
	})

	tests := []struct {
		name    string
		mutate  func(e *consKeyRotation)
		wantErr string
	}{
		{"bad bech32 operator", func(e *consKeyRotation) { e.Operator = "notbech32" }, "operator"},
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
			got, errs := parseConsKeyRotations([]consKeyRotation{e})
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
			got, errs := parseConsKeyRotations([]consKeyRotation{e1, good, e2})
			require.Len(t, got, 1)
			assert.Equal(t, good.Operator, got[0].Operator.String())
			assert.Len(t, errs, 2)
		})
	}

	t.Run("duplicate operator rejects both", func(t *testing.T) {
		e1, e2, good := entry(), entry(), entry()
		e2.Operator = e1.Operator
		got, errs := parseConsKeyRotations([]consKeyRotation{e1, e2, good})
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
		got, errs := parseConsKeyRotations([]consKeyRotation{good1, badOp, good2, same})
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
			got, errs := parseConsKeyRotations([]consKeyRotation{e1, e2})
			assert.Empty(t, got, name)
			assert.Len(t, errs, 2, name)
		}

		e1, e2 := entry(), entry()
		e2.Operator = strings.ToUpper(e1.Operator)
		got, errs := parseConsKeyRotations([]consKeyRotation{e1, e2})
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
