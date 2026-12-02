package app

import (
	"bytes"
	"encoding/base64"
	"fmt"

	"github.com/cosmos/cosmos-sdk/crypto/keys/ed25519"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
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
	// Counted over raw strings across all entries, including ones that fail parsing.
	operatorCount := map[string]int{}
	keyCount := map[string]int{}
	for _, e := range entries {
		operatorCount[e.Operator]++
		keyCount[e.OldPubKey]++
		if e.NewPubKey != e.OldPubKey {
			keyCount[e.NewPubKey]++
		}
	}

	var parsed []parsedConsKeyRotation
	var errs []error
	for i, e := range entries {
		p, err := parseConsKeyRotation(e)
		if err == nil {
			switch {
			case operatorCount[e.Operator] > 1:
				err = fmt.Errorf("operator %s appears in more than one entry", e.Operator)
			case keyCount[e.OldPubKey] > 1:
				err = fmt.Errorf("old pubkey %s appears in more than one entry", e.OldPubKey)
			case keyCount[e.NewPubKey] > 1:
				err = fmt.Errorf("new pubkey %s appears in more than one entry", e.NewPubKey)
			}
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("entry %d: %w", i, err))
			continue
		}
		parsed = append(parsed, p)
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
