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

// The part of OpenPGP (RFC 4880 and RFC 9580) that verifying a detached
// signature needs: version 4 and 6 public keys and signatures made with
// RSA, ECDSA (NIST curves) or Ed25519 over SHA-2. Keys and signatures of
// other algorithms are parsed but verify nothing.

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
	"math/big"
	"slices"
	"time"
)

// Packet types (RFC 9580, section 5).
const (
	tagSignature     = 2
	tagSecretKey     = 5
	tagPublicKey     = 6
	tagSecretSubkey  = 7
	tagUserID        = 13
	tagPublicSubkey  = 14
	tagUserAttribute = 17
	tagPadding       = 21
)

// Public key algorithms (RFC 9580, section 9.1).
const (
	algoRSA     = 1
	algoRSASign = 3
	algoECDSA   = 19
	algoEdDSA   = 22 // EdDSALegacy
	algoEd25519 = 27
)

// Signature types (RFC 9580, section 5.2.1).
const (
	sigBinary           = 0x00
	sigCertGeneric      = 0x10
	sigCertPositive     = 0x13
	sigSubkeyBinding    = 0x18
	sigPrimaryBinding   = 0x19
	sigDirectKey        = 0x1f
	sigKeyRevocation    = 0x20
	sigSubkeyRevocation = 0x28
)

// Signature subpacket types (RFC 9580, section 5.2.3.7).
const (
	subCreated           = 2
	subSigExpires        = 3
	subKeyExpires        = 9
	subIssuerKeyID       = 16
	subKeyFlags          = 27
	subEmbeddedSignature = 32
	subIssuerFingerprint = 33
)

const keyFlagSign = 0x02

var (
	oidP256    = []byte{0x2a, 0x86, 0x48, 0xce, 0x3d, 0x03, 0x01, 0x07}
	oidP384    = []byte{0x2b, 0x81, 0x04, 0x00, 0x22}
	oidP521    = []byte{0x2b, 0x81, 0x04, 0x00, 0x23}
	oidEd25519 = []byte{0x2b, 0x06, 0x01, 0x04, 0x01, 0xda, 0x47, 0x0f, 0x01}
)

// Subpackets that may be marked critical without making a signature
// unusable: the ones acted on here, and ones that only carry preferences or
// descriptions of the signer.
var understoodSubpackets = []byte{
	subCreated, subSigExpires, subKeyExpires, subIssuerKeyID, subKeyFlags,
	subEmbeddedSignature, subIssuerFingerprint,
	4, 7, 11, 21, 22, 23, 24, 25, 26, 28, 29, 30, 34, 39,
}

var (
	errSignatureMismatch = errors.New("signature does not match the signed data")
	errNotSigner         = errors.New("signature was not made by this signing key")
)

// decodeArmorBody decodes the lines between the BEGIN and END lines of an
// ASCII armored block (RFC 9580, section 6.2). The checksum line, if any, is
// skipped; it is not verified here.
func decodeArmorBody(lines [][]byte) ([]byte, error) {
	// Armor headers ("Key: value") come first; base64 has no colon.
	for len(lines) > 0 && bytes.IndexByte(lines[0], ':') >= 0 {
		lines = lines[1:]
	}
	var text []byte
	for _, line := range lines {
		if !bytes.HasPrefix(line, []byte("=")) {
			text = append(text, line...)
		}
	}
	out := make([]byte, base64.StdEncoding.DecodedLen(len(text)))
	n, err := base64.StdEncoding.Decode(out, text)
	return out[:n], err
}

// dearmorSignature decodes an armored signature block.
func dearmorSignature(data []byte) ([]byte, error) {
	lines := bytes.Split(bytes.TrimSpace(data), []byte("\n"))
	for i := range lines {
		lines[i] = bytes.TrimSpace(lines[i])
	}
	last := len(lines) - 1
	if string(lines[0]) != "-----BEGIN PGP SIGNATURE-----" || string(lines[last]) != "-----END PGP SIGNATURE-----" {
		return nil, errors.New("signature must be one armored PGP SIGNATURE block")
	}
	return decodeArmorBody(lines[1:last])
}

