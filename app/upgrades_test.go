package app

import (
	"bytes"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/suite"

	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"

	sdkmath "cosmossdk.io/math"
	storetypes "cosmossdk.io/store/types"
	"cosmossdk.io/x/feegrant"

	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	vesting "github.com/cosmos/cosmos-sdk/x/auth/vesting/types"
	"github.com/cosmos/cosmos-sdk/x/bank/testutil"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	vaulttypes "github.com/provlabs/vault/types"

	"github.com/provenance-io/provenance/internal"
	"github.com/provenance-io/provenance/internal/pioconfig"
	internalsdk "github.com/provenance-io/provenance/internal/sdk"
	"github.com/provenance-io/provenance/x/exchange"
	markertypes "github.com/provenance-io/provenance/x/marker/types"
)

type UpgradeTestSuite struct {
	suite.Suite

	app *App
	ctx sdk.Context

	logBuffer bytes.Buffer

	startTime time.Time
}

func TestUpgradeTestSuite(t *testing.T) {
	suite.Run(t, new(UpgradeTestSuite))
}

func (s *UpgradeTestSuite) SetupTest() {
	defer SetLoggerMaker(SetLoggerMaker(BufferedInfoLoggerMaker(&s.logBuffer)))
	s.app = Setup(s.T())
	s.logBuffer.Reset()
	s.startTime = time.Now()
	s.ctx = s.app.BaseApp.NewContextLegacy(false, cmtproto.Header{Time: s.startTime})
}

// GetLogOutput gets the log buffer contents. This (probably) also clears the log buffer.
func (s *UpgradeTestSuite) GetLogOutput(msg string, args ...interface{}) string {
	logOutput := s.logBuffer.String()
	s.T().Logf(msg+" log output:\n%s", append(args, logOutput)...)
	return logOutput
}

// LogIfError logs an error if it's not nil.
// The error is automatically added to the format and args.
// Use this if there's a possible error that we probably don't care about (but might).
func (s *UpgradeTestSuite) LogIfError(err error, format string, args ...interface{}) {
	if err != nil {
		s.T().Logf(format+" error: %v", append(args, err)...)
	}
}

// AssertUpgradeHandlerLogs runs the Handler of the provided key and asserts that
// each entry in expInLog is in the log output, and each entry in expNotInLog
// is not in the log output.
//
// entries in expInLog are expected to be full lines.
// entries in expNotInLog can be parts of lines.
//
// This returns the log output and whether everything is as expected (true = all good).
func (s *UpgradeTestSuite) AssertUpgradeHandlerLogs(key string, expInLog, expNotInLog []string) (string, bool) {
	s.T().Helper()

	if !s.Assert().Contains(upgrades, key, "%q defined upgrades map", key) {
		return "", false // If the upgrades map doesn't have that key, there's nothing more to do in here.
	}
	handler := upgrades[key].Handler
	if !s.Assert().NotNil(handler, "upgrades[%q].Handler", key) {
		return "", false // If the entry doesn't have a .Handler, there's nothing more to do in here.
	}

	// This app was just created brand new, so it will create all the modules with their most
	// recent versions. As such, this GetModuleVersionMap will return all the most current
	// module versions info. That means that none of the module migrations will be running when we
	// call the handler, and that the log won't have any entries from any specific module migrations.
	// If you really want to include those in this run, you can try doing stuff with SetModuleVersionMap
	// prior to calling this AssertUpgradeHandlerLogs function. You'll probably also need to recreate
	// any old state for that module since anything added already was done using new stuff.
	origVersionMap, err := s.app.UpgradeKeeper.GetModuleVersionMap(s.ctx)
	s.Require().NoError(err, "GetModuleVersionMap")

	msgFormat := fmt.Sprintf("upgrades[%q].Handler(...)", key)

	var versionMap module.VersionMap
	s.logBuffer.Reset()
	testFunc := func() {
		versionMap, err = handler(s.ctx, s.app, origVersionMap)
	}
	didNotPanic := s.Assert().NotPanics(testFunc, msgFormat)
	logOutput := s.GetLogOutput(msgFormat)
	if !didNotPanic {
		// If the handler panicked, there's nothing more to check in here.
		return logOutput, false
	}

	// Checking for error cases should be done in individual function unit tests.
	// For this, always check for no error and a non-empty version map.
	rv := s.Assert().NoErrorf(err, msgFormat+" error")
	rv = s.Assert().NotEmptyf(versionMap, msgFormat+" version map") && rv
	rv = s.AssertLogContents(logOutput, expInLog, expNotInLog, true, msgFormat) && rv

	return logOutput, rv
}

// ExecuteAndAssertLogs executes the provided runner and makes sure the logs have the expected lines and don't have any unexpected substrings.
func (s *UpgradeTestSuite) ExecuteAndAssertLogs(runner func(), expInLog []string, expNotInLog []string, enforceOrder bool, msgFormat string, args ...interface{}) (string, bool) {
	s.logBuffer.Reset()
	didNotPanic := s.Assert().NotPanicsf(runner, msgFormat, args...)
	logOutput := s.GetLogOutput(msgFormat, args...)
	if !didNotPanic {
		return logOutput, false
	}

	rv := s.AssertLogContents(logOutput, expInLog, expNotInLog, enforceOrder, msgFormat, args...)

	return logOutput, rv
}

// splitLogOutput splits the provided log output into individual lines.
func splitLogOutput(logOutput string) []string {
	rv := strings.Split(logOutput, "\n")
	if len(rv[len(rv)-1]) == 0 {
		rv = rv[:len(rv)-1]
	}
	return rv
}

// AssertLogContents asserts that the provided log output string contains all expInLog lines in the provided order,
// and doesn't contain any string in the expNotInLog slice.
// Returns true if everything is as expected.
func (s *UpgradeTestSuite) AssertLogContents(logOutput string, expInLog, expNotInLog []string, enforceOrder bool, msg string, args ...interface{}) bool {
	s.T().Helper()
	rv := s.assertLogLinesInOrder(logOutput, expInLog, enforceOrder, msg+" log output", args...)
	rv = s.assertLogDoesNotContain(logOutput, expNotInLog, msg+" log output", args...) && rv
	return rv
}

// assertLogLinesInOrder asserts that the log output has whole lines matching each of the expInLog entries,
// and that they're in the same order (allowing for extra lines to be in the log output that aren't in expInLog).
// Designed for AssertLogContents, please use that.
func (s *UpgradeTestSuite) assertLogLinesInOrder(logOutput string, expInLog []string, enforceOrder bool, msg string, args ...interface{}) bool {
	if len(expInLog) == 0 {
		return true
	}

	logLines := splitLogOutput(logOutput)

	allThere := true
	// First, just make sure all the lines are there.
	// This gives a nicer failure message than if we try to do it while checking ordering.
	for _, exp := range expInLog {
		// I'm including the expected in the msgAndArgs here even though it's also included in the
		// failure message because the failure message puts everything on one line. So the expected
		// string is almost at the end of a very long line. Having it in the "message" portion of
		// the failure makes it easier to identify the problematic entry.
		if !s.Assert().Containsf(logLines, exp, msg+"\nExpecting: %q", append(args, exp)...) {
			allThere = false
		}
	}
	if !allThere {
		return false
	}
	if !enforceOrder {
		return true
	}

	// Now make sure they're in the same order, allowing for extra lines in the log that might not be expected.
	e := 0
	for _, logLine := range logLines {
		if expInLog[e] == logLine {
			e++
			if e == len(expInLog) {
				return true
			}
		}
	}

	// We didn't get to the end of the expected list. Issue a custom failure.
	failureLines := []string{
		"Log lines not in expected order.",
		fmt.Sprintf("End of log reached looking for [%d]: %q", e, expInLog[e]),
		// Note: We know that all expInLog lines are in the log output.
		// So the above loop will find at least the first entry, and e will be at least 1.
		fmt.Sprintf("Expected it to be after [%d]: %q", e-1, expInLog[e-1]),
	}
	// Putting the actual entries first to put it closer to the previous two lines,
	// which have the most important expected entries.
	failureLines = append(failureLines, "Actual:")
	for i, line := range logLines {
		failureLines = append(failureLines, fmt.Sprintf("  [%d]: %q", i, line))
	}
	// Then give all the expected entries for good form.
	failureLines = append(failureLines, "Expected:")
	for i, line := range expInLog {
		failureLines = append(failureLines, fmt.Sprintf("  [%d]: %q", i, line))
	}
	return s.Failf(strings.Join(failureLines, "\n"), msg, args...)
}

// assertLogDoesNotContain asserts that the log output does not contain any of the expNotInLog as substrings.
// Designed for AssertLogContents, please use that.
func (s *UpgradeTestSuite) assertLogDoesNotContain(logOutput string, expNotInLog []string, msg string, args ...interface{}) bool {
	noneThere := true
	for _, unexp := range expNotInLog {
		// I'm including the unexpected in the msgAndArgs here even though it's also included in the
		// failure message because the failure message puts everything on one line. So the expected
		// string is almost at the end of a very long line. Having it in the "message" portion of
		// the failure makes it easier to identify the problematic entry.
		if !s.Assert().NotContainsf(logOutput, unexp, msg+"\nNot Expecting: %q", append(args, unexp)...) {
			noneThere = false
		}
	}
	return noneThere
}

// CreateAndFundAccount creates a new account in the app and funds it with the provided coin.
func (s *UpgradeTestSuite) CreateAndFundAccount(coin sdk.Coin) sdk.AccAddress {
	key2 := secp256k1.GenPrivKey()
	pub2 := key2.PubKey()
	addr2 := sdk.AccAddress(pub2.Address())
	s.LogIfError(testutil.FundAccount(s.ctx, s.app.BankKeeper, addr2, sdk.Coins{coin}), "FundAccount(..., %q)", coin.String())
	return addr2
}

// CreateUnbondedValidator creates a new validator in the app with the provided unbonded time.
func (s *UpgradeTestSuite) CreateUnbondedValidator(unbondedTime time.Time, status stakingtypes.BondStatus) stakingtypes.Validator {
	key := secp256k1.GenPrivKey()
	pub := key.PubKey()
	addr := sdk.AccAddress(pub.Address())
	valAddr := sdk.ValAddress(addr)
	validator, err := stakingtypes.NewValidator(valAddr.String(), pub, stakingtypes.NewDescription(valAddr.String(), "", "", "", ""))
	s.Require().NoError(err, "could not init new validator")
	validator.UnbondingTime = unbondedTime
	validator.Status = status
	err = s.app.StakingKeeper.SetValidator(s.ctx, validator)
	s.Require().NoError(err, "could not SetValidator ")
	err = s.app.StakingKeeper.SetValidatorByConsAddr(s.ctx, validator)
	s.Require().NoError(err, "could not SetValidatorByConsAddr ")
	err = s.app.StakingKeeper.Hooks().AfterValidatorCreated(s.ctx, valAddr)
	s.Require().NoError(err, "could not AfterValidatorCreated")
	return validator
}

