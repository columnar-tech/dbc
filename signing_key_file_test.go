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

//go:build !js || dbcnode

package dbc

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	"github.com/Masterminds/semver/v3"
	"github.com/columnar-tech/dbc/internal/signingkey"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// keyFileProject writes a dbc.toml in dir whose registry names a key read from
// file, as written in public_key_file.
func keyFileProject(t *testing.T, dir, file string) string {
	t.Helper()
	path := filepath.Join(dir, "dbc.toml")
	content := "[signing_keys.acme]\ntype = \"openpgp\"\npublic_key_file = " + strconv.Quote(file) + "\n" +
		"[[registries]]\nurl = \"https://acme.example.com\"\nsigning_key = \"acme\"\n"
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func resolveFirstKey(t *testing.T, cfg *ProjectConfig) (*SigningKey, error) {
	t.Helper()
	c, err := NewClient(WithProjectConfig(cfg))
	require.NoError(t, err)
	return c.Registries()[0].Signing.ResolveKey()
}

func TestPublicKeyFileRelativeToTheConfig(t *testing.T) {
	key := generateTestKey(t, "acme")
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "keys"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "keys", "acme.asc"), []byte(publicArmored(t, key)), 0o600))
	path := keyFileProject(t, dir, filepath.Join("keys", "acme.asc"))

	// The working directory does not matter.
	t.Chdir(t.TempDir())
	cfg, err := LoadProjectConfig(path)
	require.NoError(t, err)
	got, err := resolveFirstKey(t, cfg)
	require.NoError(t, err)
	assert.Equal(t, key.GetFingerprint(), got.Fingerprint())
}

func TestPublicKeyFileBinary(t *testing.T) {
	key := generateTestKey(t, "acme")
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "acme.gpg"), publicBinary(t, key), 0o600))
	cfg, err := LoadProjectConfig(keyFileProject(t, dir, "acme.gpg"))
	require.NoError(t, err)
	got, err := resolveFirstKey(t, cfg)
	require.NoError(t, err)
	assert.Equal(t, key.GetFingerprint(), got.Fingerprint())
}

// The user config can name a key file anywhere, with an absolute path.
func TestPublicKeyFileAbsoluteInTheUserConfig(t *testing.T) {
	key := generateTestKey(t, "acme")
	keyPath := filepath.Join(t.TempDir(), "acme.asc")
	require.NoError(t, os.WriteFile(keyPath, []byte(publicArmored(t, key)), 0o600))
	dir := t.TempDir()
	content := "[signing_keys.acme]\ntype = \"openpgp\"\npublic_key_file = " + strconv.Quote(keyPath) + "\n" +
		"[[registries]]\nurl = \"https://acme.example.com\"\nsigning_key = \"acme\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.toml"), []byte(content), 0o600))
	global, err := LoadGlobalConfig(dir)
	require.NoError(t, err)
	c, err := NewClient(WithGlobalConfig(global))
	require.NoError(t, err)
	got, err := c.Registries()[0].Signing.ResolveKey()
	require.NoError(t, err)
	assert.Equal(t, key.GetFingerprint(), got.Fingerprint())
}

// A project's key file must be inside the directory of dbc.toml, so that a
// cloned repository cannot make dbc read a file elsewhere, such as a network
// share. The path is rejected before any file is accessed.
func TestProjectPublicKeyFileMustBeInsideTheProject(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "acme.asc")
	require.NoError(t, os.WriteFile(outside, []byte(publicArmored(t, generateTestKey(t, "acme"))), 0o600))
	names := []string{outside, filepath.Join("..", "acme.asc"), "keys/../../acme.asc"}
	if runtime.GOOS == "windows" {
		names = append(names, `\\host\share\acme.asc`, `//host/share/acme.asc`, `\\?\C:\acme.asc`, `C:acme.asc`, `\acme.asc`, `NUL`)
	}
	for _, name := range names {
		path := keyFileProject(t, t.TempDir(), name)
		_, err := LoadProjectConfig(path)
		assert.ErrorContains(t, err, "must be a path inside the directory of dbc.toml", name)
	}
}

