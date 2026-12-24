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
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ProtonMail/gopenpgp/v3/crypto"
	"github.com/columnar-tech/dbc"
	"github.com/columnar-tech/dbc/internal/registryindex"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// scopeFixture serves an index of its own for every configured registry and
// counts the fetches of each.
type scopeFixture struct {
	*planFixture
	// indexes are the driver entries of each registry, by URL.
	indexes map[string]string
	// down lists the registries whose index cannot be fetched.
	down   map[string]bool
	single map[string]int
}

func newScopeFixture(t *testing.T, registries ...dbc.Registry) *scopeFixture {
	f := &scopeFixture{planFixture: newPlanFixture(t), indexes: map[string]string{}, down: map[string]bool{}, single: map[string]int{}}
	f.registries = registries
	fetch := func(r *dbc.Registry) ([]dbc.Driver, error) {
		if f.down[r.BaseURL.String()] {
			return nil, &dbc.RegistryIndexError{Registry: r, Err: errors.New("connection refused")}
		}
		drivers, err := decodeTestIndex("drivers:\n" + f.indexes[r.BaseURL.String()])
		if err != nil {
			return nil, err
		}
		for i := range drivers {
			drivers[i].Registry = r
		}
		return drivers, nil
	}
	// Like dbc.Client.FetchRegistryIndex.
	f.planner.registryIndex = func(r dbc.Registry) (dbc.Index, error) {
		f.single[r.BaseURL.String()]++
		drivers, err := fetch(&r)
		if err != nil {
			return nil, errors.Join(err)
		}
		return registryindex.New(drivers, 1, nil), nil
	}
	return f
}

// alphaEntries lists driver alpha with a build for the plan target of each
// version.
func alphaEntries(versions ...string) string {
	var b strings.Builder
	b.WriteString("  - path: alpha\n    pkginfo:\n")
	for _, v := range versions {
		fmt.Fprintf(&b, "      - version: v%s\n        packages:\n          - platform: %s\n            url: alpha/%s/alpha-linux.tar.gz\n            hash: sha256:%s\n",
			v, planTarget, v, planHashA)
	}
	return b.String()
}

// recertifiedKeys returns two certificates of the same primary key, as
// before and after adding a subkey or a revocation.
func recertifiedKeys(t *testing.T) (*dbc.SigningKey, *dbc.SigningKey) {
	t.Helper()
	key, err := crypto.PGP().KeyGeneration().AddUserId("acme", "acme@example.invalid").New().GenerateKey()
	require.NoError(t, err)
	pub, err := key.ToPublic()
	require.NoError(t, err)
	binary, err := pub.Serialize()
	require.NoError(t, err)
	first, err := dbc.NewOpenPGPSigningKey(binary)
	require.NoError(t, err)
	second, err := dbc.NewOpenPGPSigningKey(append(binary, 0xd5, 0x02, 0x00, 0x00))
	require.NoError(t, err)
	require.Equal(t, first.Fingerprint(), second.Fingerprint())
	return first, second
}

// unloadableKey returns a signing policy whose key file does not exist.
func unloadableKey(t *testing.T) dbc.SigningPolicy {
	t.Helper()
	listPath := filepath.Join(t.TempDir(), "dbc.toml")
	require.NoError(t, os.WriteFile(listPath, []byte(
		"[signing_keys.broken]\ntype = 'openpgp'\npublic_key_file = 'missing.asc'\n"+
			"[[registries]]\nurl = 'https://broken.example.com'\nsigning_key = 'broken'\n"), 0o600))
	cfg, err := dbc.LoadProjectConfig(listPath)
	require.NoError(t, err)
	client, err := dbc.NewClient(dbc.WithProjectConfig(cfg))
	require.NoError(t, err)
	return client.Registries()[0].Signing
}

