// Copyright 2026 Columnar Technologies Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package dbc

import (
	"bytes"
	"crypto"
	"testing"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var pgpTestData = []byte("driver library bytes")

func newTestEntity(t *testing.T, cfg *packet.Config) *openpgp.Entity {
	t.Helper()
	e, err := openpgp.NewEntity("test", "", "test@example.invalid", cfg)
	require.NoError(t, err)
	return e
}

func entitySigningKey(t *testing.T, e *openpgp.Entity) *SigningKey {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, e.Serialize(&buf))
	key, err := NewOpenPGPSigningKey(buf.Bytes())
	require.NoError(t, err)
	return key
}

// signAt makes a detached signature of pgpTestData with priv, dated at.
func signAt(t *testing.T, priv *packet.PrivateKey, at time.Time) []byte {
	t.Helper()
	sig := &packet.Signature{
		Version:      priv.Version,
		SigType:      packet.SigTypeBinary,
		PubKeyAlgo:   priv.PubKeyAlgo,
		Hash:         crypto.SHA256,
		CreationTime: at,
		IssuerKeyId:  &priv.KeyId,
	}
	h := crypto.SHA256.New()
	if priv.Version == 6 {
		require.NoError(t, sig.SetSalt(bytes.Repeat([]byte{7}, 16)))
		h.Write(sig.Salt())
	}
	h.Write(pgpTestData)
	require.NoError(t, sig.Sign(h, priv, nil))
	var buf bytes.Buffer
	require.NoError(t, sig.Serialize(&buf))
	return buf.Bytes()
}

func TestOpenPGPAlgorithms(t *testing.T) {
	tests := []struct {
		name string
		cfg  packet.Config
	}{
		{"RSA", packet.Config{Algorithm: packet.PubKeyAlgoRSA, RSABits: 2048}},
		{"ECDSA P-256", packet.Config{Algorithm: packet.PubKeyAlgoECDSA, Curve: packet.CurveNistP256}},
		{"ECDSA P-384", packet.Config{Algorithm: packet.PubKeyAlgoECDSA, Curve: packet.CurveNistP384}},
		{"ECDSA P-521", packet.Config{Algorithm: packet.PubKeyAlgoECDSA, Curve: packet.CurveNistP521}},
		{"EdDSA legacy", packet.Config{Algorithm: packet.PubKeyAlgoEdDSA}},
		{"Ed25519 v6", packet.Config{Algorithm: packet.PubKeyAlgoEd25519, V6Keys: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newTestEntity(t, &tt.cfg)
			key := entitySigningKey(t, e)
			assert.Equal(t, e.PrimaryKey.Fingerprint, key.cert.keys[0].fingerprint)

			for _, hash := range []crypto.Hash{crypto.SHA256, crypto.SHA384, crypto.SHA512} {
				var sig bytes.Buffer
				require.NoError(t, openpgp.DetachSign(&sig, e, bytes.NewReader(pgpTestData), &packet.Config{DefaultHash: hash}))
				assert.NoError(t, key.Verify(bytes.NewReader(pgpTestData), &sig))
			}

			sig := signAt(t, e.PrivateKey, time.Now())
			assert.NoError(t, key.Verify(bytes.NewReader(pgpTestData), bytes.NewReader(sig)))
			assert.ErrorIs(t, key.Verify(bytes.NewReader([]byte("other bytes")), bytes.NewReader(sig)), errSignatureMismatch)
			// A flipped bit in the signature value.
			sig[len(sig)-1] ^= 1
			assert.Error(t, key.Verify(bytes.NewReader(pgpTestData), bytes.NewReader(sig)))

			other := newTestEntity(t, &tt.cfg)
			assert.ErrorIs(t, key.Verify(bytes.NewReader(pgpTestData), bytes.NewReader(signAt(t, other.PrivateKey, time.Now()))), errNotSigner)
		})
	}
}

// A key that is not Ed25519, RSA or NIST ECDSA loads, since certificates
// carry such subkeys, but it verifies nothing.
func TestOpenPGPUnsupportedAlgorithm(t *testing.T) {
	e := newTestEntity(t, &packet.Config{Algorithm: packet.PubKeyAlgoECDSA, Curve: packet.CurveSecP256k1})
	var buf bytes.Buffer
	require.NoError(t, e.Serialize(&buf))
	_, err := NewOpenPGPSigningKey(buf.Bytes())
	assert.ErrorContains(t, err, "no valid self-signature")
}