// DelegateToValidator delegates to a validator in the app.
func (s *UpgradeTestSuite) DelegateToValidator(valAddress sdk.ValAddress, delegatorAddress sdk.AccAddress, coin sdk.Coin) {
	validator, err := s.app.StakingKeeper.GetValidator(s.ctx, valAddress)
	s.Require().NoError(err, "GetValidator(%q)", valAddress.String())
	_, err = s.app.StakingKeeper.Delegate(s.ctx, delegatorAddress, coin.Amount, stakingtypes.Unbonded, validator, true)
	s.Require().NoError(err, "Delegate(%q, %q, unbonded, %q, true) error", delegatorAddress.String(), coin.String(), valAddress.String())
}

func (s *UpgradeTestSuite) GetOperatorAddr(val stakingtypes.ValidatorI) sdk.ValAddress {
	addr, err := internalsdk.GetOperatorAddr(val)
	s.Require().NoError(err, "GetOperatorAddr(%q)", val.GetOperator())
	return addr
}

// addrCoins associates an address with coins.
type addrCoins struct {
	addr sdk.AccAddress
	bal  sdk.Coins
}

// getAllSpendable will get the spendable balance of all known accounts (even if the account doesn't have anything in it).
func (s *UpgradeTestSuite) getAllSpendable() []addrCoins {
	var rv []addrCoins
	err := s.app.AccountKeeper.Accounts.Walk(s.ctx, nil, func(addr sdk.AccAddress, _ sdk.AccountI) (stop bool, err error) {
		bal := s.app.BankKeeper.SpendableCoins(s.ctx, addr)
		rv = append(rv, addrCoins{addr: addr, bal: bal})
		return false, nil
	})
	s.Require().NoError(err, "error walking accounts to get all balances")
	return rv
}

// assertAllSpendable will assert that each of the accounts has the correct spendable balance.
// Returns true if all spendable balances are as expected.
func (s *UpgradeTestSuite) assertAllSpendable(expBals []addrCoins) bool {
	ok := true
	for i, exp := range expBals {
		s.Run(fmt.Sprintf("%d: %s", i, exp.addr), func() {
			act := s.app.BankKeeper.SpendableCoins(s.ctx, exp.addr)
			ok = s.Assert().Equal(exp.bal.String(), act.String(), "SpendableCoins") && ok
		})
	}
	return ok
}

func (s *UpgradeTestSuite) TestKeysInHandlersMap() {
	// handlerKeys are all the keys in the upgrades map defined in upgrades.go.
	handlerKeys := make([]string, 0, len(upgrades))
	// colors are the different colors used in the upgrades map.
	colors := make([]string, 0, 2)
	// rcs is a map of "<color>" to "rc<number>" suffixes for that color.
	rcs := make(map[string][]string)

	// addColor adds an entry to colors if it isn't already in there.
	addColor := func(newColor string) {
		if slices.Contains(colors, newColor) {
			return
		}
		colors = append(colors, newColor)
	}

	// get all the upgrade handler keys and identify the unique colors and their release candidates.
	for key := range upgrades {
		handlerKeys = append(handlerKeys, key)
		parts := strings.SplitN(key, "-", 2)
		addColor(parts[0])
		if len(parts) > 1 && len(parts[1]) > 0 {
			rcs[parts[0]] = append(rcs[parts[0]], parts[1])
		}
	}

	// Sort all that stuff so it's easier to read in output and easier to test against.
	sort.Strings(handlerKeys)
	sort.Strings(colors)
	for _, v := range rcs {
		sort.Strings(v)
	}

	s.Run("upgrade key format", func() {
		// Upgrade keys should either be "<color>" or have the format "<color>-rc<number>".
		// Non-letters should be removed from the color to form one word, e.g. "neoncarrot"
		// Only lowercase letters should be used.
		rx := regexp.MustCompile(`^[a-z]+(-rc[0-9]+)?$`)
		for _, upgradeKey := range handlerKeys {
			s.Assert().Regexp(rx, upgradeKey)
		}
	})

	s.Run("no two colors start with same character", func() {
		// Little tricky here. i will go from 0 to len(colors) - 2 and the color will go from the 2nd to last.
		// So colors[i] in here will be the entry just before color.
		for i, color := range colors[1:] {
			s.Assert().NotEqual(string(colors[i][0]), string(color[0]), "first letters of colors %q and %q", colors[i], color)
		}
	})

	s.Run("rc exists for each color", func() {
		// We shouldn't delete any entries (rc or non) until all of the entries for that color can be deleted.
		// This helps maintain a complete picture of the upgrades involved with a version.
		for _, color := range colors {
			s.Assert().NotEmpty(rcs[color], "rc entries for %s in %q", color, handlerKeys)
		}
	})

	s.Run("rcs all exist sequentially", func() {
		// All of the rc entries should be present starting with 1 and increasing by 1 each time.
		// I.e. we shouldn't skip a number, and old rc entries shouldn't be deleted until all
		// entries for that color can be deleted.
		// The rc numbers for a color won't necessarily align with the software version rc numbers.
		// E.g. quicksilver-rc1 was for v1.15.0-rc2.

		// Make a slice of strings rc1, rc2, ... rc11.
		// If we end up with something larger than rc11, dry your eyes and bump this.
		expRCs := make([]string, 10)
		for i := range expRCs {
			expRCs[i] = fmt.Sprintf("rc%d", i+1)
		}
		for _, color := range colors {
			if len(rcs[color]) > 0 {
				exp := expRCs[:len(rcs[color])]
				s.Assert().Equal(exp, rcs[color], "rc suffixes for %s in %q", color, handlerKeys)
			}
		}
	})

	s.Run("non rc exists for each color", func() {
		// If an rc entry for a color exists, the non-rc entry needs to exist too.
		// That way, the mainnet upgrade handler is harder to
		// forget about as the rc entries are being written.
		for _, color := range colors {
			s.Assert().Contains(handlerKeys, color, "non-rc entry for %s in %q", color, handlerKeys)
		}
	})
}