// readPacket splits the packet at the start of b into its type and body.
func readPacket(b []byte) (tag byte, body, rest []byte, err error) {
	header, size, err := packetSize(b)
	if err != nil {
		return 0, nil, nil, err
	}
	if b[0]&0x40 != 0 {
		tag = b[0] & 0x3f
	} else {
		tag = b[0] >> 2 & 0x0f
	}
	return tag, b[header:size], b[size:], nil
}

// readMPI reads a multiprecision integer (RFC 9580, section 3.2).
func readMPI(b []byte) (value, rest []byte, err error) {
	if len(b) < 2 {
		return nil, nil, io.ErrUnexpectedEOF
	}
	n := (int(binary.BigEndian.Uint16(b)) + 7) / 8
	if len(b)-2 < n {
		return nil, nil, io.ErrUnexpectedEOF
	}
	return b[2 : 2+n], b[2+n:], nil
}

// readOID reads the curve OID of an elliptic curve key.
func readOID(b []byte) (oid, rest []byte, err error) {
	if len(b) < 1 || b[0] == 0 || b[0] == 0xff || len(b)-1 < int(b[0]) {
		return nil, nil, io.ErrUnexpectedEOF
	}
	return b[1 : 1+b[0]], b[1+b[0]:], nil
}

// pgpKey is a primary key or a subkey of a certificate.
type pgpKey struct {
	version byte
	created uint32
	algo    byte
	// hashed is the key as it enters signatures and the fingerprint: the
	// packet body after a prefix that depends on the version.
	hashed      []byte
	fingerprint []byte
	// pub is nil if signatures of the key's algorithm cannot be verified.
	pub crypto.PublicKey

	// selfSig is the newest valid signature of the primary key that gives
	// this key its properties: a self-certification or direct key signature
	// for the primary key, the binding signature for a subkey.
	selfSig *pgpSignature
	revoked bool
}

func parsePublicKey(body []byte) (*pgpKey, error) {
	if len(body) < 6 {
		return nil, io.ErrUnexpectedEOF
	}
	k := &pgpKey{version: body[0], created: binary.BigEndian.Uint32(body[1:5]), algo: body[5]}
	material := body[6:]
	switch k.version {
	case 4:
		if len(body) > 0xffff {
			return nil, errors.New("public key is too large")
		}
		k.hashed = append([]byte{0x99, byte(len(body) >> 8), byte(len(body))}, body...)
		sum := sha1.Sum(k.hashed)
		k.fingerprint = sum[:]
	case 6:
		if len(material) < 4 || uint64(binary.BigEndian.Uint32(material)) != uint64(len(material)-4) {
			return nil, errors.New("public key has a wrong key material length")
		}
		material = material[4:]
		k.hashed = append(binary.BigEndian.AppendUint32([]byte{0x9b}, uint32(len(body))), body...)
		sum := sha256.Sum256(k.hashed)
		k.fingerprint = sum[:]
	default:
		return nil, fmt.Errorf("public key version %d is not supported", k.version)
	}

	var err error
	switch k.algo {
	case algoRSA, algoRSASign:
		var n, e []byte
		if n, material, err = readMPI(material); err != nil {
			return nil, err
		}
		if e, material, err = readMPI(material); err != nil {
			return nil, err
		}
		if len(e) > 4 || len(e) == 4 && e[0]&0x80 != 0 {
			return nil, errors.New("RSA public exponent is too large")
		}
		exponent := 0
		for _, b := range e {
			exponent = exponent<<8 | int(b)
		}
		k.pub = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: exponent}
	case algoECDSA, algoEdDSA:
		var oid, point []byte
		if oid, material, err = readOID(material); err != nil {
			return nil, err
		}
		if point, material, err = readMPI(material); err != nil {
			return nil, err
		}
		if k.algo == algoEdDSA {
			if bytes.Equal(oid, oidEd25519) {
				if len(point) != 1+ed25519.PublicKeySize || point[0] != 0x40 {
					return nil, errors.New("malformed Ed25519 public key")
				}
				k.pub = ed25519.PublicKey(point[1:])
			}
			break
		}
		var curve elliptic.Curve
		switch {
		case bytes.Equal(oid, oidP256):
			curve = elliptic.P256()
		case bytes.Equal(oid, oidP384):
			curve = elliptic.P384()
		case bytes.Equal(oid, oidP521):
			curve = elliptic.P521()
		}
		if curve != nil {
			if k.pub, err = ecdsa.ParseUncompressedPublicKey(curve, point); err != nil {
				return nil, err
			}
		}
	case algoEd25519:
		if len(material) < ed25519.PublicKeySize {
			return nil, io.ErrUnexpectedEOF
		}
		k.pub = ed25519.PublicKey(material[:ed25519.PublicKeySize])
		material = material[ed25519.PublicKeySize:]
	default:
		// A key of another algorithm, such as an encryption subkey.
		material = nil
	}
	if len(material) != 0 {
		return nil, errors.New("public key has unparsed data")
	}
	return k, nil
}