// A signature made while the key was valid verifies after the key expires;
// one dated after the expiration, or before the key existed, does not.
func TestOpenPGPKeyExpiration(t *testing.T) {
	created := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	e := newTestEntity(t, &packet.Config{KeyLifetimeSecs: 3600, Time: func() time.Time { return created }})
	key := entitySigningKey(t, e)

	verify := func(at time.Time) error {
		return key.Verify(bytes.NewReader(pgpTestData), bytes.NewReader(signAt(t, e.PrivateKey, at)))
	}
	assert.NoError(t, verify(created.Add(30*time.Minute)))
	assert.ErrorContains(t, verify(created.Add(2*time.Hour)), "expired")
	assert.ErrorContains(t, verify(created.Add(-time.Hour)), "older than the key")
}

func TestOpenPGPRevokedKey(t *testing.T) {
	e := newTestEntity(t, nil)
	sig := signAt(t, e.PrivateKey, time.Now())
	require.NoError(t, entitySigningKey(t, e).Verify(bytes.NewReader(pgpTestData), bytes.NewReader(sig)))

	require.NoError(t, e.RevokeKey(packet.KeyCompromised, "leaked", nil))
	assert.ErrorContains(t, entitySigningKey(t, e).Verify(bytes.NewReader(pgpTestData), bytes.NewReader(sig)), "revoked")
}

func TestOpenPGPSigningSubkey(t *testing.T) {
	e := newTestEntity(t, nil)
	require.NoError(t, e.AddSigningSubkey(nil))
	sub := &e.Subkeys[len(e.Subkeys)-1]
	sig := signAt(t, sub.PrivateKey, time.Now())
	verify := func() error {
		return entitySigningKey(t, e).Verify(bytes.NewReader(pgpTestData), bytes.NewReader(sig))
	}
	require.NoError(t, verify())

	// The encryption subkey of the same certificate must not sign.
	encryption := &e.Subkeys[0]
	require.False(t, encryption.Sig.FlagSign)

	// Without the signature of the subkey over the primary key, the binding
	// only shows that the primary key claims the subkey.
	binding := *sub.Sig
	sub.Sig.EmbeddedSignature = nil
	require.NoError(t, sub.Sig.SignKey(sub.PublicKey, e.PrivateKey, nil))
	assert.ErrorContains(t, verify(), "no valid self-signature")
	sub.Sig = &binding
	require.NoError(t, verify())

	require.NoError(t, e.RevokeSubkey(sub, packet.KeyRetired, "rotated", nil))
	assert.ErrorContains(t, verify(), "revoked")
}

func TestOpenPGPSignatureInput(t *testing.T) {
	e := newTestEntity(t, nil)
	key := entitySigningKey(t, e)
	sig := signAt(t, e.PrivateKey, time.Now())
	var pub bytes.Buffer
	require.NoError(t, e.Serialize(&pub))

	tests := []struct {
		name string
		sig  []byte
		want string
	}{
		{"empty", nil, "does not contain a signature"},
		{"truncated", sig[:len(sig)-1], "invalid OpenPGP signature"},
		{"trailing byte", append(bytes.Clone(sig), 0), "invalid OpenPGP signature"},
		{"not a signature", pub.Bytes(), "unexpected OpenPGP packet"},
		{"armored key", []byte(armorPublic(t, pub.Bytes())), "armored PGP SIGNATURE"},
		{"text", []byte("not a signature"), "armored PGP SIGNATURE"},
		{"too large", make([]byte, maxSigningKeySize+1), "larger than"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.ErrorContains(t, key.Verify(bytes.NewReader(pgpTestData), bytes.NewReader(tt.sig)), tt.want)
		})
	}

	// Of several signatures, one that verifies is enough.
	other := signAt(t, newTestEntity(t, nil).PrivateKey, time.Now())
	assert.NoError(t, key.Verify(bytes.NewReader(pgpTestData), bytes.NewReader(append(other, sig...))))
}