func (s *UpgradeTestSuite) TestRemoveInactiveValidatorDelegations() {
	addr1 := s.CreateAndFundAccount(sdk.NewInt64Coin("stake", 1000000))
	addr2 := s.CreateAndFundAccount(sdk.NewInt64Coin("stake", 1000000))

	runner := func() {
		removeInactiveValidatorDelegations(s.ctx, s.app)
	}
	runnerName := "removeInactiveValidatorDelegations"

	delegationCoin := sdk.NewInt64Coin("stake", 10000)
	delegationCoinAmt := sdkmath.LegacyNewDec(delegationCoin.Amount.Int64())

	s.Run("just one bonded validator", func() {
		validators, err := s.app.StakingKeeper.GetAllValidators(s.ctx)
		s.Require().NoError(err, "GetAllValidators")
		s.Require().Len(validators, 1, "GetAllValidators after setup")

		expectedLogLines := []string{
			LogMsgRemoveInactiveValidatorDelegations,
			"INF Threshold: 21 days module=baseapp",
			"INF A total of 0 inactive (unbonded) validators have had all their delegators removed. module=baseapp",
		}
		s.ExecuteAndAssertLogs(runner, expectedLogLines, nil, true, runnerName)

		newValidators, err := s.app.StakingKeeper.GetAllValidators(s.ctx)
		s.Require().NoError(err, "GetAllValidators")
		s.Require().Len(newValidators, 1, "GetAllValidators after %s", runnerName)
	})

	s.Run("one unbonded validator with a delegation", func() {
		// single unbonded validator with 1 delegations, should be removed
		unbondedVal1 := s.CreateUnbondedValidator(s.startTime.Add(-30*24*time.Hour), stakingtypes.Unbonded)
		unbondedVal1Addr := s.GetOperatorAddr(unbondedVal1)
		addr1Balance := s.app.BankKeeper.GetBalance(s.ctx, addr1, "stake")
		s.DelegateToValidator(unbondedVal1Addr, addr1, delegationCoin)
		s.Require().Equal(addr1Balance.Sub(delegationCoin), s.app.BankKeeper.GetBalance(s.ctx, addr1, "stake"), "addr1 should have less funds")
		validators, err := s.app.StakingKeeper.GetAllValidators(s.ctx)
		s.Require().NoError(err, "GetAllValidators")
		s.Require().Len(validators, 2, "Setup: GetAllValidators should have: 1 bonded, 1 unbonded")

		expectedLogLines := []string{
			LogMsgRemoveInactiveValidatorDelegations,
			"INF Threshold: 21 days module=baseapp",
			fmt.Sprintf("INF Validator %v has been inactive (unbonded) for %d days and will be removed. module=baseapp", unbondedVal1.OperatorAddress, 30),
			fmt.Sprintf("INF Undelegate delegator %v from validator %v of all shares (%v). module=baseapp", addr1.String(), unbondedVal1.OperatorAddress, delegationCoinAmt),
			"INF A total of 1 inactive (unbonded) validators have had all their delegators removed. module=baseapp",
		}
		s.ExecuteAndAssertLogs(runner, expectedLogLines, nil, true, runnerName)

		validators, err = s.app.StakingKeeper.GetAllValidators(s.ctx)
		s.Require().NoError(err, "GetAllValidators")
		s.Assert().Len(validators, 1, "GetAllValidators after %s", runnerName)
		ubd, err := s.app.StakingKeeper.GetUnbondingDelegation(s.ctx, addr1, unbondedVal1Addr)
		s.Assert().NoError(err, "GetUnbondingDelegation found")
		if s.Assert().Len(ubd.Entries, 1, "UnbondingDelegation entries") {
			s.Assert().Equal(delegationCoin.Amount, ubd.Entries[0].Balance, "UnbondingDelegation balance")
		}
	})

	s.Run("one unbonded validator with 2 delegations", func() {
		// single unbonded validator with 2 delegations
		unbondedVal1 := s.CreateUnbondedValidator(s.startTime.Add(-30*24*time.Hour), stakingtypes.Unbonded)
		unbondedVal1Addr := s.GetOperatorAddr(unbondedVal1)
		addr1Balance := s.app.BankKeeper.GetBalance(s.ctx, addr1, "stake")
		addr2Balance := s.app.BankKeeper.GetBalance(s.ctx, addr2, "stake")
		s.DelegateToValidator(unbondedVal1Addr, addr1, delegationCoin)
		s.DelegateToValidator(unbondedVal1Addr, addr2, delegationCoin)
		s.Require().Equal(addr1Balance.Sub(delegationCoin), s.app.BankKeeper.GetBalance(s.ctx, addr1, "stake"), "addr1 should have less funds after delegation")
		s.Require().Equal(addr2Balance.Sub(delegationCoin), s.app.BankKeeper.GetBalance(s.ctx, addr2, "stake"), "addr2 should have less funds after delegation")
		var err error
		unbondedVal1, err = s.app.StakingKeeper.GetValidator(s.ctx, unbondedVal1Addr)
		s.Require().NoError(err, "Setup: GetValidator(unbondedVal1) found")
		s.Require().Equal(delegationCoinAmt.Add(delegationCoinAmt), unbondedVal1.DelegatorShares, "Setup: unbondedVal1.DelegatorShares")
		validators, err := s.app.StakingKeeper.GetAllValidators(s.ctx)
		s.Require().NoError(err, "GetAllValidators")
		s.Require().Len(validators, 2, "Setup: GetAllValidators should have: 1 bonded, 1 unbonded")

		expectedLogLines := []string{
			LogMsgRemoveInactiveValidatorDelegations,
			"INF Threshold: 21 days module=baseapp",
			fmt.Sprintf("INF Validator %v has been inactive (unbonded) for %d days and will be removed. module=baseapp", unbondedVal1.OperatorAddress, 30),
			fmt.Sprintf("INF Undelegate delegator %v from validator %v of all shares (%v). module=baseapp", addr1.String(), unbondedVal1.OperatorAddress, delegationCoinAmt),
			fmt.Sprintf("INF Undelegate delegator %v from validator %v of all shares (%v). module=baseapp", addr2.String(), unbondedVal1.OperatorAddress, delegationCoinAmt),
			"INF A total of 1 inactive (unbonded) validators have had all their delegators removed. module=baseapp",
		}
		s.ExecuteAndAssertLogs(runner, expectedLogLines, nil, false, runnerName)

		validators, err = s.app.StakingKeeper.GetAllValidators(s.ctx)
		s.Require().NoError(err, "GetAllValidators")
		s.Assert().Len(validators, 1, "GetAllValidators after %s", runnerName)
		ubd, err := s.app.StakingKeeper.GetUnbondingDelegation(s.ctx, addr1, unbondedVal1Addr)
		s.Assert().NoError(err, "GetUnbondingDelegation(addr1) found")
		if s.Assert().Len(ubd.Entries, 1, "GetUnbondingDelegation(addr1) entries") {
			s.Assert().Equal(delegationCoin.Amount, ubd.Entries[0].Balance, "GetUnbondingDelegation(addr1) balance")
		}
		ubd, err = s.app.StakingKeeper.GetUnbondingDelegation(s.ctx, addr2, unbondedVal1Addr)
		s.Assert().NoError(err, "GetUnbondingDelegation(addr2) found")
		if s.Assert().Len(ubd.Entries, 1, "GetUnbondingDelegation(addr2) entries") {
			s.Assert().Equal(delegationCoin.Amount, ubd.Entries[0].Balance, "GetUnbondingDelegation(addr2) balance")
		}
	})

	s.Run("two unbonded validators to be removed", func() {
		// 2 unbonded validators with delegations past inactive time, both should be removed
		unbondedVal1 := s.CreateUnbondedValidator(s.startTime.Add(-30*24*time.Hour), stakingtypes.Unbonded)
		unbondedVal1Addr := s.GetOperatorAddr(unbondedVal1)
		s.DelegateToValidator(unbondedVal1Addr, addr1, delegationCoin)
		s.DelegateToValidator(unbondedVal1Addr, addr2, delegationCoin)
		var err error
		unbondedVal1, err = s.app.StakingKeeper.GetValidator(s.ctx, unbondedVal1Addr)
		s.Require().NoError(err, "Setup: GetValidator(unbondedVal1) found")
		s.Require().Equal(delegationCoinAmt.Add(delegationCoinAmt), unbondedVal1.DelegatorShares, "Setup: shares delegated to unbondedVal1")

		unbondedVal2 := s.CreateUnbondedValidator(s.startTime.Add(-29*24*time.Hour), stakingtypes.Unbonded)
		unbondedVal2Addr := s.GetOperatorAddr(unbondedVal2)
		s.DelegateToValidator(unbondedVal2Addr, addr1, delegationCoin)
		s.DelegateToValidator(unbondedVal2Addr, addr2, delegationCoin)
		unbondedVal2, err = s.app.StakingKeeper.GetValidator(s.ctx, unbondedVal2Addr)
		s.Require().NoError(err, "Setup: GetValidator(unbondedVal2) found")
		s.Require().Equal(delegationCoinAmt.Add(delegationCoinAmt), unbondedVal2.DelegatorShares, "Setup: shares delegated to unbondedVal2")
		validators, err := s.app.StakingKeeper.GetAllValidators(s.ctx)
		s.Require().NoError(err, "GetAllValidators")
		s.Require().Len(validators, 3, "Setup: GetAllValidators should have: 1 bonded, 2 unbonded")

		expectedLogLines := []string{
			LogMsgRemoveInactiveValidatorDelegations,
			"INF Threshold: 21 days module=baseapp",
			fmt.Sprintf("INF Validator %v has been inactive (unbonded) for %d days and will be removed. module=baseapp", unbondedVal1.OperatorAddress, 30),
			fmt.Sprintf("INF Undelegate delegator %v from validator %v of all shares (%v). module=baseapp", addr1.String(), unbondedVal1.OperatorAddress, delegationCoinAmt),
			fmt.Sprintf("INF Undelegate delegator %v from validator %v of all shares (%v). module=baseapp", addr2.String(), unbondedVal1.OperatorAddress, delegationCoinAmt),
			fmt.Sprintf("INF Validator %v has been inactive (unbonded) for %d days and will be removed. module=baseapp", unbondedVal2.OperatorAddress, 29),
			fmt.Sprintf("INF Undelegate delegator %v from validator %v of all shares (%v). module=baseapp", addr1.String(), unbondedVal2.OperatorAddress, delegationCoinAmt),
			fmt.Sprintf("INF Undelegate delegator %v from validator %v of all shares (%v). module=baseapp", addr2.String(), unbondedVal2.OperatorAddress, delegationCoinAmt),
			"INF A total of 2 inactive (unbonded) validators have had all their delegators removed. module=baseapp",
		}
		s.ExecuteAndAssertLogs(runner, expectedLogLines, nil, false, runnerName)

		validators, err = s.app.StakingKeeper.GetAllValidators(s.ctx)
		s.Require().NoError(err, "GetAllValidators")
		s.Assert().Len(validators, 1, "GetAllValidators after %s", runnerName)
		ubd, err := s.app.StakingKeeper.GetUnbondingDelegation(s.ctx, addr1, unbondedVal1Addr)
		s.Assert().NoError(err, "GetUnbondingDelegation(addr1) found")
		if s.Assert().Len(ubd.Entries, 1, "GetUnbondingDelegation(addr1) entries") {
			s.Assert().Equal(delegationCoin.Amount, ubd.Entries[0].Balance, "GetUnbondingDelegation(addr1) balance")
		}
		ubd, err = s.app.StakingKeeper.GetUnbondingDelegation(s.ctx, addr2, unbondedVal1Addr)
		s.Assert().NoError(err, "GetUnbondingDelegation(addr2) found")
		if s.Assert().Len(ubd.Entries, 1, "GetUnbondingDelegation(addr2) entries") {
			s.Assert().Equal(delegationCoin.Amount, ubd.Entries[0].Balance, "GetUnbondingDelegation(addr2) balance")
		}
	})

	s.Run("two unbonded validators one too recently", func() {
		// 2 unbonded validators, 1 under the inactive day count, should only remove one
		unbondedVal1 := s.CreateUnbondedValidator(s.startTime.Add(-30*24*time.Hour), stakingtypes.Unbonded)
		unbondedVal1Addr := s.GetOperatorAddr(unbondedVal1)
		s.DelegateToValidator(unbondedVal1Addr, addr1, delegationCoin)
		s.DelegateToValidator(unbondedVal1Addr, addr2, delegationCoin)
		var err error
		unbondedVal1, err = s.app.StakingKeeper.GetValidator(s.ctx, unbondedVal1Addr)
		s.Require().NoError(err, "Setup: GetValidator(unbondedVal1) found")
		s.Require().Equal(delegationCoinAmt.Add(delegationCoinAmt), unbondedVal1.DelegatorShares, "Setup: shares delegated to unbondedVal1")

		unbondedVal2 := s.CreateUnbondedValidator(s.startTime.Add(-20*24*time.Hour), stakingtypes.Unbonded)
		unbondedVal2Addr := s.GetOperatorAddr(unbondedVal2)
		s.DelegateToValidator(unbondedVal2Addr, addr1, delegationCoin)
		unbondedVal2, err = s.app.StakingKeeper.GetValidator(s.ctx, unbondedVal2Addr)
		s.Require().NoError(err, "Setup: GetValidator(unbondedVal2) found")
		s.Require().Equal(delegationCoinAmt, unbondedVal2.DelegatorShares, "Setup: shares delegated to unbondedVal1")
		validators, err := s.app.StakingKeeper.GetAllValidators(s.ctx)
		s.Require().NoError(err, "GetAllValidators")
		s.Require().Len(validators, 3, "Setup: GetAllValidators should have: 1 bonded, 1 recently unbonded, 1 old unbonded")

		expectedLogLines := []string{
			LogMsgRemoveInactiveValidatorDelegations,
			"INF Threshold: 21 days module=baseapp",
			fmt.Sprintf("INF Validator %v has been inactive (unbonded) for %d days and will be removed. module=baseapp", unbondedVal1.OperatorAddress, 30),
			fmt.Sprintf("INF Undelegate delegator %v from validator %v of all shares (%v). module=baseapp", addr1.String(), unbondedVal1.OperatorAddress, delegationCoinAmt),
			fmt.Sprintf("INF Undelegate delegator %v from validator %v of all shares (%v). module=baseapp", addr2.String(), unbondedVal1.OperatorAddress, delegationCoinAmt),
			"INF A total of 1 inactive (unbonded) validators have had all their delegators removed. module=baseapp",
		}
		notExpectedLogLines := []string{
			fmt.Sprintf("Validator %v has been inactive (unbonded).", unbondedVal2.OperatorAddress),
			fmt.Sprintf("Undelegate delegator %v from validator %v", addr1.String(), unbondedVal2.OperatorAddress),
			fmt.Sprintf("Undelegate delegator %v from validator %v", addr2.String(), unbondedVal2.OperatorAddress),
		}
		s.ExecuteAndAssertLogs(runner, expectedLogLines, notExpectedLogLines, false, runnerName)

		validators, err = s.app.StakingKeeper.GetAllValidators(s.ctx)
		s.Require().NoError(err, "GetAllValidators")
		s.Assert().Len(validators, 2, "GetAllValidators after %s", runnerName)
		ubd, err := s.app.StakingKeeper.GetUnbondingDelegation(s.ctx, addr1, unbondedVal1Addr)
		s.Assert().NoError(err, "GetUnbondingDelegation(addr1) found")
		if s.Assert().Len(ubd.Entries, 1, "GetUnbondingDelegation(addr1) entries") {
			s.Assert().Equal(delegationCoin.Amount, ubd.Entries[0].Balance, "GetUnbondingDelegation(addr1) balance")
		}
		ubd, err = s.app.StakingKeeper.GetUnbondingDelegation(s.ctx, addr2, unbondedVal1Addr)
		s.Assert().NoError(err, "GetUnbondingDelegation(addr2) found")
		if s.Assert().Len(ubd.Entries, 1, "GetUnbondingDelegation(addr2) entries") {
			s.Assert().Equal(delegationCoin.Amount, ubd.Entries[0].Balance, "GetUnbondingDelegation(addr2) balance")
		}
	})

	s.Run("unbonded without delegators", func() {
		// create a unbonded validator without delegators, should not remove
		unbondedVal1 := s.CreateUnbondedValidator(s.startTime.Add(-30*24*time.Hour), stakingtypes.Unbonded)
		validators, err := s.app.StakingKeeper.GetAllValidators(s.ctx)
		s.Require().NoError(err, "GetAllValidators")
		s.Require().Len(validators, 3, "Setup: GetAllValidators should have: 1 bonded, 1 recently unbonded, 1 empty unbonded")

		expectedLogLines := []string{
			LogMsgRemoveInactiveValidatorDelegations,
			"INF Threshold: 21 days module=baseapp",
			fmt.Sprintf("INF Validator %v has been inactive (unbonded) for %d days and will be removed. module=baseapp", unbondedVal1.OperatorAddress, 30),
			"INF A total of 1 inactive (unbonded) validators have had all their delegators removed. module=baseapp",
		}
		s.ExecuteAndAssertLogs(runner, expectedLogLines, nil, true, runnerName)

		validators, err = s.app.StakingKeeper.GetAllValidators(s.ctx)
		s.Require().NoError(err, "GetAllValidators")
		s.Assert().Len(validators, 3, "GetAllValidators after %s", runnerName)
	})
}

