package rand

import (
	"math/rand"

	sdk "github.com/cosmos/cosmos-sdk/types"
	simtypes "github.com/cosmos/cosmos-sdk/types/simulation"
	"github.com/cosmos/cosmos-sdk/x/simulation"

	"github.com/provenance-io/provenance/internal/pioconfig"
)

// RandomFees is like simtypes.RandomFees except the fee will only be in the fee denom.
// If there's none of the fee denom in spendable, the fee will be empty.
func RandomFees(r *rand.Rand, ctx sdk.Context, spendable sdk.Coins) (sdk.Coins, error) {
	feeDenom := pioconfig.GetProvConfig().FeeDenom
	return simtypes.RandomFees(r, ctx, sdk.NewCoins(sdk.NewCoin(feeDenom, spendable.AmountOf(feeDenom))))
}

// GenAndDeliverTxWithRandFees is like simulation.GenAndDeliverTxWithRandFees except the fee will only be in the fee denom.
func GenAndDeliverTxWithRandFees(txCtx simulation.OperationInput) (simtypes.OperationMsg, []simtypes.FutureOperation, error) {
	account := txCtx.AccountKeeper.GetAccount(txCtx.Context, txCtx.SimAccount.Address)
	spendable := txCtx.Bankkeeper.SpendableCoins(txCtx.Context, account.GetAddress())

	coins, hasNeg := spendable.SafeSub(txCtx.CoinsSpentInMsg...)
	if hasNeg {
		return simtypes.NoOpMsg(txCtx.ModuleName, sdk.MsgTypeURL(txCtx.Msg), "message doesn't leave room for fees"), nil, nil
	}

	fees, err := RandomFees(txCtx.R, txCtx.Context, coins)
	if err != nil {
		return simtypes.NoOpMsg(txCtx.ModuleName, sdk.MsgTypeURL(txCtx.Msg), "unable to generate fees"), nil, err
	}
	return simulation.GenAndDeliverTx(txCtx, fees)
}