// isIssuer reports whether s names k as its issuer. A signature that names
// no issuer may have been made by any key.
func (k *pgpKey) isIssuer(s *pgpSignature) bool {
	switch len(s.issuer) {
	case 0:
		return true
	case 8:
		keyID := k.fingerprint[:8]
		if k.version == 4 {
			keyID = k.fingerprint[12:]
		}
		return bytes.Equal(s.issuer, keyID)
	}
	return bytes.Equal(s.issuer, k.fingerprint)
}

// setSelfSig records s, which has been verified, if it is the newest.
func (k *pgpKey) setSelfSig(s *pgpSignature) {
	if s.hasCreated && (k.selfSig == nil || s.created >= k.selfSig.created) {
		k.selfSig = s
	}
}

// validAt reports whether the key could be used at time t (in seconds since
// the epoch), the creation time of a signature.
func (k *pgpKey) validAt(t uint32) error {
	s := k.selfSig
	switch {
	case k.revoked:
		return errors.New("key is revoked")
	case s == nil:
		return errors.New("key has no valid self-signature")
	case t < k.created:
		return errors.New("signature is older than the key")
	case s.keyExpires != 0 && uint64(t) >= uint64(k.created)+uint64(s.keyExpires):
		return errors.New("key had expired when the signature was made")
	case s.sigExpires != 0 && uint64(t) >= uint64(s.created)+uint64(s.sigExpires):
		return errors.New("self-signature of the key had expired when the signature was made")
	}
	return nil
}

// verifyDigest checks the signature value of s against digest with this key.
func (k *pgpKey) verifyDigest(s *pgpSignature, hashFunc crypto.Hash, digest []byte) error {
	switch {
	case s.unknownCritical:
		return errors.New("signature has a critical subpacket that is not supported")
	case k.pub == nil:
		return fmt.Errorf("public key algorithm %d is not supported", k.algo)
	case s.algo != k.algo || (s.version == 6) != (k.version == 6):
		return errSignatureMismatch
	case digest[0] != s.left[0] || digest[1] != s.left[1]:
		return errSignatureMismatch
	}
	switch pub := k.pub.(type) {
	case *rsa.PublicKey:
		if len(s.r) > pub.Size() {
			return errSignatureMismatch
		}
		sig := make([]byte, pub.Size())
		copy(sig[len(sig)-len(s.r):], s.r)
		if rsa.VerifyPKCS1v15(pub, hashFunc, digest, sig) != nil {
			return errSignatureMismatch
		}
	case *ecdsa.PublicKey:
		if !ecdsa.Verify(pub, digest, new(big.Int).SetBytes(s.r), new(big.Int).SetBytes(s.s)) {
			return errSignatureMismatch
		}
	case ed25519.PublicKey:
		const half = ed25519.SignatureSize / 2
		if len(s.r) > half || len(s.s) > half {
			return errSignatureMismatch
		}
		var sig [ed25519.SignatureSize]byte
		copy(sig[half-len(s.r):half], s.r)
		copy(sig[len(sig)-len(s.s):], s.s)
		if !ed25519.Verify(pub, digest, sig[:]) {
			return errSignatureMismatch
		}
	}
	return nil
}