func (s *UpgradeTestSuite) TestConvertFinishedVestingAccountsToBase() {
	stakeCoins := func(amt int64) sdk.Coins {
		return sdk.Coins{sdk.NewInt64Coin("stake", amt)}
	}

	pivotTime := time.Date(2020, 4, 20, 16, 20, 0, 0, time.UTC).UTC()
	reallyOldTime := time.Date(1999, 12, 31, 59, 59, 59, 999999999, time.UTC).UTC()
	now := pivotTime.Unix()
	thePast := pivotTime.Add(time.Hour * 24 * -100).Unix()
	oneDayAgo := pivotTime.Add(time.Hour * -24).Unix()
	oneSecAgo := pivotTime.Add(time.Second * -1).Unix()
	oneSecFromNow := pivotTime.Add(time.Second).Unix()
	theFuture := pivotTime.Add(time.Hour * 24 * 1000).Unix()

	// newContinuousVestingAccount returns an acctSetup func for creating a continuous vesting account.
	newContinuousVestingAccount := func(origVest sdk.Coins, startTime, endTime int64) func(acct *authtypes.BaseAccount) (sdk.AccountI, error) {
		return func(acct *authtypes.BaseAccount) (sdk.AccountI, error) {
			return vesting.NewContinuousVestingAccount(acct, origVest, startTime, endTime)
		}
	}

	// newDelayedVestingAccount returns an acctSetup func for creating a delayed vesting account.
	newDelayedVestingAccount := func(origVest sdk.Coins, endTime int64) func(acct *authtypes.BaseAccount) (sdk.AccountI, error) {
		return func(acct *authtypes.BaseAccount) (sdk.AccountI, error) {
			return vesting.NewDelayedVestingAccount(acct, origVest, endTime)
		}
	}

	// newPeriodicVestingAccount returns an acctSetup func for creating a periodic vesting account.
	newPeriodicVestingAccount := func(origVest sdk.Coins, startTime int64, periods vesting.Periods) func(acct *authtypes.BaseAccount) (sdk.AccountI, error) {
		return func(acct *authtypes.BaseAccount) (sdk.AccountI, error) {
			return vesting.NewPeriodicVestingAccount(acct, origVest, startTime, periods)
		}
	}

	// newPermanentLockedAccount returns an acctSetup func for creating a permanent locked account.
	newPermanentLockedAccount := func(origVest sdk.Coins) func(acct *authtypes.BaseAccount) (sdk.AccountI, error) {
		return func(acct *authtypes.BaseAccount) (sdk.AccountI, error) {
			return vesting.NewPermanentLockedAccount(acct, origVest)
		}
	}

	tests := []*struct {
		name      string
		noPK      bool
		seq       uint64
		expConv   bool
		acctSetup func(baseAcct *authtypes.BaseAccount) (sdk.AccountI, error)
		addr      sdk.AccAddress
		baseAcct  *authtypes.BaseAccount
		origAcct  sdk.AccountI
		expAcct   sdk.AccountI
	}{
		{name: "base account: no pubkey, no sequence", noPK: true, seq: 0},
		{name: "base account: no pubkey, with sequence", noPK: true, seq: 5},
		{name: "base account: with pubkey, no sequence", noPK: false, seq: 0},
		{name: "base account: with pubkey, with sequence", noPK: false, seq: 12},
		{name: "fee_collector module account", addr: authtypes.NewModuleAddress("fee_collector")},
		{
			name: "permanent locked: no pubkey, no sequence",
			noPK: true, seq: 0,
			acctSetup: newPermanentLockedAccount(stakeCoins(500000)),
		},
		{
			name: "permanent locked: no pubkey, with sequence",
			noPK: true, seq: 41,
			acctSetup: newPermanentLockedAccount(stakeCoins(700000)),
		},
		{
			name: "permanent locked: with pubkey, no sequence",
			noPK: false, seq: 0,
			acctSetup: newPermanentLockedAccount(stakeCoins(300000)),
		},
		{
			name: "permanent locked: with pubkey, with sequence",
			noPK: false, seq: 83,
			acctSetup: newPermanentLockedAccount(stakeCoins(400000)),
		},
		{
			name: "continuous vesting: finished 1 second ago",
			seq:  177, expConv: true,
			acctSetup: newContinuousVestingAccount(stakeCoins(800000), thePast, oneSecAgo),
		},
		{
			name: "continuous vesting: finishes now",
			seq:  212, expConv: true,
			acctSetup: newContinuousVestingAccount(stakeCoins(700000), thePast, now),
		},
		{
			name: "continuous vesting: already started, not finished",
			seq:  41, expConv: false,
			acctSetup: newContinuousVestingAccount(stakeCoins(600000), thePast, oneSecFromNow),
		},
		{
			name: "continuous vesting: not started yet",
			seq:  18918, expConv: false,
			acctSetup: newContinuousVestingAccount(stakeCoins(850000), oneSecFromNow, theFuture),
		},
		{
			name: "delayed vesting: finished 1 second ago",
			seq:  71, expConv: true,
			acctSetup: newDelayedVestingAccount(stakeCoins(870000), oneSecAgo),
		},
		{
			name: "delayed vesting: finishes now",
			noPK: true, seq: 661, expConv: true,
			acctSetup: newDelayedVestingAccount(stakeCoins(870070), now),
		},
		{
			name: "delayed vesting: finishes in 1 second",
			seq:  661, expConv: false,
			acctSetup: newDelayedVestingAccount(stakeCoins(840000), oneSecFromNow),
		},
		{
			name: "periodic vesting: no periods finished",
			seq:  5551, expConv: false,
			acctSetup: newPeriodicVestingAccount(stakeCoins(500000), thePast, []vesting.Period{
				{Length: oneSecFromNow - thePast, Amount: stakeCoins(100000)},
				{Length: theFuture - oneSecFromNow, Amount: stakeCoins(400000)},
			}),
		},
		{
			name: "periodic vesting: first of two periods finishes now",
			seq:  3412, expConv: false,
			acctSetup: newPeriodicVestingAccount(stakeCoins(500500), thePast, []vesting.Period{
				{Length: now - thePast, Amount: stakeCoins(100400)},
				{Length: theFuture - now, Amount: stakeCoins(400100)},
			}),
		},
		{
			name: "periodic vesting: finishes in 1 second",
			seq:  1255, expConv: false,
			acctSetup: newPeriodicVestingAccount(stakeCoins(500050), thePast, []vesting.Period{
				{Length: oneDayAgo - thePast, Amount: stakeCoins(100040)},
				{Length: oneSecFromNow - oneDayAgo, Amount: stakeCoins(400010)},
			}),
		},
		{
			name: "periodic vesting: finishes now",
			seq:  9811, expConv: true,
			acctSetup: newPeriodicVestingAccount(stakeCoins(500050), thePast, []vesting.Period{
				{Length: oneDayAgo - thePast, Amount: stakeCoins(100040)},
				{Length: now - oneDayAgo, Amount: stakeCoins(400010)},
			}),
		},
		{
			name: "periodic vesting: finished 1 second ago",
			seq:  7111, expConv: true,
			acctSetup: newPeriodicVestingAccount(stakeCoins(505000), thePast, []vesting.Period{
				{Length: oneDayAgo - thePast, Amount: stakeCoins(102000)},
				{Length: oneSecAgo - oneDayAgo, Amount: stakeCoins(403000)},
			}),
		},
	}

	// Set up all the tests cases. Set the addr, baseAcct, origAcct, and expAcct fields, creating the accounts as needed.
	acctBalance := stakeCoins(1000000)
	expConvCount := 0
	setupOK := s.Run("account setup", func() {
		for _, tc := range tests {
			s.Run(tc.name, func() {
				if len(tc.addr) > 0 {
					tc.origAcct = s.app.AccountKeeper.GetAccount(s.ctx, tc.addr)
					// Not doing anything with tc.baseAcct since it shouldn't be needed for this case.
					tc.expAcct = tc.origAcct
					return
				}

				privKey := secp256k1.GenPrivKey()
				pubKey := privKey.PubKey()
				tc.addr = sdk.AccAddress(pubKey.Address())
				err := testutil.FundAccount(s.ctx, s.app.BankKeeper, tc.addr, acctBalance)
				s.LogIfError(err, "FundAccount(..., %q)", acctBalance.String())

				tc.origAcct = s.app.AccountKeeper.GetAccount(s.ctx, tc.addr)
				if !tc.noPK {
					err = tc.origAcct.SetPubKey(pubKey)
					s.Require().NoError(err, "acctI.SetPubKey(pubKey)")
				}

				s.Require().IsType(tc.baseAcct, tc.origAcct, "origAcct after funding")
				tc.baseAcct = tc.origAcct.(*authtypes.BaseAccount)
				tc.baseAcct.Sequence = tc.seq

				if tc.acctSetup == nil {
					tc.origAcct = tc.baseAcct
				} else {
					tc.origAcct, err = tc.acctSetup(tc.baseAcct)
					s.Require().NoError(err, "tc.acctSetup(...)")
				}

				s.app.AccountKeeper.SetAccount(s.ctx, tc.origAcct)

				tc.expAcct = tc.origAcct
				if tc.expConv {
					expConvCount++
					tc.expAcct = tc.baseAcct
				}
			})
		}

		s.Require().NotZero(expConvCount, "count of accounts expected to be converted.")
	})

	var err error
	runner := func() {
		err = convertFinishedVestingAccountsToBase(s.ctx, s.app)
	}

	s.Run("no accounts to convert", func() {
		if !setupOK {
			s.T().Skip("Skipping due to problem with setup.")
		}
		origCtx := s.ctx
		defer func() {
			s.ctx = origCtx
		}()
		s.ctx = s.ctx.WithBlockTime(reallyOldTime)

		expBals := s.getAllSpendable()

		expInLog := []string{
			LogMsgConvertFinishedVestingAccountsToBase,
			"INF No completed vesting accounts found. module=baseapp",
			"INF Done converting completed vesting accounts into base accounts. module=baseapp",
		}
		s.ExecuteAndAssertLogs(runner, expInLog, nil, true, "convertFinishedVestingAccountsToBase")
		s.Require().NoError(err, "convertFinishedVestingAccountsToBase")

		for _, tc := range tests {
			s.Run(tc.name, func() {
				acct := s.app.AccountKeeper.GetAccount(s.ctx, tc.addr)
				s.Require().NotNil(acct, "GetAccount(%q)", tc.addr.String())
				// Should still be the original since nothing was converted.
				s.Assert().Equal(tc.origAcct, acct, "GetAccount(%q) result", tc.addr.String())
			})
		}

		s.assertAllSpendable(expBals)
	})

	s.Run("with accounts to convert", func() {
		if !setupOK {
			s.T().Skip("Skipping due to problem with setup.")
		}
		origCtx := s.ctx
		defer func() {
			s.ctx = origCtx
		}()
		s.ctx = s.ctx.WithBlockTime(pivotTime)

		expBals := s.getAllSpendable()

		expInLog := []string{
			LogMsgConvertFinishedVestingAccountsToBase,
			fmt.Sprintf("INF Found %d completed vesting accounts. Updating them now. module=baseapp", expConvCount),
			"INF Done converting completed vesting accounts into base accounts. module=baseapp",
		}
		s.ExecuteAndAssertLogs(runner, expInLog, nil, true, "convertFinishedVestingAccountsToBase")
		s.Assert().NoError(err, "convertFinishedVestingAccountsToBase")

		for _, tc := range tests {
			s.Run(tc.name, func() {
				acct := s.app.AccountKeeper.GetAccount(s.ctx, tc.addr)
				s.Require().NotNil(acct, "GetAccount(%q)", tc.addr.String())
				s.Assert().Equal(tc.expAcct, acct, "GetAccount(%q) result", tc.addr.String())
			})
		}

		s.assertAllSpendable(expBals)
	})
}

