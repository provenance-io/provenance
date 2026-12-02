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
