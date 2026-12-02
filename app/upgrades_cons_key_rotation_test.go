package app

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cosmos/cosmos-sdk/crypto/keys/ed25519"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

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