// A symbolic link in the project cannot lead to a key file outside of it.
func TestProjectPublicKeyFileSymlinkCannotLeaveTheProject(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symbolic links needs privileges on Windows")
	}
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "acme.asc"), []byte(publicArmored(t, generateTestKey(t, "acme"))), 0o600))
	dir := t.TempDir()
	require.NoError(t, os.Symlink(filepath.Join(outside, "acme.asc"), filepath.Join(dir, "acme.asc")))
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, "keys")))

	for _, name := range []string{"acme.asc", filepath.Join("keys", "acme.asc")} {
		cfg, err := LoadProjectConfig(keyFileProject(t, dir, name))
		require.NoError(t, err)
		got, err := resolveFirstKey(t, cfg)
		assert.Nil(t, got, name)
		assert.ErrorContains(t, err, "escapes from parent", name)
	}

	// A link that stays inside the project is followed.
	key := generateTestKey(t, "inside")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "real"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "real", "inside.asc"), []byte(publicArmored(t, key)), 0o600))
	require.NoError(t, os.Symlink(filepath.Join("real", "inside.asc"), filepath.Join(dir, "inside.asc")))
	cfg, err := LoadProjectConfig(keyFileProject(t, dir, "inside.asc"))
	require.NoError(t, err)
	got, err := resolveFirstKey(t, cfg)
	require.NoError(t, err)
	assert.Equal(t, key.GetFingerprint(), got.Fingerprint())
}

// A key file is read only when a registry needs its key, so a missing file
// does not stop loading the configuration or building a client; using the
// key is an error, not a fallback to another key.
func TestPublicKeyFileIsReadWhenUsed(t *testing.T) {
	dir := t.TempDir()
	cfg, err := LoadProjectConfig(keyFileProject(t, dir, "missing.asc"))
	require.NoError(t, err)
	got, err := resolveFirstKey(t, cfg)
	assert.Nil(t, got)
	assert.ErrorIs(t, err, os.ErrNotExist)
	assert.ErrorContains(t, err, `signing key "acme"`)
	assert.ErrorContains(t, err, filepath.Join(dir, "missing.asc"))
}

// The file is read on every use, so a long-lived client sees a key file that
// is added, fixed or updated later.
func TestPublicKeyFileIsReadOnEveryUse(t *testing.T) {
	key := generateTestKey(t, "acme")
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "acme.asc")
	require.NoError(t, os.WriteFile(keyPath, []byte(publicArmored(t, key)), 0o600))
	cfg, err := LoadProjectConfig(keyFileProject(t, dir, "acme.asc"))
	require.NoError(t, err)
	c, err := NewClient(WithProjectConfig(cfg))
	require.NoError(t, err)

	first, err := c.Registries()[0].Signing.ResolveKey()
	require.NoError(t, err)
	assert.Equal(t, key.GetFingerprint(), first.Fingerprint())

	require.NoError(t, os.Remove(keyPath))
	_, err = c.Registries()[0].Signing.ResolveKey()
	assert.ErrorIs(t, err, os.ErrNotExist)

	other := generateTestKey(t, "other")
	require.NoError(t, os.WriteFile(keyPath, []byte(publicArmored(t, other)), 0o600))
	second, err := c.Registries()[0].Signing.ResolveKey()
	require.NoError(t, err)
	assert.Equal(t, other.GetFingerprint(), second.Fingerprint())
}