type pgpSignature struct {
	version  byte
	sigType  byte
	algo     byte
	hashAlgo byte
	// header is the start of the packet body, up to the end of the hashed
	// subpackets; it is part of the signed data.
	header []byte
	left   [2]byte
	salt   []byte
	// r and s are the signature value: an RSA signature is r alone.
	r, s []byte

	// From the hashed subpackets.
	created         uint32
	hasCreated      bool
	sigExpires      uint32 // seconds after created, 0 for never
	keyExpires      uint32 // seconds after the key's creation, 0 for never
	flags           byte
	hasFlags        bool
	unknownCritical bool

	// issuer is a fingerprint or an 8-byte key ID. It may come from the
	// unhashed subpackets, so it only selects the key to verify with.
	issuer   []byte
	embedded [][]byte
}

func parseSignature(body []byte) (*pgpSignature, error) {
	if len(body) < 1 {
		return nil, io.ErrUnexpectedEOF
	}
	s := &pgpSignature{version: body[0]}
	var lenSize int
	switch s.version {
	case 4:
		lenSize = 2
	case 6:
		lenSize = 4
	default:
		return nil, fmt.Errorf("signature version %d is not supported", s.version)
	}
	if len(body) < 4 {
		return nil, io.ErrUnexpectedEOF
	}
	s.sigType, s.algo, s.hashAlgo = body[1], body[2], body[3]

	readArea := func(b []byte) (area, rest []byte, err error) {
		if len(b) < lenSize {
			return nil, nil, io.ErrUnexpectedEOF
		}
		var n uint64
		for _, c := range b[:lenSize] {
			n = n<<8 | uint64(c)
		}
		b = b[lenSize:]
		if n > uint64(len(b)) {
			return nil, nil, io.ErrUnexpectedEOF
		}
		return b[:n], b[n:], nil
	}
	hashed, rest, err := readArea(body[4:])
	if err != nil {
		return nil, err
	}
	s.header = body[:4+lenSize+len(hashed)]
	unhashed, rest, err := readArea(rest)
	if err != nil {
		return nil, err
	}
	if len(rest) < 2 {
		return nil, io.ErrUnexpectedEOF
	}
	s.left, rest = [2]byte(rest), rest[2:]
	if s.version == 6 {
		if len(rest) < 1 || len(rest)-1 < int(rest[0]) {
			return nil, io.ErrUnexpectedEOF
		}
		s.salt, rest = rest[1:1+rest[0]], rest[1+rest[0]:]
	}

	switch s.algo {
	case algoRSA, algoRSASign:
		s.r, rest, err = readMPI(rest)
	case algoECDSA, algoEdDSA:
		if s.r, rest, err = readMPI(rest); err == nil {
			s.s, rest, err = readMPI(rest)
		}
	case algoEd25519:
		if len(rest) < ed25519.SignatureSize {
			return nil, io.ErrUnexpectedEOF
		}
		s.r, s.s, rest = rest[:32], rest[32:64], rest[64:]
	default:
		rest = nil
	}
	if err != nil {
		return nil, err
	}
	if len(rest) != 0 {
		return nil, errors.New("signature has unparsed data")
	}

	if err := s.parseSubpackets(hashed, true); err != nil {
		return nil, err
	}
	if err := s.parseSubpackets(unhashed, false); err != nil {
		return nil, err
	}
	return s, nil
}

