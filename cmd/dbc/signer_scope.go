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

package main

import (
	"errors"
	"fmt"

	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/internal/registryindex"
)

// recordedSigner is the signer that a driver was resolved with before: the
// signer of its lock entry, which a resolution of the driver again searches
// within. An unsigned registry is a signer of its own, so for one the
// identity of the recorded registry is part of the signer.
type recordedSigner struct {
	signer lockedSigner
	// identity is the credential-free identity of the recorded registry. It
	// is only compared for an unsigned signer.
	identity string
}

// lockedRecordedSigner returns the recorded signer of a lock entry, or false
// for an entry that is not from a registry.
func lockedRecordedSigner(d lockedDriver) (recordedSigner, bool) {
	if d.Source.Type != lockSourceRegistry {
		return recordedSigner{}, false
	}
	return recordedSigner{signer: d.Signer, identity: d.Source.URL}, true
}

// String describes the signer in messages, without credentials.
func (s recordedSigner) String() string {
	if s.signer.Type == lockSignerNone {
		return "the unsigned registry " + s.identity
	}
	return signerIdentity(s.signer)
}

// noSignerRegistryError reports that no configured registry has the
// recorded signer.
type noSignerRegistryError struct {
	want recordedSigner
	// now is the signer that the recorded registry is configured with, when
	// it is configured once and its signer can be told.
	now *lockedSigner
}

func (e *noSignerRegistryError) Error() string {
	msg := "no configured registry has the signer of the lock file (" + e.want.String() + ")"
	switch {
	case e.now == nil:
	case e.now.Type == lockSignerNone:
		msg += fmt.Sprintf("; registry %s of the lock file is now configured as unsigned", e.want.identity)
	default:
		msg += fmt.Sprintf("; registry %s of the lock file is now configured with %s", e.want.identity, signerIdentity(*e.now))
	}
	return msg
}

// recordedSignerRegistries returns, in configured order, the registries whose
// packages are verified with the recorded signer, deciding from the
// configuration only, before any index is fetched. A signed registry whose
// key cannot be loaded might have the signer, so it is an error rather than
// left out. An unsigned signer needs no key: only the unsigned registries with
// its identity have it. All of them are returned even when their full URLs
// differ, so that the selection and the binding of the lock entry still see
// every one of them.
func recordedSignerRegistries(op *dbc.SigningOperation, registries []dbc.Registry, want recordedSigner) ([]dbc.Registry, error) {
	var scoped []dbc.Registry
	for _, r := range registries {
		if r.BaseURL == nil {
			continue
		}
		if want.signer.Type == lockSignerNone {
			if !r.Signing.IsUnsigned() {
				continue
			}
			if id, err := canonicalRegistryIdentity(r.BaseURL); err == nil && id == want.identity {
				scoped = append(scoped, r)
			}
			continue
		}
		if r.Signing.IsUnsigned() {
			continue
		}
		signer, err := policySigner(op, r.Signing)
		if err != nil {
			label, idErr := canonicalRegistryIdentity(r.BaseURL)
			if idErr != nil {
				label = "with an invalid URL"
			}
			return nil, fmt.Errorf("cannot tell whether registry %s verifies packages with %s: could not load its signing key: %w", label, want, err)
		}
		if signer.locked() == want.signer {
			scoped = append(scoped, r)
		}
	}
	if len(scoped) == 0 {
		missing := &noSignerRegistryError{want: want}
		if bound, err := bindLockedRegistry(want.identity, registries); err == nil {
			if signer, err := policySigner(op, bound.Registry.Signing); err == nil {
				now := signer.locked()
				missing.now = &now
			}
		}
		return nil, missing
	}
	return scoped, nil
}

// registryIndexes caches the indexes of registries fetched individually during
// a plan, remembering failures as well as successes. The merged index of all
// registries is fetched and cached separately.
type registryIndexes struct {
	fetch   func(dbc.Registry) (dbc.Index, error)
	results map[string]registryIndexResult
}

type registryIndexResult struct {
	index dbc.Index
	err   error
}

// get returns the index of registry r. The key is the full URL, credentials
// included, since registries that differ only in them are different ones.
func (c *registryIndexes) get(r dbc.Registry) (dbc.Index, error) {
	key := r.BaseURL.String()
	if result, ok := c.results[key]; ok {
		return result.index, result.err
	}
	index, err := c.fetch(r)
	if c.results == nil {
		c.results = map[string]registryIndexResult{}
	}
	c.results[key] = registryIndexResult{index, err}
	return index, err
}

// merged returns the indexes of registries as one snapshot in their order,
// as dbc.Client.FetchIndex does for all of them: the failures of some are
// kept in it for dbc.SelectRegistry to check, and a failure of every one is
// an error.
func (c *registryIndexes) merged(registries []dbc.Registry) (dbc.Index, error) {
	var (
		drivers   []dbc.Driver
		failures  []error
		succeeded int
	)
	for _, r := range registries {
		index, err := c.get(r)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		succeeded++
		drivers = append(drivers, registryindex.Entries(index)...)
		if err := registryindex.Failures(index); err != nil {
			failures = append(failures, err)
		}
	}
	if succeeded == 0 {
		return nil, errors.Join(failures...)
	}
	return registryindex.New(drivers, succeeded, errors.Join(failures...)), nil
}
