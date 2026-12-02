package ibchooks_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/provenance-io/provenance/app"
	testutil "github.com/provenance-io/provenance/testutil/ibc"
	"github.com/provenance-io/provenance/x/ibchooks"
	markertypes "github.com/provenance-io/provenance/x/marker/types"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/cosmos/cosmos-sdk/baseapp"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/x/auth/vesting"
	vestingtypes "github.com/cosmos/cosmos-sdk/x/auth/vesting/types"

	transfertypes "github.com/cosmos/ibc-go/v10/modules/apps/transfer/types"
	clienttypes "github.com/cosmos/ibc-go/v10/modules/core/02-client/types"
	channeltypes "github.com/cosmos/ibc-go/v10/modules/core/04-channel/types"
	ibctesting "github.com/cosmos/ibc-go/v10/testing"
)

type MarkerHooksTestSuite struct {
	suite.Suite

	App         *app.App
	Ctx         sdk.Context
	QueryHelper *baseapp.QueryServiceTestHelper
	TestAccs    []sdk.AccAddress

	coordinator *ibctesting.Coordinator

	chainA *testutil.TestChain
	chainB *testutil.TestChain

	path *ibctesting.Path
}

func (suite *MarkerHooksTestSuite) SetupTest() {
	ibctesting.DefaultTestingAppInit = SetupSimAppFn(suite.T())
	suite.coordinator = ibctesting.NewCoordinator(suite.T(), 2)
	suite.chainA = &testutil.TestChain{
		TestChain: suite.coordinator.GetChain(ibctesting.GetChainID(1)),
	}
	suite.chainB = &testutil.TestChain{
		TestChain: suite.coordinator.GetChain(ibctesting.GetChainID(2)),
	}
	suite.path = NewTransferPath(suite.chainA, suite.chainB)
	suite.coordinator.Setup(suite.path)
}

func TestMarkerHooksTestSuite(t *testing.T) {
	suite.Run(t, new(MarkerHooksTestSuite))
}

func (suite *MarkerHooksTestSuite) makeMockPacket(denom, receiver, memo string, prevSequence uint64) channeltypes.Packet {
	packetData := transfertypes.FungibleTokenPacketData{
		Denom:    denom,
		Amount:   "1",
		Sender:   suite.chainB.SenderAccount.GetAddress().String(),
		Receiver: receiver,
		Memo:     memo,
	}

	return channeltypes.NewPacket(
		packetData.GetBytes(),
		prevSequence+1,
		suite.path.EndpointB.ChannelConfig.PortID,
		suite.path.EndpointB.ChannelID,
		suite.path.EndpointA.ChannelConfig.PortID,
		suite.path.EndpointA.ChannelID,
		clienttypes.NewHeight(0, 100),
		0,
	)
}

