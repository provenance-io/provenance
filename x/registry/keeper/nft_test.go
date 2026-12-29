package keeper_test

import (
	"cosmossdk.io/x/nft"

	"github.com/google/uuid"

	sdk "github.com/cosmos/cosmos-sdk/types"

	metadatatypes "github.com/provenance-io/provenance/x/metadata/types"
	"github.com/provenance-io/provenance/x/registry/keeper"
	"github.com/provenance-io/provenance/x/registry/types"
)

func (s *KeeperTestSuite) TestHasNFT() {
	tests := []struct {
		name     string
		setup    func() (string, string)
		expected bool
	}{
		{
			name: "nft exists in nft module",
			setup: func() (string, string) {
				return s.validNFTClass.Id, s.validNFT.Id
			},
			expected: true,
		},
		{
			name: "nft does not exist in nft module",
			setup: func() (string, string) {
				return "nonexistent-class", "nonexistent-nft"
			},
			expected: false,
		},
		{
			name: "different class, nft exists",
			setup: func() (string, string) {
				// Create another class and nft
				class := nft.Class{Id: "another-class"}
				s.nftKeeper.SaveClass(s.ctx, class)
				nftItem := nft.NFT{ClassId: class.Id, Id: "another-nft"}
				s.nftKeeper.Mint(s.ctx, nftItem, s.user1Addr)
				return class.Id, nftItem.Id
			},
			expected: true,
		},
	}

	for _, tc := range tests {
		s.Run(tc.name, func() {
			assetClassID, nftID := tc.setup()

			var result bool
			testFunc := func() {
				result = s.app.RegistryKeeper.HasNFT(s.ctx, &assetClassID, &nftID)
			}

			s.Require().NotPanics(testFunc, "HasNFT")
			s.Require().Equal(tc.expected, result, "HasNFT result")
		})
	}
}

func (s *KeeperTestSuite) TestAssetClassExists() {
	tests := []struct {
		name     string
		setup    func() string
		expected bool
	}{
		{
			name: "class exists in nft module",
			setup: func() string {
				return s.validNFTClass.Id
			},
			expected: true,
		},
		{
			name: "class does not exist",
			setup: func() string {
				return "nonexistent-class"
			},
			expected: false,
		},
		{
			name: "new class created",
			setup: func() string {
				class := nft.Class{Id: "new-class"}
				s.nftKeeper.SaveClass(s.ctx, class)
				return class.Id
			},
			expected: true,
		},
	}

	for _, tc := range tests {
		s.Run(tc.name, func() {
			assetClassID := tc.setup()

			var result bool
			testFunc := func() {
				result = s.app.RegistryKeeper.AssetClassExists(s.ctx, &assetClassID)
			}

			s.Require().NotPanics(testFunc, "AssetClassExists")
			s.Require().Equal(tc.expected, result, "AssetClassExists result")
		})
	}
}