func (s *UpgradeTestSuite) TestUnlockVestingAccounts() {
	var addrs []sdk.AccAddress
	newAddr := func() sdk.AccAddress {
		addr := sdk.AccAddress(fmt.Sprintf("addrs[%d]____________", len(addrs))[:20])
		addrs = append(addrs, addr)
		return addr
	}
	type expectedAcct struct {
		name string
		addr sdk.AccAddress
		orig sdk.AccountI
		exp  sdk.AccountI
	}
	var expectedAccts []expectedAcct
	expect := func(name string, addr sdk.AccAddress, orig, exp sdk.AccountI) {
		expectedAccts = append(expectedAccts, expectedAcct{name: name, addr: addr, orig: orig, exp: exp})
	}
	saveAcct := func(acct sdk.AccountI) sdk.AccountI {
		acct = s.app.AccountKeeper.NewAccount(s.ctx, acct)
		s.app.AccountKeeper.SetAccount(s.ctx, acct)
		return s.app.AccountKeeper.GetAccount(s.ctx, acct.GetAddress())
	}

	baseAddr := newAddr()
	baseAcct := authtypes.NewBaseAccountWithAddress(baseAddr)
	baseAcct.Sequence = 5
	baseAcctI := saveAcct(baseAcct)
	expect("base", baseAddr, baseAcct, baseAcct)

	vestContAddr := newAddr()
	vestContAcct, err := vesting.NewContinuousVestingAccount(
		authtypes.NewBaseAccountWithAddress(vestContAddr),
		sdk.NewCoins(sdk.NewInt64Coin("banana", 12)),
		s.ctx.BlockTime().Add(10*time.Second).Unix(),
		s.ctx.BlockTime().Add(100*time.Hour).Unix(),
	)
	s.Require().NoError(err, "NewContinuousVestingAccount")
	vestContAcct.Sequence = 3
	vestContAcctI := saveAcct(vestContAcct)
	expect("continuous", vestContAddr, vestContAcct, vestContAcct.BaseAccount)

	vestDelAddr := newAddr()
	vestDelAcct, err := vesting.NewDelayedVestingAccount(
		authtypes.NewBaseAccountWithAddress(vestDelAddr),
		sdk.NewCoins(sdk.NewInt64Coin("pear", 27)),
		s.ctx.BlockTime().Add(50*time.Minute).Unix(),
	)
	s.Require().NoError(err, "NewDelayedVestingAccount")
	vestDelAcct.Sequence = 12
	vestDelAcctI := saveAcct(vestDelAcct)
	expect("delayed", vestDelAddr, vestDelAcct, vestDelAcct.BaseAccount)

	vestPerAddr := newAddr()
	vestPerAcct, err := vesting.NewPeriodicVestingAccount(
		authtypes.NewBaseAccountWithAddress(vestPerAddr),
		sdk.NewCoins(sdk.NewInt64Coin("peach", 15)),
		s.ctx.BlockTime().Add(50*time.Minute).Unix(),
		vesting.Periods{
			{Length: 20 * 60, Amount: sdk.NewCoins(sdk.NewInt64Coin("peach", 5))},
			{Length: 30 * 60, Amount: sdk.NewCoins(sdk.NewInt64Coin("peach", 10))},
		},
	)
	s.Require().NoError(err, "NewPeriodicVestingAccount")
	vestPerAcct.Sequence = 6
	vestPerAcctI := saveAcct(vestPerAcct)
	expect("periodic", vestPerAddr, vestPerAcct, vestPerAcct.BaseAccount)

	permLockAddr := newAddr()
	permLockAcct, err := vesting.NewPermanentLockedAccount(
		authtypes.NewBaseAccountWithAddress(permLockAddr),
		sdk.NewCoins(sdk.NewInt64Coin("banana", 99)),
	)
	s.Require().NoError(err, "NewPermanentLockedAccount")
	permLockAcct.Sequence = 19
	permLockAcctI := saveAcct(permLockAcct)
	expect("permanent locked", permLockAddr, permLockAcct, permLockAcct.BaseAccount)

	modAddr := s.app.AccountKeeper.GetModuleAddress("marker")
	modAcct := s.app.AccountKeeper.GetModuleAccount(s.ctx, "marker")
	addrs = append(addrs, modAddr)
	expect("module", modAddr, modAcct, modAcct)

	unknownAddr := newAddr()
	expect("unknown", unknownAddr, nil, nil)

	expLogLines := []string{
		"INF Unlocking select vesting accounts.",
		"INF Identified 7 accounts to unlock.",
		fmt.Sprintf("ERR Could not unlock vesting account. "+
			"error=\"could not unlock account %s: unsupported account type *types.BaseAccount: invalid type\" "+
			"account_number=%d address=%s module=hold original_type=*types.BaseAccount",
			baseAddr, baseAcctI.GetAccountNumber(), baseAddr),
		fmt.Sprintf("INF Unlocked vesting account. "+
			"account_number=%d address=%s module=hold original_type=*types.ContinuousVestingAccount",
			vestContAcctI.GetAccountNumber(), vestContAddr),
		fmt.Sprintf("INF Unlocked vesting account. "+
			"account_number=%d address=%s module=hold original_type=*types.DelayedVestingAccount",
			vestDelAcctI.GetAccountNumber(), vestDelAddr),
		fmt.Sprintf("INF Unlocked vesting account. "+
			"account_number=%d address=%s module=hold original_type=*types.PeriodicVestingAccount",
			vestPerAcctI.GetAccountNumber(), vestPerAddr),
		fmt.Sprintf("INF Unlocked vesting account. "+
			"account_number=%d address=%s module=hold original_type=*types.PermanentLockedAccount",
			permLockAcctI.GetAccountNumber(), permLockAddr),
		fmt.Sprintf("ERR Could not unlock vesting account. "+
			"error=\"could not unlock account %s: unsupported account type *types.ModuleAccount: invalid type\" "+
			"account_number=%d address=%s module=hold original_type=*types.ModuleAccount",
			modAddr, modAcct.GetAccountNumber(), modAddr),
		fmt.Sprintf("ERR Could not unlock vesting account. "+
			"error=\"account \\\"%s\\\" does not exist: unknown address\" "+
			"address=%s module=hold",
			unknownAddr, unknownAddr),
		"INF Done unlocking select vesting accounts.",
		"",
	}

	var buffer bytes.Buffer
	logger := internal.NewBufferedDebugLogger(&buffer)
	ctx := s.ctx.WithLogger(logger)
	testFunc := func() {
		unlockVestingAccounts(ctx, s.app, addrs)
	}
	s.Require().NotPanics(testFunc, "unlockVestingAccounts")
	actLog := buffer.String()
	actLogLines := strings.Split(actLog, "\n")
	s.Assert().Equal(expLogLines, actLogLines, "Logged messages.")

	for _, tc := range expectedAccts {
		s.Run(tc.name, func() {
			acctI := s.app.AccountKeeper.GetAccount(ctx, tc.addr)
			s.Assert().Equal(tc.exp, acctI, "GetAccount result")
		})
	}
}

// Create strings with the log statements that start off the reusable upgrade functions.
var (
	LogMsgRunModuleMigrations                  = "INF Starting module migrations. This may take a significant amount of time to complete. Do not restart node. module=baseapp"
	LogMsgPruneIBCExpiredConsensusStates       = "INF Pruning expired consensus states for IBC. module=baseapp"
	LogMsgRemoveInactiveValidatorDelegations   = "INF Removing inactive validator delegations. module=baseapp"
	LogMsgConvertFinishedVestingAccountsToBase = "INF Converting completed vesting accounts into base accounts. module=baseapp"
)

func (s *UpgradeTestSuite) TestHibiscusRC1() {
	expInLog := []string{
		LogMsgRunModuleMigrations,
		LogMsgPruneIBCExpiredConsensusStates,
		LogMsgRemoveInactiveValidatorDelegations,
		"INF No consensus keys to rotate. module=baseapp",
		LogMsgConvertFinishedVestingAccountsToBase,
		"INF Removing orphaned fee grants. module=baseapp",
		"INF Fixing feegrant expiration queue. module=baseapp",
		"INF Deleting sessions without a scope. module=baseapp",
		"INF Creating exchange module account. module=baseapp",
	}
	s.AssertUpgradeHandlerLogs("hibiscus-rc1", expInLog, nil)
}

func (s *UpgradeTestSuite) TestHibiscus() {
	expInLog := []string{
		LogMsgRunModuleMigrations,
		LogMsgPruneIBCExpiredConsensusStates,
		LogMsgRemoveInactiveValidatorDelegations,
		"INF No consensus keys to rotate. module=baseapp",
		LogMsgConvertFinishedVestingAccountsToBase,
		"INF Removing orphaned fee grants. module=baseapp",
		"INF Fixing feegrant expiration queue. module=baseapp",
		"INF Deleting sessions without a scope. module=baseapp",
		"INF Creating exchange module account. module=baseapp",
		"INF Preparing affected accounts for recovery. module=baseapp",
		"INF Unsanctioning accounts. module=baseapp",
		"INF Skipping gov-only vault creation for chain \"\". module=baseapp",
	}
	s.AssertUpgradeHandlerLogs("hibiscus", expInLog, nil)
}