func (suite *MarkerHooksTestSuite) TestAddMarker() {
	// Compute IBC denoms dynamically since channel IDs vary between test runs.
	hamburgerIBCDenom, err := ibchooks.ExtractDenomFromPacketOnRecv(suite.makeMockPacket("fiftyfivehamburgers", "", "", 0))
	suite.Require().NoError(err, "ExtractDenomFromPacketOnRecv hamburgerIBCDenom")
	friesIBCDenom, err := ibchooks.ExtractDenomFromPacketOnRecv(suite.makeMockPacket("fiftyfivefries", "", "", 0))
	suite.Require().NoError(err, "ExtractDenomFromPacketOnRecv friesIBCDenom")
	tacosIBCDenom, err := ibchooks.ExtractDenomFromPacketOnRecv(suite.makeMockPacket("fiftyfivetacos", "", "", 0))
	suite.Require().NoError(err, "ExtractDenomFromPacketOnRecv tacosIBCDenom")
	ibcBeforeIBCDenom, err := ibchooks.ExtractDenomFromPacketOnRecv(suite.makeMockPacket("ibcdenombeforemiddleware", "", "", 0))
	suite.Require().NoError(err, "ExtractDenomFromPacketOnRecv ibcBeforeIBCDenom")

	// A denom that's coming back to this chain (prefixed with the packet's source port/channel), but with an
	// unparsable remainder, ends up as "ibc/a b", which has the "ibc/" prefix, but isn't a valid denom.
	badUnwoundDenom := fmt.Sprintf("%s/%s/ibc/a b", suite.path.EndpointB.ChannelConfig.PortID, suite.path.EndpointB.ChannelID)
	suite.chainA.GetProvenanceApp().BankKeeper.MintCoins(suite.chainA.GetContext(), markertypes.CoinPoolName, sdk.NewCoins(sdk.NewInt64Coin(ibcBeforeIBCDenom, 100)))
	address1 := sdk.AccAddress("address1")
	address2 := sdk.AccAddress("address2")
	markerHooks := ibchooks.NewMarkerHooks(suite.chainA.GetProvenanceApp().MarkerKeeper)
	testCases := []struct {
		name        string
		denom       string
		memo        string
		expErr      string
		expIbcDenom string
		expSupply   sdk.Coin
	}{
		{
			name:        "successfully process with empty memo",
			denom:       "fiftyfivehamburgers",
			memo:        "",
			expErr:      "",
			expIbcDenom: hamburgerIBCDenom,
			expSupply:   sdk.NewInt64Coin(hamburgerIBCDenom, 1),
		},
		{
			name:        "successfully process with non json memo",
			denom:       "fiftyfivehamburgers",
			memo:        "55 burger 55 fries...",
			expErr:      "",
			expIbcDenom: hamburgerIBCDenom,
			expSupply:   sdk.NewInt64Coin(hamburgerIBCDenom, 1),
		},
		{
			name:        "successfully process with non json marker part memo",
			denom:       "fiftyfivehamburgers",
			memo:        `{"marker":{random},"wasm":{"contract":"%1234","msg":{"echo":{"msg":"test"}}}}`,
			expErr:      "",
			expIbcDenom: hamburgerIBCDenom,
			expSupply:   sdk.NewInt64Coin(hamburgerIBCDenom, 1),
		},
		{
			name:        "old memo style with transfer auths",
			denom:       "fiftyfivefries",
			memo:        fmt.Sprintf(`{"marker":{"transfer-auths":["%s", "%s"]}}`, address1.String(), address2.String()),
			expErr:      "",
			expIbcDenom: friesIBCDenom,
			expSupply:   sdk.NewInt64Coin(friesIBCDenom, 1),
		},
		{
			name:        "invalid json is ignored",
			denom:       "fiftyfivetacos",
			memo:        fmt.Sprintf(`{"marker":{"transfer-auths":"%s"}}`, address1.String()),
			expIbcDenom: tacosIBCDenom,
			expSupply:   sdk.NewInt64Coin(tacosIBCDenom, 1),
		},
		{
			name:        "successfully process with ibc denom that existed before marker correctly adjust supply",
			denom:       "ibcdenombeforemiddleware",
			memo:        "",
			expErr:      "",
			expIbcDenom: ibcBeforeIBCDenom,
			expSupply:   sdk.NewInt64Coin(ibcBeforeIBCDenom, 101),
		},
		{
			name:   "unwound denom is invalid",
			denom:  badUnwoundDenom,
			memo:   "",
			expErr: "invalid denom: ibc/a b",
		},
	}

	for _, tc := range testCases {
		suite.T().Run(tc.name, func(t *testing.T) {
			packet := suite.makeMockPacket(tc.denom, "", tc.memo, 0)
			err := markerHooks.AddMarker(suite.chainA.GetContext(), packet, suite.chainA.GetProvenanceApp().IBCKeeper)
			if len(tc.expErr) > 0 {
				assert.EqualError(t, err, tc.expErr, "ProcessMarkerMemo() error")
			} else {
				assert.NoError(t, err)
				marker, err := suite.chainA.GetProvenanceApp().MarkerKeeper.GetMarkerByDenom(suite.chainA.GetContext(), tc.expIbcDenom)
				require.NoError(t, err, "GetMarkerByDenom should find "+tc.expErr)
				assert.Equal(t, tc.expIbcDenom, marker.GetDenom(), "Marker Denom should be ibc denom")
				assert.Equal(t, tc.expSupply, marker.GetSupply(), "Marker Supply should match expected")
				metadata, found := suite.chainA.GetProvenanceApp().BankKeeper.GetDenomMetaData(suite.chainA.GetContext(), tc.expIbcDenom)
				require.True(t, found, "GetDenomMetaData() not found for "+tc.expErr)
				assert.Equal(t, marker.GetDenom(), metadata.Base, "Metadata Base should equal marker denom")
				assert.Equal(t, "testchain2-1/"+tc.denom, metadata.Name, "Metadata Name should be chainid/denom")
				assert.Equal(t, "testchain2-1/"+tc.denom, metadata.Display, "Metadata Display should be chainid/denom")
				assert.Equal(t, tc.denom+" from testchain2-1", metadata.Description, "Metadata Description is incorrect")
				assert.Len(t, marker.GetAccessList(), 0, "Resulting access list does not equal expect length")
			}
		})
	}
}