func TestPublicKeyFileErrors(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "keys"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "large.asc"), make([]byte, maxSigningKeySize+1), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "invalid.asc"), []byte("not a key"), 0o600))

	for _, tt := range []struct {
		name, file, want string
		invalidKey       bool
	}{
		{"directory", "keys", "not a regular file", false},
		{"too large", "large.asc", "larger than", false},
		{"not a key", "invalid.asc", "armored PGP PUBLIC KEY BLOCK", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := LoadProjectConfig(keyFileProject(t, dir, tt.file))
			require.NoError(t, err)
			_, err = resolveFirstKey(t, cfg)
			assert.ErrorContains(t, err, tt.want)
			assert.ErrorContains(t, err, filepath.Join(dir, tt.file))
			// A list of keys tells a bad key from an unreadable file by
			// the error's type, not by its message.
			_, invalid := errors.AsType[*signingkey.InvalidKeyError](err)
			assert.Equal(t, tt.invalidKey, invalid)
		})
	}

	path := filepath.Join(t.TempDir(), "dbc.toml")
	require.NoError(t, os.WriteFile(path, []byte("[signing_keys.acme]\ntype = \"openpgp\"\npublic_key_file = \"\"\n"), 0o600))
	_, err := LoadProjectConfig(path)
	assert.ErrorContains(t, err, "public_key_file must not be empty")
}

// A relative public_key_file needs the file that defines it; a configuration
// built in memory has none.
func TestRelativePublicKeyFileNeedsAConfigFile(t *testing.T) {
	file := "acme.asc"
	cfg := &ProjectConfig{
		Registries:  []RegistryEntry{{URL: "https://acme.example.com", SigningKey: "acme"}},
		SigningKeys: map[string]SigningKeyDefinition{"acme": {Type: SigningKeyTypeOpenPGP, PublicKeyFile: &file}},
	}
	_, err := NewClient(WithProjectConfig(cfg))
	assert.ErrorContains(t, err, "is relative")
}

// The base of a relative public_key_file is the directory of the config file
// as named, not the target of a symbolic link to it.
func TestPublicKeyFileBaseIsNotResolvedThroughSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symbolic links needs privileges on Windows")
	}
	key := generateTestKey(t, "acme")
	real, link := t.TempDir(), t.TempDir()
	path := keyFileProject(t, real, "acme.asc")
	require.NoError(t, os.Symlink(path, filepath.Join(link, "dbc.toml")))
	require.NoError(t, os.WriteFile(filepath.Join(link, "acme.asc"), []byte(publicArmored(t, key)), 0o600))

	cfg, err := LoadProjectConfig(filepath.Join(link, "dbc.toml"))
	require.NoError(t, err)
	got, err := resolveFirstKey(t, cfg)
	require.NoError(t, err)
	assert.Equal(t, key.GetFingerprint(), got.Fingerprint())
}

func TestPublicKeyFilePolicyEqual(t *testing.T) {
	dir := t.TempDir()
	a, err := newSigningKeyFile(filepath.Join(dir, "a.asc"), "", false)
	require.NoError(t, err)
	a2, err := newSigningKeyFile("a.asc", filepath.Join(dir, "dbc.toml"), false)
	require.NoError(t, err)
	b, err := newSigningKeyFile(filepath.Join(dir, "b.asc"), "", false)
	require.NoError(t, err)
	policy := func(f *signingKeyFile) SigningPolicy {
		return SigningPolicy{kind: signingFromFile, file: f}
	}
	assert.True(t, policy(a).Equal(policy(a2)))
	assert.False(t, policy(a).Equal(policy(b)))
}

// On Windows, a path rooted without a drive, or with a drive but not rooted,
// depends on the current drive or directory, so it is rejected rather than
// joined to the directory of the configuration file.
func TestPublicKeyFileRejectsDriveDependentPaths(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows has drive-relative paths")
	}
	definedIn := filepath.Join(t.TempDir(), "dbc.toml")
	for _, name := range []string{`\keys\a.asc`, `/keys/a.asc`, `C:keys\a.asc`} {
		_, err := newSigningKeyFile(name, definedIn, false)
		assert.ErrorContains(t, err, "absolute path with a drive", name)
	}
}

