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
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
)

// SigningOperation resolves the signing keys of one operation, such as one
// install, lock or sync. Within it, the signer check of SelectRegistry, the
// verification of packages and the key that a lock file pins all use the
// same certificate of a signing key definition, even when the key is read
// from a public_key_file that changes meanwhile. A key file is read only
// when a key is needed, and the key read from it is reused for the rest of
// the operation; a failed read is not remembered and is returned to the
// caller as an error. The next operation reads the file again. The zero
// value is ready to use; it must not be copied after first use.
type SigningOperation struct {
	mu    sync.Mutex
	files map[*signingKeyFile]*SigningKey
}

// ResolveKey returns the key that packages under policy p must be verified
// with, like SigningPolicy.ResolveKey, but for a key read from a file it
// returns the first key that this operation read successfully from the
// same signing key definition. It returns (nil, nil) only for Unsigned.
func (o *SigningOperation) ResolveKey(p SigningPolicy) (*SigningKey, error) {
	if p.kind != signingFromFile || p.file == nil {
		return p.ResolveKey()
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if key, ok := o.files[p.file]; ok {
		return key, nil
	}
	key, err := p.ResolveKey()
	if err != nil {
		return nil, err
	}
	if o.files == nil {
		o.files = make(map[*signingKeyFile]*SigningKey)
	}
	o.files[p.file] = key
	return key, nil
}

// registryKey returns the key of registry r in this operation. A nil
// registry, as for a driver without one, uses the Columnar key.
func (o *SigningOperation) registryKey(r *Registry) (*SigningKey, error) {
	if r == nil {
		return o.ResolveKey(SigningPolicy{})
	}
	return o.ResolveKey(r.Signing)
}

// signerIdentity tells which signer verifies the packages of a registry.
// key is compared; label describes the signer in messages and never holds
// the registry URL, which may contain credentials.
type signerIdentity struct {
	key   string
	label string
}

// signerIdentity returns the signer of registry r: for a key, the digest of
// the whole certificate, since subkeys and revocations change which
// signatures it accepts; for an unsigned registry, the registry itself, so
// that two unsigned registries never count as the same signer.
func (o *SigningOperation) signerIdentity(r *Registry) (signerIdentity, error) {
	if r != nil && r.Signing.IsUnsigned() {
		if r.BaseURL == nil {
			return signerIdentity{}, errors.New("unsigned registry has no URL")
		}
		// registryURLKey keeps the user information and query, which can
		// select different registries on the same host and path.
		return signerIdentity{key: "unsigned " + registryURLKey(r.BaseURL), label: "unsigned"}, nil
	}
	key, err := o.registryKey(r)
	if err != nil {
		return signerIdentity{}, err
	}
	if key == nil {
		return signerIdentity{}, errors.New("signing policy selected no key")
	}
	digest := hex.EncodeToString(key.digest[:])
	id := signerIdentity{key: "openpgp " + digest}
	if columnar, err := ColumnarSigningKey(); err == nil && columnar.digest == key.digest {
		id.label = "the Columnar signing key"
	} else {
		// r is not nil: a nil registry uses the Columnar key.
		id.label = fmt.Sprintf("%s (OpenPGP key %s, certificate sha256:%s)", r.Signing, key.Fingerprint(), digest[:16])
	}
	return id, nil
}