func (s *UpgradeTestSuite) TestRemoveOrphanedFeeGrants() {
	expiration := s.ctx.BlockTime().Add(24 * time.Hour)
	newAllowance := func(exp *time.Time) *feegrant.BasicAllowance {
		return &feegrant.BasicAllowance{SpendLimit: sdk.NewCoins(sdk.NewInt64Coin("stake", 10)), Expiration: exp}
	}
	grantees := []sdk.AccAddress{
		sdk.AccAddress("grantee_0___________"),
		sdk.AccAddress("grantee_1___________"),
		sdk.AccAddress("grantee_2___________"),
	}

	// A normal granter with an account. Its grants should be kept.
	existingGranter := s.CreateAndFundAccount(sdk.NewInt64Coin("stake", 1000))
	s.Require().NoError(s.app.FeeGrantKeeper.GrantAllowance(s.ctx, existingGranter, grantees[0], newAllowance(nil)), "GrantAllowance existing->0")
	s.Require().NoError(s.app.FeeGrantKeeper.GrantAllowance(s.ctx, existingGranter, grantees[1], newAllowance(&expiration)), "GrantAllowance existing->1")

	// A marker that issued fee grants, then got removed without revoking them (the old behavior).
	marker := markertypes.NewEmptyMarkerAccount("orphancoin", existingGranter.String(), []markertypes.AccessGrant{
		*markertypes.NewAccessGrant(existingGranter, []markertypes.Access{markertypes.Access_Admin}),
	})
	s.Require().NoError(marker.SetSupply(sdk.NewInt64Coin(marker.Denom, 1)), "SetSupply")
	s.Require().NoError(s.app.MarkerKeeper.AddMarkerAccount(s.ctx, marker), "AddMarkerAccount")
	markerAddr := marker.GetAddress()
	s.Require().NoError(s.app.FeeGrantKeeper.GrantAllowance(s.ctx, markerAddr, grantees[0], newAllowance(nil)), "GrantAllowance marker->0")
	s.Require().NoError(s.app.FeeGrantKeeper.GrantAllowance(s.ctx, markerAddr, grantees[2], newAllowance(&expiration)), "GrantAllowance marker->2")
	// The marker's GrantAllowance endpoint used to allow a marker to grant an allowance to itself.
	s.Require().NoError(s.app.FeeGrantKeeper.GrantAllowance(s.ctx, markerAddr, markerAddr, newAllowance(nil)), "GrantAllowance marker->marker")
	s.app.MarkerKeeper.RemoveMarker(s.ctx, marker)
	s.Require().False(s.app.AccountKeeper.HasAccount(s.ctx, markerAddr), "HasAccount(marker) after RemoveMarker")

	// A marker that still exists, but has a self-grant (with an expiration).
	liveMarker := markertypes.NewEmptyMarkerAccount("livecoin", existingGranter.String(), []markertypes.AccessGrant{
		*markertypes.NewAccessGrant(existingGranter, []markertypes.Access{markertypes.Access_Admin}),
	})
	s.Require().NoError(liveMarker.SetSupply(sdk.NewInt64Coin(liveMarker.Denom, 1)), "SetSupply live")
	s.Require().NoError(s.app.MarkerKeeper.AddMarkerAccount(s.ctx, liveMarker), "AddMarkerAccount live")
	liveMarkerAddr := liveMarker.GetAddress()
	s.Require().NoError(s.app.FeeGrantKeeper.GrantAllowance(s.ctx, liveMarkerAddr, liveMarkerAddr, newAllowance(&expiration)), "GrantAllowance live->live")

	// A granter that never had an account.
	noAcctGranter := sdk.AccAddress("no_account_granter__")
	s.Require().NoError(s.app.FeeGrantKeeper.GrantAllowance(s.ctx, noAcctGranter, grantees[1], newAllowance(nil)), "GrantAllowance noAcct->1")

	type grantKey struct{ granter, grantee string }
	getAllGrantsIn := func(ctx sdk.Context) []grantKey {
		var rv []grantKey
		err := s.app.FeeGrantKeeper.IterateAllFeeAllowances(ctx, func(grant feegrant.Grant) bool {
			rv = append(rv, grantKey{granter: grant.Granter, grantee: grant.Grantee})
			return false
		})
		s.Require().NoError(err, "IterateAllFeeAllowances")
		return rv
	}
	getAllGrants := func() []grantKey {
		return getAllGrantsIn(s.ctx)
	}
	keep := []grantKey{
		{granter: existingGranter.String(), grantee: grantees[0].String()},
		{granter: existingGranter.String(), grantee: grantees[1].String()},
	}
	remove := []grantKey{
		{granter: markerAddr.String(), grantee: grantees[0].String()},
		{granter: markerAddr.String(), grantee: grantees[2].String()},
		{granter: markerAddr.String(), grantee: markerAddr.String()},
		{granter: liveMarkerAddr.String(), grantee: liveMarkerAddr.String()},
		{granter: noAcctGranter.String(), grantee: grantees[1].String()},
	}
	s.Require().ElementsMatch(append(slices.Clone(keep), remove...), getAllGrants(), "fee grants before removeOrphanedFeeGrants")

	expInLog := []string{
		"INF Removing orphaned fee grants. module=baseapp",
		"INF Found 2 self fee grants. Deleting them now. module=baseapp",
		"INF Found 3 orphaned fee grants. Removing them now. module=baseapp",
		"INF Done removing orphaned fee grants. module=baseapp",
	}
	var err error
	runner := func() {
		err = removeOrphanedFeeGrants(s.ctx, s.app)
	}
	s.ExecuteAndAssertLogs(runner, expInLog, nil, true, "removeOrphanedFeeGrants")
	s.Require().NoError(err, "removeOrphanedFeeGrants")
	s.Assert().ElementsMatch(keep, getAllGrants(), "fee grants after removeOrphanedFeeGrants")

	// Pruning after the expiration should still work and only remove the kept grant that expires.
	// Do it in a cache context so it doesn't affect the rest of this test.
	pruneCtx, _ := s.ctx.WithBlockTime(expiration.Add(time.Hour)).CacheContext()
	s.Require().NoError(s.app.FeeGrantKeeper.RemoveExpiredAllowances(pruneCtx, 100), "RemoveExpiredAllowances")
	s.Assert().ElementsMatch(keep[:1], getAllGrantsIn(pruneCtx), "fee grants after pruning expired ones")

	// Running it again should find nothing.
	expInLog = []string{
		"INF Removing orphaned fee grants. module=baseapp",
		"INF No self fee grants found. module=baseapp",
		"INF No orphaned fee grants found. module=baseapp",
		"INF Done removing orphaned fee grants. module=baseapp",
	}
	s.ExecuteAndAssertLogs(runner, expInLog, nil, true, "removeOrphanedFeeGrants second time")
	s.Require().NoError(err, "removeOrphanedFeeGrants second time")
	s.Assert().ElementsMatch(keep, getAllGrants(), "fee grants after second removeOrphanedFeeGrants")
}

func (s *UpgradeTestSuite) TestFixFeegrantRevokeList() {
	newAddr := func() sdk.AccAddress { return sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address()) }
	addr1, addr2, addr3 := newAddr(), newAddr(), newAddr()
	exp1 := s.startTime.Add(24 * time.Hour).UTC()
	exp2 := s.startTime.Add(48 * time.Hour).UTC()
	exp3 := s.startTime.Add(72 * time.Hour).UTC()

	store := s.ctx.KVStore(s.app.GetKey(feegrant.StoreKey))
	queueKey := func(granter, grantee sdk.AccAddress, exp time.Time) []byte {
		return feegrant.FeeAllowancePrefixQueue(&exp, feegrant.FeeAllowanceKey(granter, grantee)[1:])
	}
	getQueueKeys := func() [][]byte {
		var rv [][]byte
		iter := storetypes.KVStorePrefixIterator(store, feegrant.FeeAllowanceQueueKeyPrefix)
		defer iter.Close()
		for ; iter.Valid(); iter.Next() {
			rv = append(rv, bytes.Clone(iter.Key()))
		}
		return rv
	}

	periodic := &feegrant.PeriodicAllowance{
		Basic:            feegrant.BasicAllowance{Expiration: &exp2},
		Period:           time.Hour,
		PeriodSpendLimit: sdk.NewCoins(sdk.NewInt64Coin("nhash", 100)),
		PeriodCanSpend:   sdk.NewCoins(sdk.NewInt64Coin("nhash", 100)),
	}
	allowedMsg, err := feegrant.NewAllowedMsgAllowance(periodic, []string{"/cosmos.bank.v1beta1.MsgSend"})
	s.Require().NoError(err, "NewAllowedMsgAllowance")

	grants := []struct {
		granter   sdk.AccAddress
		grantee   sdk.AccAddress
		allowance feegrant.FeeAllowanceI
	}{
		{granter: addr1, grantee: addr2, allowance: &feegrant.BasicAllowance{Expiration: &exp1}},
		{granter: addr1, grantee: addr3, allowance: allowedMsg},
		{granter: addr2, grantee: addr3, allowance: &feegrant.BasicAllowance{}},
	}
	for i, g := range grants {
		s.Require().NoError(s.app.FeeGrantKeeper.GrantAllowance(s.ctx, g.granter, g.grantee, g.allowance), "[%d]: GrantAllowance", i)
	}

	// Simulate the bug's effects: a stale entry left behind for a revoked grant,
	// and a missing entry for an existing grant (deleted by someone else's revoke).
	staleKey := queueKey(addr3, addr1, exp3)
	store.Set(staleKey, []byte{})
	store.Delete(queueKey(addr1, addr2, exp1))
	s.Require().Contains(getQueueKeys(), staleKey, "queue keys before fix")

	expQueueKeys := [][]byte{queueKey(addr1, addr2, exp1), queueKey(addr1, addr3, exp2)}
	slices.SortFunc(expQueueKeys, bytes.Compare)

	expInLog := []string{
		"INF Fixing feegrant expiration queue. module=baseapp",
		"INF Found 2 feegrants with an expiration. module=baseapp",
		"INF Deleted all (2) existing feegrant expiration queue entries. module=baseapp",
		"INF Wrote 2 feegrant expiration queue entries. module=baseapp",
		"INF Done fixing feegrant expiration queue. module=baseapp",
	}
	s.ExecuteAndAssertLogs(func() { fixFeegrantRevokeList(s.ctx, s.app) }, expInLog, nil, true, "fixFeegrantRevokeList")

	s.Assert().Equal(expQueueKeys, getQueueKeys(), "queue keys after fix")

	// Make sure the allowances themselves weren't changed.
	for i, g := range grants {
		actual, err := s.app.FeeGrantKeeper.GetAllowance(s.ctx, g.granter, g.grantee)
		if s.Assert().NoError(err, "[%d]: GetAllowance", i) {
			s.Assert().Equal(g.allowance, actual, "[%d]: GetAllowance", i)
		}
	}
}

