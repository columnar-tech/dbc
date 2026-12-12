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
	"errors"
	"fmt"
)

type signingPolicyKind uint8

const (
	signingDefault signingPolicyKind = iota
	signingWithKey
	signingUnsigned
	signingFromFile
)

type builtInSigningKeyDefinition struct {
	name  string
	load  func() (*SigningKey, error)
	label string
}

var builtInSigningKeys = [...]builtInSigningKeyDefinition{
	{name: "columnar", load: ColumnarSigningKey, label: "the Columnar signing key"},
}

var defaultSigningKey = &builtInSigningKeys[0]

func findBuiltInSigningKey(name string) *builtInSigningKeyDefinition {
	for i := range builtInSigningKeys {
		if builtInSigningKeys[i].name == name {
			return &builtInSigningKeys[i]
		}
	}
	return nil
}

func (d *builtInSigningKeyDefinition) policy() SigningPolicy {
	return SigningPolicy{kind: signingWithKey, builtIn: d, name: d.name}
}

// SigningPolicy says how the driver packages from a source, such as a
// registry, are verified with a detached OpenPGP signature. The zero value
// verifies them with the built-in Columnar key. Use SignWith for another key
// and Unsigned for a source whose packages are not signed.
type SigningPolicy struct {
	kind    signingPolicyKind
	key     *SigningKey
	file    *signingKeyFile
	builtIn *builtInSigningKeyDefinition
	// name is the name of the key definition the policy came from, if any.
	name string
}

// SignWith returns the policy that verifies packages with key.
func SignWith(key *SigningKey) SigningPolicy {
	return SigningPolicy{kind: signingWithKey, key: key}
}

// Unsigned returns the policy under which package signatures are not
// verified with any key. It does not turn off the other checks of a
// package, such as the archive hash that its source publishes.
func Unsigned() SigningPolicy {
	return SigningPolicy{kind: signingUnsigned}
}

// IsUnsigned reports whether the policy is Unsigned.
func (p SigningPolicy) IsUnsigned() bool { return p.kind == signingUnsigned }

func (p SigningPolicy) effectivePolicy() SigningPolicy {
	if p.kind == signingDefault {
		return defaultSigningKey.policy()
	}
	return p
}

// validate checks the policy's structure without loading a key.
func (p SigningPolicy) validate() error {
	p = p.effectivePolicy()
	switch p.kind {
	case signingWithKey:
		if p.builtIn != nil && p.key == nil && p.builtIn.load != nil {
			return nil
		}
		if p.builtIn != nil || p.key == nil || p.key.verifier == nil {
			return errors.New("signing policy has no key; create the key with NewOpenPGPSigningKey")
		}
	case signingFromFile:
		if p.file == nil {
			return errors.New("signing policy has no key file")
		}
	case signingUnsigned:
	default:
		return fmt.Errorf("unknown signing policy %d", p.kind)
	}
	return nil
}

// Equal reports whether p and q select the same signing configuration. Two
// keys given directly or built in are the same only when their certificates are
// identical, so a new subkey or revocation of the same primary key makes
// them differ. Two keys read from files are the same when the paths are; the
// files are not read. The name of the definition a key came from does not
// matter.
func (p SigningPolicy) Equal(q SigningPolicy) bool {
	p, q = p.effectivePolicy(), q.effectivePolicy()
	if p.kind != q.kind {
		return false
	}
	switch p.kind {
	case signingWithKey:
		if p.builtIn != nil && p.builtIn == q.builtIn && p.key == nil && q.key == nil {
			return p.builtIn.load != nil
		}
		if p.builtIn == nil && q.builtIn == nil && (p.key == nil || q.key == nil) {
			return p.key == q.key
		}
		pk, err := p.ResolveKey()
		if err != nil {
			return false
		}
		qk, err := q.ResolveKey()
		return err == nil && pk.digest == qk.digest
	case signingFromFile:
		// The content of the files is not read here; a file that a
		// configuration names is the same setting even when it changes.
		return p.file != nil && q.file != nil && p.file.path == q.file.path
	case signingUnsigned:
		return true
	default:
		return false
	}
}

// sameKeyWithoutFiles reports whether p and q verify with the same
// certificate, or are both Unsigned, comparing the built-in Columnar key and
// an inline copy of it as the same. A policy that reads a key file is never
// the same as another, because the file is not read here.
func (p SigningPolicy) sameKeyWithoutFiles(q SigningPolicy) (bool, error) {
	if p.kind == signingFromFile || q.kind == signingFromFile {
		return false, nil
	}
	if p.IsUnsigned() || q.IsUnsigned() {
		return p.IsUnsigned() && q.IsUnsigned(), nil
	}
	pk, err := p.ResolveKey()
	if err != nil {
		return false, err
	}
	qk, err := q.ResolveKey()
	if err != nil {
		return false, err
	}
	return pk.digest == qk.digest, nil
}

// String describes the policy for messages.
func (p SigningPolicy) String() string {
	p = p.effectivePolicy()
	if p.builtIn != nil {
		return p.builtIn.label
	}
	switch p.kind {
	case signingUnsigned:
		return "unsigned"
	case signingWithKey, signingFromFile:
		if p.name != "" {
			return fmt.Sprintf("signing key %q", p.name)
		}
		return "a custom signing key"
	default:
		return "an unknown signing policy"
	}
}

// ResolveKey returns the key that packages under the policy must be verified
// with. The zero value resolves to the built-in Columnar key. It returns
// (nil, nil) only for Unsigned; any failure to produce a key, such as a
// public_key_file that cannot be read, is an error, so a caller never falls
// back to another key or to no verification. A public_key_file is read on
// every call; to verify several packages with the same certificate, resolve
// the key through a SigningOperation or keep the returned key.
func (p SigningPolicy) ResolveKey() (*SigningKey, error) {
	p = p.effectivePolicy()
	if err := p.validate(); err != nil {
		return nil, err
	}
	switch p.kind {
	case signingUnsigned:
		return nil, nil
	case signingWithKey:
		if p.builtIn != nil {
			return p.builtIn.load()
		}
		return p.key, nil
	case signingFromFile:
		key, err := p.file.load()
		if err != nil && p.name != "" {
			err = fmt.Errorf("signing key %q: %w", p.name, err)
		}
		return key, err
	default:
		return nil, fmt.Errorf("unknown signing policy %d", p.kind)
	}
}