// parseSubpackets reads one subpacket area. Only the hashed area is covered
// by the signature, so the unhashed area contributes nothing but the issuer
// and embedded signatures, which are verified on their own.
func (s *pgpSignature) parseSubpackets(area []byte, hashed bool) error {
	malformed := errors.New("signature has a malformed subpacket")
	for len(area) > 0 {
		var n uint64
		switch first := uint64(area[0]); {
		case first < 192:
			n, area = first, area[1:]
		case first < 255:
			if len(area) < 2 {
				return malformed
			}
			n, area = (first-192)<<8+uint64(area[1])+192, area[2:]
		default:
			if len(area) < 5 {
				return malformed
			}
			n, area = uint64(binary.BigEndian.Uint32(area[1:5])), area[5:]
		}
		if n == 0 || n > uint64(len(area)) {
			return malformed
		}
		typ, data := area[0]&0x7f, area[1:n]
		critical := area[0]&0x80 != 0
		area = area[n:]

		uint32Value := func(dst *uint32) error {
			if len(data) != 4 {
				return malformed
			}
			*dst = binary.BigEndian.Uint32(data)
			return nil
		}
		var err error
		switch {
		case typ == subIssuerFingerprint:
			if len(data) < 1 {
				return malformed
			}
			s.issuer = data[1:]
		case typ == subIssuerKeyID:
			if len(data) != 8 {
				return malformed
			}
			if s.issuer == nil {
				s.issuer = data
			}
		case typ == subEmbeddedSignature:
			s.embedded = append(s.embedded, data)
		case !hashed:
		case typ == subCreated:
			err, s.hasCreated = uint32Value(&s.created), true
		case typ == subSigExpires:
			err = uint32Value(&s.sigExpires)
		case typ == subKeyExpires:
			err = uint32Value(&s.keyExpires)
		case typ == subKeyFlags:
			if len(data) > 0 {
				s.flags = data[0]
			}
			s.hasFlags = true
		case critical && !slices.Contains(understoodSubpackets, typ):
			s.unknownCritical = true
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// newHash returns the hash of the signature, already fed with the salt of a
// version 6 signature. The signed data is written to it next.
func (s *pgpSignature) newHash() (hash.Hash, crypto.Hash, error) {
	var h hash.Hash
	var hashFunc crypto.Hash
	var saltSize int
	switch s.hashAlgo {
	case 8:
		h, hashFunc, saltSize = sha256.New(), crypto.SHA256, 16
	case 9:
		h, hashFunc, saltSize = sha512.New384(), crypto.SHA384, 24
	case 10:
		h, hashFunc, saltSize = sha512.New(), crypto.SHA512, 32
	case 11:
		h, hashFunc, saltSize = sha256.New224(), crypto.SHA224, 16
	default:
		return nil, 0, fmt.Errorf("signature hash algorithm %d is not supported", s.hashAlgo)
	}
	if s.version == 6 {
		if len(s.salt) != saltSize {
			return nil, 0, errors.New("signature has a salt of the wrong size")
		}
		h.Write(s.salt)
	}
	return h, hashFunc, nil
}

// digest finishes h, which has been fed the signed data, with the trailer of
// the signature (RFC 9580, section 5.2.4).
func (s *pgpSignature) digest(h hash.Hash) []byte {
	h.Write(s.header)
	h.Write(binary.BigEndian.AppendUint32([]byte{s.version, 0xff}, uint32(len(s.header))))
	return h.Sum(nil)
}

// verifiedBy reports whether s is a valid signature by k over parts.
func (s *pgpSignature) verifiedBy(k *pgpKey, parts ...[]byte) bool {
	h, hashFunc, err := s.newHash()
	if err != nil {
		return false
	}
	for _, part := range parts {
		h.Write(part)
	}
	return k.verifyDigest(s, hashFunc, s.digest(h)) == nil
}

// pgpCert is a certificate: a primary key, keys[0], and its subkeys.
type pgpCert struct {
	keys []*pgpKey
}

// parseCertificate parses payload, which must be exactly one certificate: a
// primary public key followed only by the packets that belong to it. Every
// packet must be parsed completely from its own bytes, and packets that are
// not part of a public certificate are rejected rather than skipped.
//
// Signatures in the certificate that the primary key did not make, or that
// do not verify, are ignored, as certifications by other keys are.
func parseCertificate(payload []byte) (*pgpCert, error) {
	cert := &pgpCert{}
	var primary *pgpKey
	// The component that the following signatures belong to: a subkey, a
	// user ID or attribute (as it is hashed), or neither for the primary key.
	var subkey *pgpKey
	var userID []byte
	for rest := payload; len(rest) > 0; {
		tag, body, next, err := readPacket(rest)
		if err != nil {
			return nil, fmt.Errorf("invalid OpenPGP public key: %w", err)
		}
		rest = next
		switch tag {
		case tagSecretKey, tagSecretSubkey:
			return nil, errPrivateKey
		case tagPublicKey:
			if primary != nil {
				return nil, errors.New("signing key must contain exactly one public key, but it contains more than one")
			}
			if primary, err = parsePublicKey(body); err != nil {
				return nil, fmt.Errorf("invalid OpenPGP public key: %w", err)
			}
			cert.keys = append(cert.keys, primary)
			continue
		case tagPublicSubkey, tagUserID, tagUserAttribute, tagSignature, tagPadding:
		default:
			return nil, fmt.Errorf("signing key contains an unexpected OpenPGP packet (type %d)", tag)
		}
		if primary == nil {
			return nil, errors.New("signing key must start with a primary public key")
		}
		switch tag {
		case tagPublicSubkey:
			if subkey, err = parsePublicKey(body); err != nil {
				return nil, fmt.Errorf("invalid OpenPGP public key: %w", err)
			}
			cert.keys = append(cert.keys, subkey)
			userID = nil
		case tagUserID, tagUserAttribute:
			prefix := byte(0xb4)
			if tag == tagUserAttribute {
				prefix = 0xd1
			}
			userID = append(binary.BigEndian.AppendUint32([]byte{prefix}, uint32(len(body))), body...)
			subkey = nil
		case tagSignature:
			sig, err := parseSignature(body)
			if err != nil {
				return nil, fmt.Errorf("invalid OpenPGP public key: %w", err)
			}
			addCertificateSignature(primary, subkey, userID, sig)
		}
	}
	if primary == nil {
		return nil, errors.New("signing key does not contain a public key")
	}
	if primary.selfSig == nil {
		return nil, errors.New("signing key has no valid self-signature")
	}
	return cert, nil
}

// addCertificateSignature applies a signature found in a certificate to the
// component it follows, if the primary key made it.
func addCertificateSignature(primary, subkey *pgpKey, userID []byte, s *pgpSignature) {
	if !primary.isIssuer(s) {
		return
	}
	switch {
	case subkey != nil && s.sigType == sigSubkeyBinding:
		if !s.verifiedBy(primary, primary.hashed, subkey.hashed) {
			return
		}
		// A subkey that signs must itself sign the binding, so that a
		// certificate cannot claim the signatures of someone else's key.
		if s.hasFlags && s.flags&keyFlagSign != 0 && !slices.ContainsFunc(s.embedded, func(raw []byte) bool {
			back, err := parseSignature(raw)
			return err == nil && back.sigType == sigPrimaryBinding && back.verifiedBy(subkey, primary.hashed, subkey.hashed)
		}) {
			return
		}
		subkey.setSelfSig(s)
	case subkey != nil && s.sigType == sigSubkeyRevocation:
		if s.verifiedBy(primary, primary.hashed, subkey.hashed) {
			subkey.revoked = true
		}
	case subkey != nil:
	case userID != nil && s.sigType >= sigCertGeneric && s.sigType <= sigCertPositive:
		if s.verifiedBy(primary, primary.hashed, userID) {
			primary.setSelfSig(s)
		}
	case userID != nil:
	case s.sigType == sigDirectKey:
		if s.verifiedBy(primary, primary.hashed) {
			primary.setSelfSig(s)
		}
	case s.sigType == sigKeyRevocation:
		if s.verifiedBy(primary, primary.hashed) {
			primary.revoked = true
		}
	}
}

// verifyDetached returns nil if sigData holds a detached binary signature of
// data made by the primary key or a signing subkey of the certificate. A
// key must have been valid when the signature was made; a revoked key never
// is. sigData may be ASCII armored.
func (c *pgpCert) verifyDetached(data io.Reader, sigData []byte) error {
	if isArmored(sigData) {
		var err error
		if sigData, err = dearmorSignature(sigData); err != nil {
			return fmt.Errorf("invalid OpenPGP signature: %w", err)
		}
	}
	type candidate struct {
		sig      *pgpSignature
		hash     hash.Hash
		hashFunc crypto.Hash
	}
	var candidates []candidate
	var hashes []io.Writer
	err := errors.New("signature file does not contain a signature")
	for rest := sigData; len(rest) > 0; {
		tag, body, next, perr := readPacket(rest)
		if perr != nil {
			return fmt.Errorf("invalid OpenPGP signature: %w", perr)
		}
		rest = next
		if tag != tagSignature {
			return fmt.Errorf("signature file contains an unexpected OpenPGP packet (type %d)", tag)
		}
		sig, perr := parseSignature(body)
		if perr != nil {
			return fmt.Errorf("invalid OpenPGP signature: %w", perr)
		}
		if sig.sigType != sigBinary {
			err = fmt.Errorf("signature of type 0x%02x is not a detached signature of binary data", sig.sigType)
			continue
		}
		h, hashFunc, herr := sig.newHash()
		if herr != nil {
			err = herr
			continue
		}
		candidates = append(candidates, candidate{sig, h, hashFunc})
		hashes = append(hashes, h)
	}
	if len(candidates) == 0 {
		return err
	}
	if _, err := io.Copy(io.MultiWriter(hashes...), data); err != nil {
		return err
	}
	now := time.Now().Unix()
	for _, cand := range candidates {
		if err = c.verifySignature(cand.sig, cand.hashFunc, cand.sig.digest(cand.hash), now); err == nil {
			return nil
		}
	}
	return err
}

func (c *pgpCert) verifySignature(s *pgpSignature, hashFunc crypto.Hash, digest []byte, now int64) error {
	if !s.hasCreated {
		return errors.New("signature has no creation time")
	}
	if s.sigExpires != 0 && now >= int64(s.created)+int64(s.sigExpires) {
		return errors.New("signature has expired")
	}
	primary := c.keys[0]
	if err := primary.validAt(s.created); err != nil {
		return fmt.Errorf("signing key cannot be used: %w", err)
	}
	err := errNotSigner
	for _, k := range c.keys {
		if !k.isIssuer(s) || k.pub == nil {
			continue
		}
		if k != primary {
			if verr := k.validAt(s.created); verr != nil {
				err = fmt.Errorf("signing subkey cannot be used: %w", verr)
				continue
			}
		}
		// A primary key without key flags may sign; a subkey needs the flag.
		if self := k.selfSig; self.flags&keyFlagSign == 0 && (self.hasFlags || k != primary) {
			err = errors.New("signature was made by a key that is not allowed to sign")
			continue
		}
		if err = k.verifyDigest(s, hashFunc, digest); err == nil {
			return nil
		}
	}
	return err
}