func (s *UpgradeTestSuite) TestCreateExchangeModuleAccount() {
	addr := authtypes.NewModuleAddress(exchange.ModuleName)
	balance := sdk.NewCoins(sdk.NewInt64Coin("banana", 99))

	tests := []struct {
		name   string
		setup  func(ctx sdk.Context) sdk.AccountI
		expLog string
		expSeq uint64
	}{
		{
			name:   "no account",
			setup:  func(_ sdk.Context) sdk.AccountI { return nil },
			expLog: "INF Exchange module account created. module=baseapp",
		},
		{
			name: "already a module account",
			setup: func(ctx sdk.Context) sdk.AccountI {
				return s.app.AccountKeeper.GetModuleAccount(ctx, exchange.ModuleName)
			},
			expLog: "INF Exchange module account already exists. module=baseapp",
		},
		{
			name: "base account with funds",
			setup: func(ctx sdk.Context) sdk.AccountI {
				acct := s.app.AccountKeeper.NewAccountWithAddress(ctx, addr)
				s.Require().NoError(acct.SetSequence(3), "SetSequence")
				s.app.AccountKeeper.SetAccount(ctx, acct)
				// The address is now blocked, so fund another account and send directly (as could have happened pre-upgrade).
				funder := sdk.AccAddress("funder______________")
				s.Require().NoError(testutil.FundAccount(ctx, s.app.BankKeeper, funder, balance), "FundAccount")
				s.Require().NoError(s.app.BankKeeper.SendCoins(ctx, funder, addr, balance), "SendCoins")
				return acct
			},
			expLog: fmt.Sprintf("INF Converting existing *types.BaseAccount at %s into the exchange module account. module=baseapp", addr),
			expSeq: 3,
		},
	}

	for _, tc := range tests {
		s.Run(tc.name, func() {
			ctx, _ := s.ctx.CacheContext()
			if existing := s.app.AccountKeeper.GetAccount(ctx, addr); existing != nil {
				s.app.AccountKeeper.RemoveAccount(ctx, existing)
			}
			orig := tc.setup(ctx)
			origBal := s.app.BankKeeper.GetAllBalances(ctx, addr)

			expInLog := []string{
				"INF Creating exchange module account. module=baseapp",
				tc.expLog,
				"INF Done creating exchange module account. module=baseapp",
			}
			s.ExecuteAndAssertLogs(func() { createExchangeModuleAccount(ctx, s.app) }, expInLog, nil, true, "createExchangeModuleAccount")

			acct := s.app.AccountKeeper.GetAccount(ctx, addr)
			s.Require().NotNil(acct, "account after")
			macc, ok := acct.(sdk.ModuleAccountI)
			s.Require().True(ok, "account type %T is a ModuleAccountI", acct)
			s.Assert().Equal(exchange.ModuleName, macc.GetName(), "module account name")
			s.Assert().Empty(macc.GetPermissions(), "module account permissions")
			s.Assert().Nil(macc.GetPubKey(), "module account pubkey")
			if orig != nil {
				s.Assert().Equal(orig.GetAccountNumber(), macc.GetAccountNumber(), "account number")
			}
			s.Assert().Equal(tc.expSeq, macc.GetSequence(), "sequence")
			s.Assert().Equal(origBal.String(), s.app.BankKeeper.GetAllBalances(ctx, addr).String(), "balance")

			// The bank keeper must now be able to send to it without panicking.
			s.Assert().NotPanics(func() {
				s.app.AccountKeeper.GetModuleAccount(ctx, exchange.ModuleName)
			}, "GetModuleAccount after")
		})
	}
}

func (s *UpgradeTestSuite) TestPrepareAffectedAccountsForRecovery() {
	bondDenom, err := s.app.StakingKeeper.BondDenom(s.ctx)
	s.Require().NoError(err, "BondDenom")
	delCoin := sdk.NewInt64Coin(bondDenom, 10_000)
	delShares := sdkmath.LegacyNewDec(delCoin.Amount.Int64())

	// Only allow one unbonding entry per delegator/validator so we can make an undelegation fail.
	params, err := s.app.StakingKeeper.GetParams(s.ctx)
	s.Require().NoError(err, "GetParams")
	params.MaxEntries = 1
	s.Require().NoError(s.app.StakingKeeper.SetParams(s.ctx, params), "SetParams")

	val1 := s.GetOperatorAddr(s.CreateUnbondedValidator(s.startTime, stakingtypes.Unbonded))
	val2 := s.GetOperatorAddr(s.CreateUnbondedValidator(s.startTime, stakingtypes.Unbonded))
	val3 := s.GetOperatorAddr(s.CreateUnbondedValidator(s.startTime, stakingtypes.Unbonded))

	// addrStaked has two delegations and some rewards to claim.
	addrStaked := s.CreateAndFundAccount(sdk.NewInt64Coin(bondDenom, 1_000_000))
	s.DelegateToValidator(val1, addrStaked, delCoin)
	s.DelegateToValidator(val2, addrStaked, delCoin)

	// addrAlready is already sanctioned, and still has a delegation.
	addrAlready := s.CreateAndFundAccount(sdk.NewInt64Coin(bondDenom, 1_000_000))
	s.DelegateToValidator(val1, addrAlready, delCoin)
	s.Require().NoError(s.app.SanctionKeeper.SanctionAddresses(s.ctx, addrAlready), "SanctionAddresses(addrAlready)")

	// Rewards aren't paid for a delegation made in the same block, so move to the next block.
	s.ctx = s.ctx.WithBlockHeight(s.ctx.BlockHeight() + 1)
	// Only the fee denom can be sent to the distribution module, so the rewards are in that denom.
	rewardDenom := pioconfig.GetProvConfig().FeeDenom
	rewards := sdk.NewCoins(sdk.NewInt64Coin(rewardDenom, 1_000))
	s.Require().NoError(testutil.FundModuleAccount(s.ctx, s.app.BankKeeper, distrtypes.ModuleName, rewards), "FundModuleAccount")
	val2I, err := s.app.StakingKeeper.GetValidator(s.ctx, val2)
	s.Require().NoError(err, "GetValidator(val2)")
	s.Require().NoError(s.app.DistrKeeper.AllocateTokensToValidator(s.ctx, val2I, sdk.NewDecCoinsFromCoins(rewards...)), "AllocateTokensToValidator")

	// Someone else set addrStaked's rewards withdraw address. The rewards should still go to addrStaked.
	otherAddr := s.CreateAndFundAccount(sdk.NewInt64Coin(bondDenom, 1))
	s.Require().NoError(s.app.DistrKeeper.SetWithdrawAddr(s.ctx, addrStaked, otherAddr), "SetWithdrawAddr(addrStaked, otherAddr)")

	// addrNoStake has nothing delegated (most of the accounts).
	addrNoStake := s.CreateAndFundAccount(sdk.NewInt64Coin(bondDenom, 1_000))

	// addrTemp only has a temporary sanction (from a gov proposal); it should become permanent.
	addrTemp := s.CreateAndFundAccount(sdk.NewInt64Coin(bondDenom, 1_000))
	s.Require().NoError(s.app.SanctionKeeper.AddTemporarySanction(s.ctx, 7, addrTemp), "AddTemporarySanction(addrTemp)")

	// addrFails already has an unbonding entry with val3, so undelegating the rest will fail. It still gets sanctioned.
	addrFails := s.CreateAndFundAccount(sdk.NewInt64Coin(bondDenom, 1_000_000))
	s.DelegateToValidator(val3, addrFails, delCoin)
	_, _, err = s.app.StakingKeeper.Undelegate(s.ctx, addrFails, val3, sdkmath.LegacyNewDec(100))
	s.Require().NoError(err, "Setup: Undelegate(addrFails, val3)")

	// addrModule is a module account, which can't be sanctioned.
	addrModule := authtypes.NewModuleAddress(distrtypes.ModuleName)

	// addrLast is after the failures, to show that processing keeps going.
	addrLast := s.CreateAndFundAccount(sdk.NewInt64Coin(bondDenom, 1_000_000))
	s.DelegateToValidator(val2, addrLast, delCoin)

	otherBalBefore := s.app.BankKeeper.GetBalance(s.ctx, otherAddr, rewardDenom)
	stakedBalBefore := s.app.BankKeeper.GetBalance(s.ctx, addrStaked, rewardDenom)
	lastBalBefore := s.app.BankKeeper.GetBalance(s.ctx, addrLast, bondDenom)

	addrs := []sdk.AccAddress{addrStaked, addrAlready, addrNoStake, addrTemp, addrFails, addrModule, addrLast}
	em := sdk.NewEventManager()
	s.ctx = s.ctx.WithEventManager(em)
	runner := func() {
		prepareAffectedAccountsForRecovery(s.ctx, s.app, addrs)
	}
	expInLog := []string{
		"INF Preparing affected accounts for recovery. module=baseapp",
		"INF Identified 7 affected accounts. module=baseapp",
		fmt.Sprintf("INF Reset the rewards withdraw address for %s (was %s). module=baseapp", addrStaked, otherAddr),
		fmt.Sprintf("INF Sanctioned %s. module=baseapp", addrStaked),
		fmt.Sprintf("INF Account %s is already sanctioned. module=baseapp", addrAlready),
		fmt.Sprintf("INF Account %s does not have any delegations. module=baseapp", addrNoStake),
		fmt.Sprintf("INF Sanctioned %s. module=baseapp", addrNoStake),
		fmt.Sprintf("INF Sanctioned %s. module=baseapp", addrTemp),
		fmt.Sprintf("ERR Failed to undelegate %s from validator %s: too many unbonding delegation entries for (delegator, validator) tuple. module=baseapp", addrFails, val3),
		fmt.Sprintf("INF Sanctioned %s. module=baseapp", addrFails),
		fmt.Sprintf("ERR Failed to sanction %s: %s: address cannot be sanctioned. module=baseapp", addrModule, addrModule),
		fmt.Sprintf("INF Sanctioned %s. module=baseapp", addrLast),
		"INF Done preparing affected accounts for recovery. Delegations undelegated: 4. Accounts sanctioned: 5. module=baseapp",
	}
	s.ExecuteAndAssertLogs(runner, expInLog, nil, true, "prepareAffectedAccountsForRecovery")

	// An unbond event is emitted for each successful undelegation (and not for the one that failed).
	stakingParams, err := s.app.StakingKeeper.GetParams(s.ctx)
	s.Require().NoError(err, "GetParams")
	completionTime := s.ctx.BlockTime().Add(stakingParams.UnbondingTime).Format(time.RFC3339)
	unbondEvent := func(delAddr sdk.AccAddress, valAddr sdk.ValAddress) sdk.Event {
		return sdk.NewEvent(
			stakingtypes.EventTypeUnbond,
			sdk.NewAttribute(stakingtypes.AttributeKeyValidator, valAddr.String()),
			sdk.NewAttribute(stakingtypes.AttributeKeyDelegator, delAddr.String()),
			sdk.NewAttribute(sdk.AttributeKeyAmount, delCoin.String()),
			sdk.NewAttribute(stakingtypes.AttributeKeyCompletionTime, completionTime),
		)
	}
	expUnbondEvents := sdk.Events{
		unbondEvent(addrStaked, val1),
		unbondEvent(addrStaked, val2),
		unbondEvent(addrAlready, val1),
		unbondEvent(addrLast, val2),
	}
	var actUnbondEvents sdk.Events
	for _, event := range em.Events() {
		if event.Type == stakingtypes.EventTypeUnbond {
			actUnbondEvents = append(actUnbondEvents, event)
		}
	}
	// The order of an account's delegations depends on the validator addresses (which are random here), so ignore order.
	s.Assert().ElementsMatch(expUnbondEvents, actUnbondEvents, "unbond events")

	getDelegations := func(addr sdk.AccAddress) []stakingtypes.Delegation {
		rv, err := s.app.StakingKeeper.GetDelegatorDelegations(s.ctx, addr, 100)
		s.Require().NoError(err, "GetDelegatorDelegations(%s)", addr)
		return rv
	}
	getUnbonding := func(addr sdk.AccAddress, val sdk.ValAddress) sdkmath.Int {
		ubd, err := s.app.StakingKeeper.GetUnbondingDelegation(s.ctx, addr, val)
		s.Require().NoError(err, "GetUnbondingDelegation(%s, %s)", addr, val)
		rv := sdkmath.ZeroInt()
		for _, entry := range ubd.Entries {
			rv = rv.Add(entry.Balance)
		}
		return rv
	}
	hasTempEntry := func(addr sdk.AccAddress) bool {
		found := false
		s.app.SanctionKeeper.IterateTemporaryEntries(s.ctx, addr, func(_ sdk.AccAddress, _ uint64, _ bool) bool {
			found = true
			return true
		})
		return found
	}

	// addrStaked: both delegations are unbonding, the rewards went to addrStaked (not otherAddr),
	// addrStaked is now its own rewards withdraw address, and it is sanctioned.
	s.Assert().Empty(getDelegations(addrStaked), "addrStaked delegations")
	s.Assert().Equal(delCoin.Amount, getUnbonding(addrStaked, val1), "addrStaked unbonding from val1")
	s.Assert().Equal(delCoin.Amount, getUnbonding(addrStaked, val2), "addrStaked unbonding from val2")
	s.Assert().Equal(stakedBalBefore.Add(rewards[0]).String(), s.app.BankKeeper.GetBalance(s.ctx, addrStaked, rewardDenom).String(),
		"addrStaked balance (should include the rewards)")
	s.Assert().Equal(otherBalBefore.String(), s.app.BankKeeper.GetBalance(s.ctx, otherAddr, rewardDenom).String(),
		"otherAddr balance (should not get the rewards)")
	stakedWithdrawAddr, err := s.app.DistrKeeper.GetDelegatorWithdrawAddr(s.ctx, addrStaked)
	s.Require().NoError(err, "GetDelegatorWithdrawAddr(addrStaked)")
	s.Assert().Equal(addrStaked.String(), stakedWithdrawAddr.String(), "addrStaked withdraw address after")

	// addrAlready: being sanctioned does not stop the undelegation.
	s.Assert().Empty(getDelegations(addrAlready), "addrAlready delegations")
	s.Assert().Equal(delCoin.Amount, getUnbonding(addrAlready, val1), "addrAlready unbonding from val1")

	// addrTemp: the temporary sanction is now permanent.
	s.Assert().False(hasTempEntry(addrTemp), "addrTemp has temporary sanction entries")

	// addrFails: the undelegation failed, so its delegation is unchanged.
	if failDels := getDelegations(addrFails); s.Assert().Len(failDels, 1, "addrFails delegations") {
		s.Assert().Equal(delShares.Sub(sdkmath.LegacyNewDec(100)), failDels[0].Shares, "addrFails delegation shares")
	}

	// addrModule: can't be sanctioned.
	s.Assert().False(s.app.SanctionKeeper.IsSanctionedAddr(s.ctx, addrModule), "addrModule is sanctioned")

	// addrLast: still processed after the failures.
	s.Assert().Empty(getDelegations(addrLast), "addrLast delegations")
	s.Assert().Equal(delCoin.Amount, getUnbonding(addrLast, val2), "addrLast unbonding from val2")

	for _, addr := range []sdk.AccAddress{addrStaked, addrAlready, addrNoStake, addrTemp, addrFails, addrLast} {
		s.Assert().True(s.app.SanctionKeeper.IsSanctionedAddr(s.ctx, addr), "%s is sanctioned", addr)
	}

	// When the unbonding finishes, the funds still get back to the (now sanctioned) account.
	sParams, err := s.app.StakingKeeper.GetParams(s.ctx)
	s.Require().NoError(err, "GetParams")
	s.ctx = s.ctx.WithBlockTime(s.ctx.BlockTime().Add(sParams.UnbondingTime + time.Second))
	_, err = s.app.StakingKeeper.CompleteUnbonding(s.ctx, addrLast, val2)
	s.Require().NoError(err, "CompleteUnbonding(addrLast, val2)")
	s.Assert().Equal(lastBalBefore.Add(delCoin).String(), s.app.BankKeeper.GetBalance(s.ctx, addrLast, bondDenom).String(),
		"addrLast balance after the unbonding completes")
}
func (s *UpgradeTestSuite) TestGetAffectedAccountsForRecovery() {
	// The test app does not use the mainnet "pb" HRP, so none of them should be returned here.
	s.Assert().Empty(getAffectedAccountsForRecovery(), "getAffectedAccountsForRecovery")
}