// TestSigningOperationReadsAKeyFileOnce pins that one operation compares
// signers and verifies with the certificate it read first, even when the
// file changes meanwhile, and that the next operation reads the file again.
func TestSigningOperationReadsAKeyFileOnce(t *testing.T) {
	key := generateTestKey(t, "acme")
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "acme.asc")
	require.NoError(t, os.WriteFile(keyPath, []byte(publicArmored(t, key)), 0o600))
	cfg, err := LoadProjectConfig(keyFileProject(t, dir, "acme.asc"))
	require.NoError(t, err)
	c, err := NewClient(WithProjectConfig(cfg))
	require.NoError(t, err)
	fromFile := c.Registries()[0]
	inline, err := NewArmoredOpenPGPSigningKey(publicArmored(t, key))
	require.NoError(t, err)
	other := &Registry{BaseURL: mustParseURL("https://other.test"), Signing: SignWith(inline)}

	drivers := []Driver{{Path: "shared", Registry: &fromFile}, {Path: "shared", Registry: other,
		PkgInfo: []pkginfo{{Version: semver.MustParse("1.0.0"), Packages: []pkgEntry{{PlatformTuple: "linux_amd64"}}}}}}
	req := Request{Name: "shared", Targets: []string{"linux_amd64"}}

	var op SigningOperation
	_, err = selectTestPackage(&op, drivers, nil, req, "linux_amd64")
	require.NoError(t, err, "the file holds the same certificate as the inline key")

	replaced := generateTestKey(t, "replaced")
	require.NoError(t, os.WriteFile(keyPath, []byte(publicArmored(t, replaced)), 0o600))

	// A copy of the registry, as a single-registry fetch makes, still gets
	// the certificate that the signer check compared.
	registryCopy := fromFile
	got, err := op.ResolveKey(registryCopy.Signing)
	require.NoError(t, err)
	assert.Equal(t, key.GetFingerprint(), got.Fingerprint())
	_, err = selectTestPackage(&op, drivers, nil, req, "linux_amd64")
	require.NoError(t, err)

	// The next operation reads the file again and sees the new key.
	var next SigningOperation
	got, err = next.ResolveKey(fromFile.Signing)
	require.NoError(t, err)
	assert.Equal(t, replaced.GetFingerprint(), got.Fingerprint())
	_, err = selectTestPackage(&next, drivers, nil, req, "linux_amd64")
	var conflict *SignerConflictError
	require.ErrorAs(t, err, &conflict)
}

// TestProjectSigningPolicy pins that a source of the project other than a
// registry gets the policy of a project definition by name, shared with the
// project's registries, so one operation reads the key file once for both;
// also when the registries are replaced, and never from the global config.
func TestProjectSigningPolicy(t *testing.T) {
	key := generateTestKey(t, "acme")
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "acme.asc")
	require.NoError(t, os.WriteFile(keyPath, []byte(publicArmored(t, key)), 0o600))
	cfg, err := LoadProjectConfig(keyFileProject(t, dir, "acme.asc"))
	require.NoError(t, err)

	t.Run("shared with the registries", func(t *testing.T) {
		c, err := NewClient(WithProjectConfig(cfg))
		require.NoError(t, err)
		policy, err := c.ProjectSigningPolicy("acme")
		require.NoError(t, err)

		var op SigningOperation
		first, err := op.ResolveKey(c.Registries()[0].Signing)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(keyPath, []byte(publicArmored(t, generateTestKey(t, "replaced"))), 0o600))
		t.Cleanup(func() { require.NoError(t, os.WriteFile(keyPath, []byte(publicArmored(t, key)), 0o600)) })
		second, err := op.ResolveKey(policy)
		require.NoError(t, err)
		assert.Same(t, first, second, "the registry and the other source read the file once")
	})

	t.Run("with replaced registries", func(t *testing.T) {
		c, err := NewClient(WithProjectConfig(cfg), WithBaseURL("https://override.example.com"))
		require.NoError(t, err)
		require.Len(t, c.Registries(), 1)
		assert.True(t, c.Registries()[0].Signing.Equal(SigningPolicy{}), "the replacement registry uses the Columnar key")
		policy, err := c.ProjectSigningPolicy("acme")
		require.NoError(t, err)
		got, err := policy.ResolveKey()
		require.NoError(t, err)
		assert.Equal(t, key.GetFingerprint(), got.Fingerprint())
	})

	t.Run("not from the global config", func(t *testing.T) {
		armored := publicArmored(t, generateTestKey(t, "other"))
		global := &GlobalConfig{SigningKeys: map[string]SigningKeyDefinition{
			"other": {Type: SigningKeyTypeOpenPGP, PublicKey: &armored},
		}}
		c, err := NewClient(WithGlobalConfig(global), WithProjectConfig(cfg))
		require.NoError(t, err)
		_, err = c.ProjectSigningPolicy("other")
		assert.ErrorContains(t, err, `signing_key "other" is not defined in [signing_keys] of the project`)
	})

	t.Run("without a project", func(t *testing.T) {
		c, err := NewClient()
		require.NoError(t, err)
		_, err = c.ProjectSigningPolicy("acme")
		assert.ErrorContains(t, err, "without a project configuration")
	})
}