// A driver resolved again is searched for only in the registries with the
// signer of its lock entry, so that another signer that publishes the same
// driver name cannot stop or take over its updates.
func TestPlanResolvesAgainWithinTheLockedSigner(t *testing.T) {
	acme := testSigningKey(t, "acme")
	mallory := testSigningKey(t, "mallory")
	aURL := must(url.Parse("https://a.example.com"))
	bURL := must(url.Parse("https://b.example.com"))
	cURL := must(url.Parse("https://c.example.com"))
	a := dbc.Registry{BaseURL: aURL, Signing: dbc.SignWith(acme)}
	b := dbc.Registry{BaseURL: bURL, Signing: dbc.SignWith(mallory)}
	alpha := listOf(map[string]driverSpec{"alpha": {}})

	// locked returns the lock file of alpha 1.0.0 from a.
	locked := func(t *testing.T) parsedLockFile {
		f := newScopeFixture(t, a)
		f.indexes[aURL.String()] = alphaEntries("1.0.0")
		planned, _, err := f.planner.plan(alpha, parsedLockFile{})
		require.NoError(t, err)
		return v2Lock(planned[0].Entry)
	}
	upgrade := func(f *scopeFixture) ([]plannedDriver, []string, error) {
		f.planner.update = lockUpdate{all: true}
		return f.planner.plan(alpha, locked(f.t))
	}

	t.Run("another signer's newer version is not selected", func(t *testing.T) {
		f := newScopeFixture(t, a, b)
		f.indexes[aURL.String()] = alphaEntries("1.0.0", "1.1.0")
		f.indexes[bURL.String()] = alphaEntries("9.0.0")
		planned, _, err := upgrade(f)
		require.NoError(t, err)
		assert.Equal(t, "1.1.0", planned[0].Entry.Version)
		assert.Equal(t, aURL.String(), planned[0].Entry.Source.URL)
		assert.False(t, f.planner.indexLoaded)
		assert.Zero(t, f.single[bURL.String()], "another signer's index is not fetched")
	})

	t.Run("another signer's registry that is down does not matter", func(t *testing.T) {
		f := newScopeFixture(t, a, b)
		f.indexes[aURL.String()] = alphaEntries("1.0.0", "1.1.0")
		f.down[bURL.String()] = true
		planned, warnings, err := upgrade(f)
		require.NoError(t, err)
		assert.Equal(t, "1.1.0", planned[0].Entry.Version)
		assert.Empty(t, warnings)
	})

	t.Run("a registry with the same key may have a newer version", func(t *testing.T) {
		f := newScopeFixture(t, a, dbc.Registry{BaseURL: cURL, Signing: dbc.SignWith(acme)})
		f.indexes[aURL.String()] = alphaEntries("1.0.0", "1.1.0")
		f.indexes[cURL.String()] = alphaEntries("2.0.0")
		planned, _, err := upgrade(f)
		require.NoError(t, err)
		assert.Equal(t, "2.0.0", planned[0].Entry.Version)
		assert.Equal(t, cURL.String(), planned[0].Entry.Source.URL)
		assert.Nil(t, planned[0].signerChange)
	})

	t.Run("a same-signer registry that is down is a warning", func(t *testing.T) {
		f := newScopeFixture(t, a, dbc.Registry{BaseURL: cURL, Signing: dbc.SignWith(acme)})
		f.indexes[aURL.String()] = alphaEntries("1.0.0", "1.1.0")
		f.down[cURL.String()] = true
		planned, warnings, err := upgrade(f)
		require.NoError(t, err)
		assert.Equal(t, "1.1.0", planned[0].Entry.Version)
		assert.Contains(t, strings.Join(warnings, "\n"), "selected from the registry indexes that could be fetched")
	})

	t.Run("every same-signer registry down is an error", func(t *testing.T) {
		f := newScopeFixture(t, a, b)
		f.indexes[aURL.String()] = alphaEntries("1.0.0")
		f.indexes[bURL.String()] = alphaEntries("1.1.0")
		lock := locked(t)
		f.down[aURL.String()] = true
		f.planner.update = lockUpdate{all: true}
		_, _, err := f.planner.plan(alpha, lock)
		require.ErrorContains(t, err, "connection refused")
		assert.Zero(t, f.single[bURL.String()])
	})

	t.Run("the same primary key with another certificate conflicts", func(t *testing.T) {
		first, second := recertifiedKeys(t)
		a := dbc.Registry{BaseURL: aURL, Signing: dbc.SignWith(first)}
		lockF := newScopeFixture(t, a)
		lockF.indexes[aURL.String()] = alphaEntries("1.0.0")
		planned, _, err := lockF.planner.plan(alpha, parsedLockFile{})
		require.NoError(t, err)

		f := newScopeFixture(t, a, dbc.Registry{BaseURL: cURL, Signing: dbc.SignWith(second)})
		f.indexes[aURL.String()] = alphaEntries("1.0.0", "1.1.0")
		f.indexes[cURL.String()] = alphaEntries("2.0.0")
		f.planner.update = lockUpdate{all: true}
		_, _, err = f.planner.plan(alpha, v2Lock(planned[0].Entry))
		var conflict *dbc.SignerConflictError
		require.ErrorAs(t, err, &conflict)

		// With the index of the other certificate's registry missing, the
		// selection cannot tell whether it would conflict.
		f.down[cURL.String()] = true
		f.indexes = map[string]string{aURL.String(): alphaEntries("1.0.0", "1.1.0")}
		f.planner.indexes = nil
		_, _, err = f.planner.plan(alpha, v2Lock(planned[0].Entry))
		require.ErrorIs(t, err, dbc.ErrIncompleteIndex)
	})

	t.Run("the locked signer gone is no implicit signer change", func(t *testing.T) {
		lock := locked(t)
		f := newScopeFixture(t, b)
		f.indexes[bURL.String()] = alphaEntries("1.1.0")
		f.planner.update = lockUpdate{all: true}
		_, _, err := f.planner.plan(alpha, lock)
		require.ErrorContains(t, err, "driver alpha: no configured registry has the signer of the lock file (openpgp "+acme.Fingerprint()+")")
		assert.Contains(t, err.Error(), "the lock file was not changed")
		assert.Contains(t, err.Error(), "run `dbc lock --upgrade-driver alpha --allow-signer-change alpha`")
		assert.Zero(t, f.single[bURL.String()])
		assert.False(t, f.planner.indexLoaded)
	})

	t.Run("a version that only another signer has is a miss", func(t *testing.T) {
		lock := locked(t)
		f := newScopeFixture(t, a, b)
		f.indexes[aURL.String()] = alphaEntries("1.0.0")
		f.indexes[bURL.String()] = alphaEntries("2.0.0")
		_, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {Version: constraint(t, ">=2")}}), lock)
		require.ErrorIs(t, err, dbc.ErrPackageMiss)
		assert.Contains(t, err.Error(), "only the registries with the signer of the lock file (openpgp "+acme.Fingerprint()+") were searched")
		// The constraint already resolves the driver again.
		assert.Contains(t, err.Error(), "run `dbc lock --allow-signer-change alpha`")
		assert.Zero(t, f.single[bURL.String()])
	})

	t.Run("an approved change to a declared source moves the driver", func(t *testing.T) {
		lock := locked(t)
		f := newScopeFixture(t, a, b)
		f.indexes[aURL.String()] = alphaEntries("1.0.0", "1.1.0")
		f.indexes[bURL.String()] = alphaEntries("1.1.0")
		f.planner.allowSourceChange = true
		f.planner.update = lockUpdate{allowSigners: lockDriverNames{"alpha"}}
		source := bURL.String()
		planned, _, err := f.planner.plan(listOf(map[string]driverSpec{"alpha": {Source: &driverSource{Type: sourceTypeRegistry, URL: &source}}}), lock)
		require.NoError(t, err)
		assert.Equal(t, bURL.String(), planned[0].Entry.Source.URL)
		assert.Equal(t, mallory.Fingerprint(), planned[0].Entry.Signer.Fingerprint)
		require.NotNil(t, planned[0].signerChange)
	})

	t.Run("an approved change without a source still checks for conflicts", func(t *testing.T) {
		lock := locked(t)
		f := newScopeFixture(t, a, b)
		f.indexes[aURL.String()] = alphaEntries("1.0.0", "1.1.0")
		f.indexes[bURL.String()] = alphaEntries("1.1.0")
		f.planner.update = lockUpdate{all: true, allowSigners: lockDriverNames{"alpha"}}
		_, _, err := f.planner.plan(alpha, lock)
		var conflict *dbc.SignerConflictError
		require.ErrorAs(t, err, &conflict)
	})

	t.Run("an approval without a signer change is unused", func(t *testing.T) {
		lock := locked(t)
		f := newScopeFixture(t, a, b)
		f.indexes[aURL.String()] = alphaEntries("1.0.0", "1.1.0")
		f.planner.update = lockUpdate{all: true, allowSigners: lockDriverNames{"alpha"}}
		_, _, err := f.planner.plan(alpha, lock)
		require.ErrorContains(t, err, "unused --allow-signer-change for alpha")
	})

	t.Run("a new driver still conflicts across signers", func(t *testing.T) {
		f := newScopeFixture(t, a, b)
		f.indexes[aURL.String()] = alphaEntries("1.0.0")
		f.indexes[bURL.String()] = alphaEntries("1.0.0")
		_, _, err := f.planner.plan(alpha, parsedLockFile{})
		var conflict *dbc.SignerConflictError
		require.ErrorAs(t, err, &conflict)
	})

	t.Run("drivers of the same registry fetch its index once", func(t *testing.T) {
		f := newScopeFixture(t, a, b)
		f.indexes[aURL.String()] = alphaEntries("1.0.0") + strings.ReplaceAll(alphaEntries("1.0.0"), "alpha", "beta")
		both := listOf(map[string]driverSpec{"alpha": {}, "beta": {}})
		planned, _, err := f.planner.plan(both, parsedLockFile{})
		require.NoError(t, err)
		lock := v2Lock(planned[0].Entry, planned[1].Entry)

		f = newScopeFixture(t, a, b)
		f.indexes[aURL.String()] = alphaEntries("1.0.0", "1.1.0") + strings.ReplaceAll(alphaEntries("1.0.0", "1.1.0"), "alpha", "beta")
		f.planner.update = lockUpdate{all: true}
		planned, _, err = f.planner.plan(both, lock)
		require.NoError(t, err)
		assert.Equal(t, "1.1.0", planned[0].Entry.Version)
		assert.Equal(t, "1.1.0", planned[1].Entry.Version)
		assert.Equal(t, map[string]int{aURL.String(): 1}, f.single)
	})

	t.Run("a key that cannot be loaded is no answer", func(t *testing.T) {
		lock := locked(t)
		broken := dbc.Registry{BaseURL: cURL, Signing: unloadableKey(t)}
		f := newScopeFixture(t, a, broken)
		f.indexes[aURL.String()] = alphaEntries("1.0.0", "1.1.0")
		f.planner.update = lockUpdate{all: true}
		_, _, err := f.planner.plan(alpha, lock)
		require.ErrorIs(t, err, os.ErrNotExist)
		assert.Contains(t, err.Error(), "cannot tell whether registry "+cURL.String()+" verifies packages with openpgp "+acme.Fingerprint())
		assert.Empty(t, f.single, "no index is fetched")
		assert.False(t, f.planner.indexLoaded)
	})

	t.Run("an unsigned registry that is now signed follows the advice", func(t *testing.T) {
		unsigned := dbc.Registry{BaseURL: aURL, Signing: dbc.Unsigned()}
		lockF := newScopeFixture(t, unsigned)
		lockF.indexes[aURL.String()] = alphaEntries("1.0.0")
		planned, _, err := lockF.planner.plan(alpha, parsedLockFile{})
		require.NoError(t, err)
		lock := v2Lock(planned[0].Entry)

		// The locked version is still wanted, so the advice upgrades it; the
		// same registry needs no declared source.
		f := newScopeFixture(t, a)
		f.indexes[aURL.String()] = alphaEntries("1.0.0", "1.1.0")
		f.planner.update = lockUpdate{drivers: lockDriverNames{"alpha"}}
		_, _, err = f.planner.plan(alpha, lock)
		require.ErrorContains(t, err, "registry "+aURL.String()+" of the lock file is now configured with openpgp "+acme.Fingerprint())
		assert.Contains(t, err.Error(), "run `dbc lock --upgrade-driver alpha --allow-signer-change alpha`; to move it to another unsigned registry")

		f = newScopeFixture(t, a)
		f.indexes[aURL.String()] = alphaEntries("1.0.0", "1.1.0")
		f.planner.update = lockUpdate{drivers: lockDriverNames{"alpha"}, allowSigners: lockDriverNames{"alpha"}}
		planned, _, err = f.planner.plan(alpha, lock)
		require.NoError(t, err)
		assert.Equal(t, acme.Fingerprint(), planned[0].Entry.Signer.Fingerprint)
		assert.NotNil(t, planned[0].signerChange)
	})

	t.Run("an unsigned driver moves to another unsigned registry by its source", func(t *testing.T) {
		unsigned := dbc.Registry{BaseURL: aURL, Signing: dbc.Unsigned()}
		other := dbc.Registry{BaseURL: cURL, Signing: dbc.Unsigned()}
		lockF := newScopeFixture(t, unsigned)
		lockF.indexes[aURL.String()] = alphaEntries("1.0.0")
		planned, _, err := lockF.planner.plan(alpha, parsedLockFile{})
		require.NoError(t, err)

		f := newScopeFixture(t, unsigned, other)
		f.indexes[cURL.String()] = alphaEntries("1.0.0")
		f.planner.allowSourceChange = true
		f.planner.update = lockUpdate{allowSigners: lockDriverNames{"alpha"}}
		source := cURL.String()
		planned, _, err = f.planner.plan(listOf(map[string]driverSpec{"alpha": {Source: &driverSource{Type: sourceTypeRegistry, URL: &source}}}), v2Lock(planned[0].Entry))
		require.NoError(t, err)
		assert.Equal(t, cURL.String(), planned[0].Entry.Source.URL)
		assert.NotNil(t, planned[0].signerChange)
	})

	t.Run("an unsigned signer needs no key", func(t *testing.T) {
		unsigned := dbc.Registry{BaseURL: aURL, Signing: dbc.Unsigned()}
		broken := dbc.Registry{BaseURL: cURL, Signing: unloadableKey(t)}
		lockF := newScopeFixture(t, unsigned)
		lockF.indexes[aURL.String()] = alphaEntries("1.0.0")
		planned, _, err := lockF.planner.plan(alpha, parsedLockFile{})
		require.NoError(t, err)

		f := newScopeFixture(t, broken, unsigned)
		f.indexes[aURL.String()] = alphaEntries("1.0.0", "1.1.0")
		f.planner.update = lockUpdate{all: true}
		planned, _, err = f.planner.plan(alpha, v2Lock(planned[0].Entry))
		require.NoError(t, err)
		assert.Equal(t, "1.1.0", planned[0].Entry.Version)
		assert.Equal(t, map[string]int{aURL.String(): 1}, f.single)
	})

	// A new driver searches every registry, a locked one only those with its
	// signer; in one plan, in either order, each index is fetched once and
	// the other signer's results do not reach the locked driver.
	for _, newName := range []string{"aardvark", "zebra"} {
		t.Run("a new driver before and after a locked one: "+newName, func(t *testing.T) {
			c := dbc.Registry{BaseURL: cURL, Signing: dbc.SignWith(acme)}
			f := newScopeFixture(t, a, b, c)
			f.indexes[aURL.String()] = alphaEntries("1.0.0", "1.1.0") + strings.ReplaceAll(alphaEntries("1.0.0"), "alpha", newName)
			f.indexes[bURL.String()] = alphaEntries("9.0.0")
			// c has the locked signer but cannot be reached: a warning, not
			// fetched again for the locked driver.
			f.down[cURL.String()] = true
			f.planner.update = lockUpdate{drivers: lockDriverNames{"alpha"}}
			list := listOf(map[string]driverSpec{"alpha": {}, newName: {}})
			planned, warnings, err := f.planner.plan(list, locked(t))
			require.NoError(t, err)
			byName := map[string]plannedDriver{}
			for _, pd := range planned {
				byName[pd.Name] = pd
			}
			assert.Equal(t, "1.1.0", byName["alpha"].Entry.Version)
			assert.Equal(t, aURL.String(), byName["alpha"].Entry.Source.URL)
			assert.Equal(t, "1.0.0", byName[newName].Entry.Version)
			assert.Contains(t, byName["alpha"].registryNotice, "selected from the registry indexes that could be fetched")
			assert.Contains(t, strings.Join(warnings, "\n"), cURL.Host)
			assert.Equal(t, map[string]int{aURL.String(): 1, bURL.String(): 1, cURL.String(): 1}, f.single)
		})
	}

	// The failure of another signer's registry, already in the snapshot of
	// every registry, does not reach a driver resolved within its signer.
	t.Run("another signer's failure in the shared cache", func(t *testing.T) {
		f := newScopeFixture(t, a, b)
		f.indexes[aURL.String()] = alphaEntries("1.0.0", "1.1.0")
		f.down[bURL.String()] = true
		_, err := f.planner.loadIndex()
		require.NoError(t, err)
		f.planner.update = lockUpdate{drivers: lockDriverNames{"alpha"}}
		planned, warnings, err := f.planner.plan(alpha, locked(t))
		require.NoError(t, err)
		assert.Equal(t, "1.1.0", planned[0].Entry.Version)
		assert.Empty(t, planned[0].registryNotice)
		assert.Empty(t, warnings)
		assert.Equal(t, map[string]int{aURL.String(): 1, bURL.String(): 1}, f.single)
	})
}