// plantNonMarkerAccount creates a vesting account at the provided address the same way anyone could.
func (suite *MarkerHooksTestSuite) plantNonMarkerAccount(addr sdk.AccAddress) {
	pApp := suite.chainA.GetProvenanceApp()
	planter := suite.chainA.SenderAccount.GetAddress()
	amt := sdk.NewCoins(sdk.NewInt64Coin(sdk.DefaultBondDenom, 1))
	msg := vestingtypes.NewMsgCreateVestingAccount(planter, addr, amt, time.Now().Add(time.Hour).Unix(), false)
	_, err := vesting.NewMsgServerImpl(pApp.AccountKeeper, pApp.BankKeeper).CreateVestingAccount(suite.chainA.GetContext(), msg)
	suite.Require().NoError(err, "CreateVestingAccount(%s)", addr)
	_, err = pApp.MarkerKeeper.GetMarker(suite.chainA.GetContext(), addr)
	suite.Require().Error(err, "GetMarker(%s) after planting a non-marker account", addr)
}

func (suite *MarkerHooksTestSuite) TestAddMarkerSquattedMarkerAddr() {
	// Anyone can create a (non-marker) account at an ibc denom's marker address (e.g. with MsgCreateVestingAccount).
	// That account must not prevent the marker from being created when the denom is first received.
	pApp := suite.chainA.GetProvenanceApp()
	packet := suite.makeMockPacket("squatteddenom", "", "", 0)
	ibcDenom, err := ibchooks.ExtractDenomFromPacketOnRecv(packet)
	suite.Require().NoError(err, "ExtractDenomFromPacketOnRecv")
	suite.plantNonMarkerAccount(markertypes.MustGetMarkerAddress(ibcDenom))

	markerHooks := ibchooks.NewMarkerHooks(pApp.MarkerKeeper)
	err = markerHooks.AddMarker(suite.chainA.GetContext(), packet, pApp.IBCKeeper)
	suite.Require().NoError(err, "AddMarker")

	marker, err := pApp.MarkerKeeper.GetMarkerByDenom(suite.chainA.GetContext(), ibcDenom)
	suite.Require().NoError(err, "GetMarkerByDenom(%q)", ibcDenom)
	suite.Assert().Equal(ibcDenom, marker.GetDenom(), "marker denom")
}

func (suite *MarkerHooksTestSuite) TestOnRecvPacketSquattedMarkerAddr() {
	// Anyone can create a (non-marker) account at an ibc denom's marker address (e.g. with MsgCreateVestingAccount).
	// That account must not prevent that denom from being received.
	pApp := suite.chainA.GetProvenanceApp()
	receiver := suite.chainA.SenderAccount.GetAddress()
	packet := suite.makeMockPacket("squatteddenom", receiver.String(), "", 0)
	ibcDenom, err := ibchooks.ExtractDenomFromPacketOnRecv(packet)
	suite.Require().NoError(err, "ExtractDenomFromPacketOnRecv")
	suite.plantNonMarkerAccount(markertypes.MustGetMarkerAddress(ibcDenom))

	ctx := suite.chainA.GetContext()
	ack := pApp.TransferStack.OnRecvPacket(ctx, transfertypes.V1, packet, receiver)
	suite.Require().True(ack.Success(), "OnRecvPacket ack success, ack: %s", string(ack.Acknowledgement()))

	marker, err := pApp.MarkerKeeper.GetMarkerByDenom(ctx, ibcDenom)
	suite.Require().NoError(err, "GetMarkerByDenom(%q)", ibcDenom)
	suite.Assert().Equal(ibcDenom, marker.GetDenom(), "marker denom")
	bal := pApp.BankKeeper.GetBalance(ctx, receiver, ibcDenom)
	suite.Assert().Equal("1"+ibcDenom, bal.String(), "receiver balance")
}