// Replaced registries are not parsed, so an invalid registry entry of the
// project does not stop a client whose registries are replaced, while its
// signing key definitions are still checked.
func TestProjectSigningPolicyWithInvalidReplacedRegistries(t *testing.T) {
	armored := publicArmored(t, generateTestKey(t, "acme"))
	cfg := &ProjectConfig{
		Registries:  []RegistryEntry{{URL: "not a url"}},
		SigningKeys: map[string]SigningKeyDefinition{"acme": {Type: SigningKeyTypeOpenPGP, PublicKey: &armored}},
	}
	for name, opt := range map[string]Option{
		"WithBaseURL":    WithBaseURL("https://override.example.com"),
		"WithRegistries": WithRegistries([]Registry{{BaseURL: mustParseURL("https://explicit.example.com")}}),
	} {
		t.Run(name, func(t *testing.T) {
			c, err := NewClient(WithProjectConfig(cfg), opt)
			require.NoError(t, err)
			_, err = c.ProjectSigningPolicy("acme")
			require.NoError(t, err)

			bad := *cfg
			bad.SigningKeys = map[string]SigningKeyDefinition{"acme": {Type: SigningKeyTypeOpenPGP}}
			_, err = NewClient(WithProjectConfig(&bad), opt)
			assert.ErrorContains(t, err, `signing key "acme"`)
		})
	}
	_, err := NewClient(WithProjectConfig(cfg))
	assert.Error(t, err, "merged registries are still checked")
}

// A URL pasted into public_key_file by mistake can carry credentials, so
// neither its definition errors nor its read errors repeat it.
func TestKeyFileURLIsNotRepeated(t *testing.T) {
	dir := t.TempDir()
	_, err := newSigningKeyFile("/https://user:s3cret@keys.test/key.asc", filepath.Join(dir, "dbc.toml"), true)
	require.ErrorContains(t, err, "public_key_file must be a path inside the directory of dbc.toml")
	assert.NotContains(t, err.Error(), "s3cret")

	const name = "https://user:s3cret@keys.test/key.asc"
	f, err := newSigningKeyFile(name, filepath.Join(dir, "config.toml"), false)
	require.NoError(t, err)
	_, err = f.load()
	require.EqualError(t, err, "public_key_file: could not read the key file")
	var pathErr *fs.PathError
	assert.ErrorAs(t, err, &pathErr, "the cause is kept")

	if runtime.GOOS != "windows" {
		// The URL is a relative path on Unix, so a file can be there.
		require.NoError(t, os.MkdirAll(filepath.Dir(f.path), 0o755))
		require.NoError(t, os.WriteFile(f.path, []byte("not a key"), 0o644))
		_, err = f.load()
		require.EqualError(t, err, "public_key_file: invalid public key")
		var invalid *signingkey.InvalidKeyError
		assert.ErrorAs(t, err, &invalid, "a hidden path keeps the kind of error")
	}

	// An ordinary path is still named.
	f, err = newSigningKeyFile("keys/missing.asc", filepath.Join(dir, "config.toml"), false)
	require.NoError(t, err)
	_, err = f.load()
	assert.ErrorContains(t, err, filepath.Join("keys", "missing.asc"))
}