func (s *KeeperTestSuite) TestGetNFTOwner() {
	tests := []struct {
		name         string
		setup        func() (string, string)
		expectedAddr string
	}{
		{
			name: "get owner from nft module",
			setup: func() (string, string) {
				return s.validNFTClass.Id, s.validNFT.Id
			},
			expectedAddr: s.user1,
		},
		{
			name: "get owner of newly minted nft",
			setup: func() (string, string) {
				class := nft.Class{Id: "owner-test-class"}
				s.nftKeeper.SaveClass(s.ctx, class)
				nftItem := nft.NFT{ClassId: class.Id, Id: "owner-test-nft"}
				s.nftKeeper.Mint(s.ctx, nftItem, s.user2Addr)
				return class.Id, nftItem.Id
			},
			expectedAddr: s.user2,
		},
		{
			name: "nonexistent nft returns nil",
			setup: func() (string, string) {
				return "nonexistent-class", "nonexistent-nft"
			},
			expectedAddr: "",
		},
	}

	for _, tc := range tests {
		s.Run(tc.name, func() {
			assetClassID, nftID := tc.setup()

			var owner string
			testFunc := func() {
				ownerAddr := s.app.RegistryKeeper.GetNFTOwner(s.ctx, &assetClassID, &nftID)
				if ownerAddr != nil {
					owner = ownerAddr.String()
				}
			}

			s.Require().NotPanics(testFunc, "GetNFTOwner")
			s.Require().Equal(tc.expectedAddr, owner, "GetNFTOwner result")
		})
	}
}
func (s *KeeperTestSuite) TestScopeShapedNFTIDOwnership() {
	specID := metadatatypes.ScopeSpecMetadataAddress(uuid.New())
	scopeID := metadatatypes.ScopeMetadataAddress(uuid.New())
	missingScopeID := metadatatypes.ScopeMetadataAddress(uuid.New())

	// user2 owns the metadata scope.
	s.Require().NoError(s.app.MetadataKeeper.SetScope(s.ctx, metadatatypes.Scope{
		ScopeId:           scopeID,
		SpecificationId:   specID,
		Owners:            []metadatatypes.Party{{Address: s.user2, Role: metadatatypes.PartyType_PARTY_TYPE_OWNER}},
		ValueOwnerAddress: s.user2,
	}), "SetScope")

	// user1 owns an x/nft that uses the scope's id as its nft id.
	victimClass := nft.Class{Id: "victim-class"}
	s.Require().NoError(s.nftKeeper.SaveClass(s.ctx, victimClass), "SaveClass")
	s.Require().NoError(s.nftKeeper.Mint(s.ctx, nft.NFT{ClassId: victimClass.Id, Id: scopeID.String()}, s.user1Addr), "Mint")

	tests := []struct {
		name     string
		classID  string
		nftID    string
		expHas   bool
		expOwner string
	}{
		{
			name:     "x/nft class with scope-shaped nft id: x/nft owner",
			classID:  victimClass.Id,
			nftID:    scopeID.String(),
			expHas:   true,
			expOwner: s.user1,
		},
		{
			name:     "other x/nft class with scope-shaped nft id: no nft, even though the scope exists",
			classID:  "other-class",
			nftID:    scopeID.String(),
			expHas:   false,
			expOwner: "",
		},
		{
			name:     "scope spec and scope: scope value owner",
			classID:  specID.String(),
			nftID:    scopeID.String(),
			expHas:   true,
			expOwner: s.user2,
		},
		{
			name:     "scope spec and missing scope: nothing",
			classID:  specID.String(),
			nftID:    missingScopeID.String(),
			expHas:   false,
			expOwner: "",
		},
		{
			name:     "scope spec and ordinary nft id: x/nft lookup",
			classID:  specID.String(),
			nftID:    s.validNFT.Id,
			expHas:   false,
			expOwner: "",
		},
	}

	for _, tc := range tests {
		s.Run(tc.name, func() {
			var has bool
			var owner sdk.AccAddress
			testFunc := func() {
				has = s.app.RegistryKeeper.HasNFT(s.ctx, &tc.classID, &tc.nftID)
				owner = s.app.RegistryKeeper.GetNFTOwner(s.ctx, &tc.classID, &tc.nftID)
			}
			s.Require().NotPanics(testFunc, "HasNFT and GetNFTOwner")
			s.Assert().Equal(tc.expHas, has, "HasNFT")
			actOwner := ""
			if len(owner) > 0 {
				actOwner = owner.String()
			}
			s.Assert().Equal(tc.expOwner, actOwner, "GetNFTOwner")
		})
	}

	s.Run("scope owner cannot replace the x/nft's registry", func() {
		key := &types.RegistryKey{AssetClassId: victimClass.Id, NftId: scopeID.String()}
		s.Require().NoError(s.app.RegistryKeeper.CreateDefaultRegistry(s.ctx, s.user1, key), "CreateDefaultRegistry")
		orig, err := s.app.RegistryKeeper.GetRegistry(s.ctx, key)
		s.Require().NoError(err, "GetRegistry before")

		msg := &types.MsgRegistryBulkUpdate{
			Signer: s.user2,
			Entries: []types.RegistryEntry{{
				Key:   key,
				Roles: []types.RolesEntry{{Role: types.RegistryRole_REGISTRY_ROLE_SERVICER, Addresses: []string{s.user2}}},
			}},
		}
		_, err = keeper.NewMsgServer(s.app.RegistryKeeper).RegistryBulkUpdate(s.ctx, msg)
		s.Assert().ErrorContains(err, "[0]: unauthorized access: signer does not own the NFT", "RegistryBulkUpdate by the scope owner")

		after, err := s.app.RegistryKeeper.GetRegistry(s.ctx, key)
		s.Require().NoError(err, "GetRegistry after")
		s.Assert().Equal(orig, after, "registry after the rejected update")
	})
}