func TestAffectedAccounts(t *testing.T) {
	assert.Len(t, affectedAccounts, 130, "affectedAccounts")
	seen := make(map[string]int)
	for i, str := range affectedAccounts {
		addr, err := sdk.GetFromBech32(str, "pb")
		if assert.NoError(t, err, "[%d]: GetFromBech32(%q, \"pb\")", i, str) {
			assert.Len(t, addr, 20, "[%d]: %q address bytes", i, str)
		}
		if j, dup := seen[str]; dup {
			t.Errorf("[%d]: %q is a duplicate of [%d]", i, str, j)
		}
		seen[str] = i
	}
}

func (s *UpgradeTestSuite) TestUnsanctionAccounts() {
	newAddr := func() sdk.AccAddress { return sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address()) }

	// addrPerm is permanently sanctioned.
	addrPerm := newAddr()
	s.Require().NoError(s.app.SanctionKeeper.SanctionAddresses(s.ctx, addrPerm), "SanctionAddresses(addrPerm)")
	// addrTemp only has a temporary sanction (from a gov proposal).
	addrTemp := newAddr()
	s.Require().NoError(s.app.SanctionKeeper.AddTemporarySanction(s.ctx, 3, addrTemp), "AddTemporarySanction(addrTemp)")
	// addrNot is not sanctioned.
	addrNot := newAddr()
	// addrOther is sanctioned but not in the list, so it should stay sanctioned.
	addrOther := newAddr()
	s.Require().NoError(s.app.SanctionKeeper.SanctionAddresses(s.ctx, addrOther), "SanctionAddresses(addrOther)")

	hasTempEntry := func(addr sdk.AccAddress) bool {
		found := false
		s.app.SanctionKeeper.IterateTemporaryEntries(s.ctx, addr, func(_ sdk.AccAddress, _ uint64, _ bool) bool {
			found = true
			return true
		})
		return found
	}

	runner := func() {
		unsanctionAccounts(s.ctx, s.app, []sdk.AccAddress{addrPerm, addrTemp, addrNot})
	}
	expInLog := []string{
		"INF Unsanctioning accounts. module=baseapp",
		"INF Identified 3 accounts to unsanction. module=baseapp",
		fmt.Sprintf("INF Unsanctioned %s. module=baseapp", addrPerm),
		fmt.Sprintf("INF Unsanctioned %s. module=baseapp", addrTemp),
		fmt.Sprintf("INF Account %s is not sanctioned. module=baseapp", addrNot),
		"INF Done unsanctioning accounts. Accounts unsanctioned: 2. module=baseapp",
	}
	s.ExecuteAndAssertLogs(runner, expInLog, nil, true, "unsanctionAccounts")

	s.Assert().False(s.app.SanctionKeeper.IsSanctionedAddr(s.ctx, addrPerm), "addrPerm is sanctioned")
	s.Assert().False(s.app.SanctionKeeper.IsSanctionedAddr(s.ctx, addrTemp), "addrTemp is sanctioned")
	s.Assert().False(hasTempEntry(addrTemp), "addrTemp has temporary sanction entries")
	s.Assert().False(s.app.SanctionKeeper.IsSanctionedAddr(s.ctx, addrNot), "addrNot is sanctioned")
	s.Assert().True(s.app.SanctionKeeper.IsSanctionedAddr(s.ctx, addrOther), "addrOther is sanctioned")
}

func (s *UpgradeTestSuite) TestGetAccountsToUnsanction() {
	// The test app does not use the mainnet "pb" HRP, so none of them should be returned here.
	s.Assert().Empty(getAccountsToUnsanction(), "getAccountsToUnsanction()")
}

func TestAccountsToUnsanction(t *testing.T) {
	assert.Len(t, accountsToUnsanction, 1, "accountsToUnsanction")
	for i, str := range accountsToUnsanction {
		addr, err := sdk.GetFromBech32(str, "pb")
		if assert.NoError(t, err, "[%d]: GetFromBech32(%q, \"pb\")", i, str) {
			assert.Len(t, addr, 20, "[%d]: %q address bytes", i, str)
		}
		assert.NotContains(t, affectedAccounts, str, "[%d]: %q is also in affectedAccounts", i, str)
	}
}

func (s *UpgradeTestSuite) TestEnableGovOnlyVaultCreation() {
	tests := []struct {
		name     string
		chainID  string
		startOn  bool
		expOn    bool
		expInLog []string
	}{
		{
			name:    "mainnet with it off",
			chainID: vaulttypes.MainnetChainID,
			startOn: false,
			expOn:   true,
			expInLog: []string{
				"INF Enabling gov-only vault creation. module=baseapp",
				"INF Done enabling gov-only vault creation. module=baseapp",
			},
		},
		{
			name:    "mainnet with it already on",
			chainID: vaulttypes.MainnetChainID,
			startOn: true,
			expOn:   true,
			expInLog: []string{
				"INF Enabling gov-only vault creation. module=baseapp",
				"INF Gov-only vault creation is already enabled. module=baseapp",
			},
		},
		{
			name:     "testnet with it off",
			chainID:  vaulttypes.TestnetChainID,
			startOn:  false,
			expOn:    false,
			expInLog: []string{"INF Skipping gov-only vault creation for chain \"pio-testnet-1\". module=baseapp"},
		},
	}

	for _, tc := range tests {
		s.Run(tc.name, func() {
			ctx := s.ctx.WithChainID(tc.chainID)
			params, err := s.app.VaultKeeper.Params.Get(ctx)
			s.Require().NoError(err, "VaultKeeper.Params.Get before")
			params.GovOnlyVaultCreation = tc.startOn
			s.Require().NoError(s.app.VaultKeeper.Params.Set(ctx, params), "VaultKeeper.Params.Set")

			runner := func() {
				enableGovOnlyVaultCreation(ctx, s.app)
			}
			s.ExecuteAndAssertLogs(runner, tc.expInLog, nil, true, "enableGovOnlyVaultCreation")

			expParams := params
			expParams.GovOnlyVaultCreation = tc.expOn
			actParams, err := s.app.VaultKeeper.Params.Get(ctx)
			s.Require().NoError(err, "VaultKeeper.Params.Get after")
			s.Assert().Equal(expParams, actParams, "vault params after enableGovOnlyVaultCreation")
		})
	}
}
