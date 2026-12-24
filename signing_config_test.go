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
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tomlString quotes s as a TOML multi-line literal string.
func tomlString(s string) string { return "'''\n" + s + "'''" }

func writeProject(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "dbc.toml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func TestLoadProjectConfigSigningKeys(t *testing.T) {
	key := generateTestKey(t, "acme")
	armored := publicArmored(t, key)
	acme := "[signing_keys.acme]\ntype = \"openpgp\"\npublic_key = " + tomlString(armored) + "\n"

	path := writeProject(t, acme+`
[[registries]]
url = "https://acme.example.com"
signing_key = "acme"

[[registries]]
url = "https://unsigned.example.com"
signing_key = false

[[registries]]
url = "https://columnar.example.com"
`)
	cfg, err := LoadProjectConfig(path)
	require.NoError(t, err)
	require.Len(t, cfg.Registries, 3)
	assert.Equal(t, "acme", cfg.Registries[0].SigningKey)
	assert.Equal(t, false, cfg.Registries[1].SigningKey)
	assert.Nil(t, cfg.Registries[2].SigningKey)

	c, err := NewClient(WithProjectConfig(cfg), WithRegistries(nil))
	require.NoError(t, err)
	assert.Empty(t, c.Registries(), "WithRegistries still wins over the project config")

	c, err = NewClient(WithProjectConfig(cfg))
	require.NoError(t, err)
	regs := c.Registries()
	require.GreaterOrEqual(t, len(regs), 3)

	got, err := regs[0].Signing.ResolveKey()
	require.NoError(t, err)
	assert.Equal(t, key.GetFingerprint(), got.Fingerprint())
	assert.Equal(t, `signing key "acme"`, regs[0].Signing.String())

	got, err = regs[1].Signing.ResolveKey()
	require.NoError(t, err)
	assert.Nil(t, got)
	assert.True(t, regs[1].Signing.IsUnsigned())

	got, err = regs[2].Signing.ResolveKey()
	require.NoError(t, err)
	assert.Equal(t, columnarFingerprint, got.Fingerprint())
}

func TestBuiltInSigningKey(t *testing.T) {
	var global *GlobalConfig
	named, err := global.SigningPolicy("columnar")
	require.NoError(t, err)
	copyKey, err := NewArmoredOpenPGPSigningKey(armoredPubKey)
	require.NoError(t, err)
	assert.True(t, named.Equal(SigningPolicy{}))
	assert.True(t, SigningPolicy{}.Equal(SignWith(copyKey)))

	project := &ProjectConfig{Registries: []RegistryEntry{{
		URL: "https://named.example.com", SigningKey: "columnar",
	}}}
	c, err := NewClient(WithProjectConfig(project))
	require.NoError(t, err)
	projectPolicy, err := c.ProjectSigningPolicy("columnar")
	require.NoError(t, err)
	assert.Equal(t, named, projectPolicy)
	for _, entry := range c.ConfiguredRegistries() {
		assert.Equal(t, named, entry.Registry.Signing)
		key, err := entry.Registry.Signing.ResolveKey()
		require.NoError(t, err)
		assert.Equal(t, columnarFingerprint, key.Fingerprint())
	}

	u := mustParseURL("https://custom.example.com")
	explicit := []Registry{{BaseURL: u}}
	for _, opt := range []Option{WithBaseURL(u.String()), WithRegistries(explicit)} {
		c, err := NewClient(opt)
		require.NoError(t, err)
		require.Len(t, c.Registries(), 1)
		assert.Equal(t, named, c.Registries()[0].Signing)
		assert.Equal(t, named, c.ConfiguredRegistries()[0].Registry.Signing)
		assert.Zero(t, explicit[0].Signing)
		key, err := c.Registries()[0].Signing.ResolveKey()
		require.NoError(t, err)
		assert.Equal(t, columnarFingerprint, key.Fingerprint())
	}
}

func TestBuiltInSigningKeyCannotBeRedefined(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[signing_keys.columnar]\n"), 0o600))
	_, err := LoadGlobalConfig(dir)
	require.ErrorContains(t, err, "reserved for a built-in signing key")

	keys := map[string]SigningKeyDefinition{"columnar": {}}
	global := &GlobalConfig{SigningKeys: keys}
	_, err = global.SigningPolicy("columnar")
	require.ErrorContains(t, err, "reserved for a built-in signing key")
	_, err = NewClient(WithGlobalConfig(global))
	require.ErrorContains(t, err, "reserved for a built-in signing key")
	_, err = NewClient(WithGlobalConfig(global), WithRegistries(nil))
	require.NoError(t, err)
	_, err = NewClient(WithGlobalConfig(global), WithBaseURL("https://custom.example.com"))
	require.NoError(t, err)
	_, err = NewClient(WithProjectConfig(&ProjectConfig{SigningKeys: keys}), WithRegistries(nil))
	require.ErrorContains(t, err, "reserved for a built-in signing key")
}

func TestLoadProjectConfigSigningKeyErrors(t *testing.T) {
	armored := publicArmored(t, generateTestKey(t, "acme"))
	private, err := generateTestKey(t, "private").Armor()
	require.NoError(t, err)
	def := func(name, body string) string { return fmt.Sprintf("[signing_keys.%s]\n%s\n", name, body) }
	openpgp := "type = \"openpgp\"\npublic_key = " + tomlString(armored)
	registry := func(value string) string {
		return "[[registries]]\nurl = \"https://acme.example.com\"\nsigning_key = " + value + "\n"
	}

	tests := []struct {
		name string
		toml string
		want string
	}{
		{"undefined name", registry(`"acme"`), "invalid registries[0].signing_key: not defined"},
		{"true", registry("true"), "invalid registries[0].signing_key: true is not valid"},
		{"empty name", registry(`""`), "must not be empty"},
		{"number", registry("1"), "not int64"},
		{"table", registry("{ name = \"acme\" }"), "not map[string]interface {}"},
		{"columnar defined", def("columnar", openpgp), "reserved"},
		{"missing type", def("acme", "public_key = "+tomlString(armored)), "type is required"},
		{"unknown type", def("acme", "type = \"minisign\"\npublic_key = \"x\""), `unsupported type; the supported type is "openpgp"`},
		{"no key", def("acme", `type = "openpgp"`), "exactly one of public_key and public_key_file"},
		{"both inputs", def("acme", openpgp+"\npublic_key_file = \"acme.asc\""), "exactly one of public_key and public_key_file"},
		{"empty key", def("acme", "type = \"openpgp\"\npublic_key = \"\""), "public_key must not be empty"},
		{"not a key", def("acme", "type = \"openpgp\"\npublic_key = \"nope\""), "armored PGP PUBLIC KEY BLOCK"},
		{"private key", def("acme", "type = \"openpgp\"\npublic_key = "+tomlString(private)), "private"},
		// A definition that no registry names is still checked.
		{"unused invalid key", def("unused", "type = \"openpgp\"\npublic_key = \"nope\""), `signing key "unused"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeProject(t, tt.toml)
			_, err := LoadProjectConfig(path)
			require.ErrorContains(t, err, tt.want)
			assert.ErrorContains(t, err, path)
		})
	}
}

// A signing_key name is looked up only in the file that declares the
// registry: a project cannot name a key of the user config, and the other
// way around.
func TestSigningKeyNamesAreScopedToTheirFile(t *testing.T) {
	armored := publicArmored(t, generateTestKey(t, "acme"))
	global := &GlobalConfig{
		SigningKeys: map[string]SigningKeyDefinition{"acme": {Type: SigningKeyTypeOpenPGP, PublicKey: &armored}},
	}
	project := &ProjectConfig{Registries: []RegistryEntry{{URL: "https://acme.example.com", SigningKey: "acme"}}}
	_, err := NewClient(WithGlobalConfig(global), WithProjectConfig(project))
	assert.ErrorContains(t, err, "invalid registries[0].signing_key: not defined")

	global = &GlobalConfig{Registries: []RegistryEntry{{URL: "https://acme.example.com", SigningKey: "acme"}}}
	project = &ProjectConfig{
		SigningKeys: map[string]SigningKeyDefinition{"acme": {Type: SigningKeyTypeOpenPGP, PublicKey: &armored}},
	}
	_, err = NewClient(WithGlobalConfig(global), WithProjectConfig(project))
	assert.ErrorContains(t, err, "invalid registries[0].signing_key: not defined")
}

// A project can declare a registry that the user config or dbc's defaults
// also declare only with the same signing policy; it cannot change how that
// registry is verified.
func TestProjectCannotChangeTheSigningPolicyOfATrustedRegistry(t *testing.T) {
	armored := publicArmored(t, generateTestKey(t, "acme"))
	other := publicArmored(t, generateTestKey(t, "other"))
	keyFile := filepath.Join(t.TempDir(), "acme.asc")
	require.NoError(t, os.WriteFile(keyFile, []byte(armored), 0o600))
	inline := func(armored string) map[string]SigningKeyDefinition {
		return map[string]SigningKeyDefinition{"acme": {Type: SigningKeyTypeOpenPGP, PublicKey: &armored}}
	}
	fromFile := map[string]SigningKeyDefinition{"acme": {Type: SigningKeyTypeOpenPGP, PublicKeyFile: &keyFile}}
	relFile := "acme.asc"
	userAcme := func(keys map[string]SigningKeyDefinition) *GlobalConfig {
		return &GlobalConfig{
			Registries:  []RegistryEntry{{URL: "https://acme.example.com", SigningKey: "acme"}},
			SigningKeys: keys,
		}
	}
	tests := []struct {
		name    string
		global  *GlobalConfig
		project *ProjectConfig
		wantErr bool
		// wantMsg is the expected error, if not a rejected redeclaration.
		wantMsg string
	}{
		{
			name:    "project omits the key of a user registry",
			global:  userAcme(inline(armored)),
			project: &ProjectConfig{Registries: []RegistryEntry{{URL: "https://acme.example.com"}}},
			wantErr: true,
		},
		{
			name:    "project declares a user registry unsigned",
			global:  userAcme(inline(armored)),
			project: &ProjectConfig{Registries: []RegistryEntry{{URL: "https://ACME.example.com/", SigningKey: false}}},
			wantErr: true,
		},
		{
			name:   "project declares another key for a user registry",
			global: userAcme(inline(armored)),
			project: &ProjectConfig{
				Registries:  []RegistryEntry{{URL: "https://acme.example.com", SigningKey: "acme"}},
				SigningKeys: inline(other),
			},
			wantErr: true,
		},
		{
			name:   "project declares the same key for a user registry",
			global: userAcme(inline(armored)),
			project: &ProjectConfig{
				Registries:  []RegistryEntry{{URL: "https://acme.example.com", SigningKey: "mine"}},
				SigningKeys: map[string]SigningKeyDefinition{"mine": inline(armored)["acme"]},
			},
		},
		{
			name:   "key files are not compared",
			global: userAcme(fromFile),
			project: &ProjectConfig{
				Registries:  []RegistryEntry{{URL: "https://acme.example.com", SigningKey: "acme"}},
				SigningKeys: map[string]SigningKeyDefinition{"acme": {Type: SigningKeyTypeOpenPGP, PublicKeyFile: &relFile}},
				Path:        filepath.Join(filepath.Dir(keyFile), "dbc.toml"),
			},
			wantErr: true,
		},
		{
			name:    "project declares the default registry unsigned",
			project: &ProjectConfig{Registries: []RegistryEntry{{URL: "https://dbc-cdn.columnar.tech", SigningKey: false}}},
			wantErr: true,
		},
		{
			name: "project exclude_builtin_registries does not lift the check",
			project: &ProjectConfig{
				Registries:               []RegistryEntry{{URL: "https://dbc-cdn.columnar.tech", SigningKey: false}},
				ExcludeBuiltinRegistries: true,
			},
			wantErr: true,
		},
		{
			name: "a query is the same registry",
			project: &ProjectConfig{
				Registries:               []RegistryEntry{{URL: "https://dbc-cdn.columnar.tech/?tenant=example", SigningKey: false}},
				ExcludeBuiltinRegistries: true,
			},
			wantErr: true,
		},
		{
			name:    "user information is the same registry",
			project: &ProjectConfig{Registries: []RegistryEntry{{URL: "https://someone@dbc-cdn.columnar.tech", SigningKey: false}}},
			wantErr: true,
		},
		{
			name:    "a query tenant with the same policy",
			project: &ProjectConfig{Registries: []RegistryEntry{{URL: "https://dbc-cdn.columnar.tech/?tenant=example"}}},
		},
		{
			name:    "another path is another registry",
			project: &ProjectConfig{Registries: []RegistryEntry{{URL: "https://dbc-cdn.columnar.tech/other", SigningKey: false}}},
		},
		{
			name: "user tenants with different policies",
			global: &GlobalConfig{
				Registries: []RegistryEntry{
					{URL: "https://acme.example.com/?tenant=a", SigningKey: "acme"},
					{URL: "https://acme.example.com/?tenant=b", SigningKey: false},
				},
				SigningKeys: inline(armored),
			},
			project: &ProjectConfig{
				Registries:  []RegistryEntry{{URL: "https://acme.example.com/?tenant=c", SigningKey: "acme"}},
				SigningKeys: inline(armored),
			},
			wantErr: true,
		},
		{
			name: "user config overrides a default with its own key",
			global: &GlobalConfig{
				Registries:  []RegistryEntry{{URL: "https://dbc-cdn.columnar.tech", SigningKey: "acme"}},
				SigningKeys: inline(armored),
			},
			project: &ProjectConfig{
				Registries:  []RegistryEntry{{URL: "https://dbc-cdn.columnar.tech/", SigningKey: "acme"}},
				SigningKeys: inline(armored),
			},
		},
		{
			name:    "the default port is the same registry",
			project: &ProjectConfig{Registries: []RegistryEntry{{URL: "https://dbc-cdn.columnar.tech:443/", SigningKey: false}}},
			wantErr: true,
		},
		{
			// Requests clean the path, so these spellings fetch the same
			// index; they are rejected rather than told apart, also when
			// the project excludes the defaults.
			name: "another spelling of the path is rejected",
			project: &ProjectConfig{
				Registries:               []RegistryEntry{{URL: "https://dbc-cdn.columnar.tech/.", SigningKey: false}},
				ExcludeBuiltinRegistries: true,
			},
			wantErr: true,
			wantMsg: `must not contain empty, "." or ".." segments`,
		},
		{
			name:    "an escaped dot segment is rejected",
			project: &ProjectConfig{Registries: []RegistryEntry{{URL: "https://acme.example.com/a/%2E%2E", SigningKey: false}}},
			wantErr: true,
			wantMsg: `must not contain empty, "." or ".." segments`,
		},
		{
			name:    "project declares the default registry with the Columnar key",
			project: &ProjectConfig{Registries: []RegistryEntry{{URL: "https://dbc-cdn.columnar.tech"}}},
		},
		{
			name: "project declares the default registry with an inline Columnar key",
			project: &ProjectConfig{
				Registries:  []RegistryEntry{{URL: "https://dbc-cdn.columnar.tech", SigningKey: "columnar-release"}},
				SigningKeys: map[string]SigningKeyDefinition{"columnar-release": {Type: SigningKeyTypeOpenPGP, PublicKey: &armoredPubKey}},
			},
		},
		{
			name: "user config excludes the defaults",
			global: &GlobalConfig{
				Registries:               []RegistryEntry{{URL: "https://mirror.example.com"}},
				ExcludeBuiltinRegistries: true,
			},
			project: &ProjectConfig{Registries: []RegistryEntry{{URL: "https://dbc-cdn.columnar.tech", SigningKey: false}}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.name == "key files are not compared" && !keyFilesSupported {
				t.Skip("the browser build has no key files")
			}
			opts := []Option{WithProjectConfig(tt.project)}
			if tt.global != nil {
				opts = append(opts, WithGlobalConfig(tt.global))
			}
			_, err := NewClient(opts...)
			if tt.wantErr {
				want := tt.wantMsg
				if want == "" {
					want = "a project cannot change how that registry is verified"
				}
				assert.ErrorContains(t, err, want)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestLoadGlobalConfigSigningKeys(t *testing.T) {
	dir := t.TempDir()
	armored := publicArmored(t, generateTestKey(t, "acme"))
	content := "[signing_keys.acme]\ntype = \"openpgp\"\npublic_key = " + tomlString(armored) + "\n" +
		"[[registries]]\nurl = \"https://acme.example.com\"\nsigning_key = \"acme\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.toml"), []byte(content), 0o600))
	cfg, err := LoadGlobalConfig(dir)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "config.toml"), cfg.Path)
	assert.Contains(t, cfg.SigningKeys, "acme")

	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.toml"),
		[]byte("[[registries]]\nurl = \"https://acme.example.com\"\nsigning_key = \"missing\"\n"), 0o600))
	_, err = LoadGlobalConfig(dir)
	assert.ErrorContains(t, err, "invalid registries[0].signing_key: not defined")
}

func TestExplicitRegistrySigningPolicy(t *testing.T) {
	key, err := NewOpenPGPSigningKey([]byte(publicArmored(t, generateTestKey(t, "acme"))))
	require.NoError(t, err)
	u := mustParseURL("https://acme.example.com")

	c, err := NewClient(WithRegistries([]Registry{{BaseURL: u, Signing: SignWith(key)}}))
	require.NoError(t, err)
	got, err := c.Registries()[0].Signing.ResolveKey()
	require.NoError(t, err)
	assert.Same(t, key, got)

	for _, policy := range []SigningPolicy{SignWith(nil), SignWith(&SigningKey{})} {
		_, err = NewClient(WithRegistries([]Registry{{BaseURL: u, Signing: policy}}))
		assert.ErrorContains(t, err, "has no key")
		_, err = policy.ResolveKey()
		assert.ErrorContains(t, err, "has no key")
	}
}

func TestSigningPolicyEqual(t *testing.T) {
	a, err := NewOpenPGPSigningKey([]byte(publicArmored(t, generateTestKey(t, "a"))))
	require.NoError(t, err)
	b, err := NewOpenPGPSigningKey([]byte(publicArmored(t, generateTestKey(t, "b"))))
	require.NoError(t, err)
	assert.True(t, SigningPolicy{}.Equal(SigningPolicy{}))
	assert.False(t, SignWith(nil).Equal(SignWith(nil)))
	assert.False(t, SigningPolicy{}.Equal(SignWith(nil)))
	assert.Equal(t, `signing key "columnar"`, SigningPolicy{}.String())
	assert.True(t, Unsigned().Equal(Unsigned()))
	assert.True(t, SignWith(a).Equal(SignWith(a)))
	assert.False(t, SignWith(a).Equal(SignWith(b)))
	assert.False(t, SignWith(a).Equal(SigningPolicy{}))
	assert.False(t, Unsigned().Equal(SigningPolicy{}))

	// The same primary key with one more packet, as after adding a subkey or
	// a revocation, is a different certificate.
	key := generateTestKey(t, "c")
	c1, err := NewOpenPGPSigningKey(publicBinary(t, key))
	require.NoError(t, err)
	padding := []byte{0xd5, 0x02, 0x00, 0x00}
	c2, err := NewOpenPGPSigningKey(append(publicBinary(t, key), padding...))
	require.NoError(t, err)
	require.Equal(t, c1.Fingerprint(), c2.Fingerprint())
	assert.False(t, SignWith(c1).Equal(SignWith(c2)))
}

func TestProjectConfigValidate(t *testing.T) {
	assert.NoError(t, (&ProjectConfig{}).Validate())
	err := (&ProjectConfig{Registries: []RegistryEntry{{URL: "https://a.example.com", SigningKey: true}}}).Validate()
	assert.ErrorContains(t, err, "invalid registries[0].signing_key: true is not valid")
}

// signing_key = false must survive a decode and encode round trip, which the
// CLI does when it writes dbc.toml back.
func TestRegistryEntrySigningKeyRoundTrip(t *testing.T) {
	in := "[[registries]]\nurl = 'https://a.example.com'\nsigning_key = false\n\n" +
		"[[registries]]\nurl = 'https://b.example.com'\nsigning_key = 'acme'\n\n" +
		"[[registries]]\nurl = 'https://c.example.com'\n"
	var cfg struct {
		Registries []RegistryEntry `toml:"registries"`
	}
	require.NoError(t, toml.Unmarshal([]byte(in), &cfg))
	out, err := toml.Marshal(cfg)
	require.NoError(t, err)
	assert.Contains(t, string(out), "signing_key = false")
	assert.Contains(t, string(out), "signing_key = 'acme'")
	assert.Equal(t, 2, strings.Count(string(out), "signing_key"))
}

// TestRegistryPathEscapes pins that the spelling of escapes in a registry's
// path, which requests resolve to the same path, does not make it another
// registry, while a reserved character keeps its meaning.
func TestRegistryPathEscapes(t *testing.T) {
	user := &GlobalConfig{Registries: []RegistryEntry{{URL: "https://acme.example.com/drivers", SigningKey: false}}}

	_, err := NewClient(WithGlobalConfig(user), WithProjectConfig(&ProjectConfig{
		Registries: []RegistryEntry{{URL: "https://acme.example.com/%64rivers"}},
	}))
	assert.ErrorContains(t, err, "a project cannot change how that registry is verified")

	c, err := NewClient(WithGlobalConfig(user), WithProjectConfig(&ProjectConfig{
		Registries: []RegistryEntry{{URL: "https://acme.example.com/DRIV%65RS/", SigningKey: false}, {URL: "https://acme.example.com/%64rivers", SigningKey: false}},
	}))
	require.NoError(t, err)
	var paths []string
	for _, r := range c.Registries() {
		if r.BaseURL.Host == "acme.example.com" {
			paths = append(paths, r.BaseURL.EscapedPath())
		}
	}
	assert.Len(t, paths, 2, "DRIVeRS is another path; %64rivers is the user's drivers: %v", paths)

	// An escaped reserved character is another path.
	_, err = NewClient(WithGlobalConfig(user), WithProjectConfig(&ProjectConfig{
		Registries: []RegistryEntry{{URL: "https://acme.example.com/drivers%3A"}, {URL: "https://acme.example.com/drivers:"}},
	}))
	assert.NoError(t, err)
}

func TestGlobalConfigSigningPolicy(t *testing.T) {
	armored := publicArmored(t, generateTestKey(t, "acme"))
	keyFile := "acme.asc"
	cfg := &GlobalConfig{
		SigningKeys: map[string]SigningKeyDefinition{
			"acme": {Type: SigningKeyTypeOpenPGP, PublicKey: &armored},
			// "false" is an ordinary name.
			"false": {Type: SigningKeyTypeOpenPGP, PublicKey: &armored},
			"file":  {Type: SigningKeyTypeOpenPGP, PublicKeyFile: &keyFile},
			"bad":   {Type: "minisign", PublicKey: &armored},
		},
		Path: filepath.Join(t.TempDir(), "config.toml"),
	}

	for _, name := range []string{"acme", "false", "columnar"} {
		policy, err := cfg.SigningPolicy(name)
		require.NoError(t, err, name)
		assert.False(t, policy.IsUnsigned(), name)
	}
	policy, err := cfg.SigningPolicy("file")
	if !keyFilesSupported {
		assert.ErrorContains(t, err, "not supported in the browser")
	} else {
		// The relative key file is resolved against the config file and
		// read only when the key is resolved, so a missing one fails then.
		require.NoError(t, err)
		assert.False(t, policy.IsUnsigned())
		_, err = policy.ResolveKey()
		assert.Error(t, err)
	}

	for name, msg := range map[string]string{
		"":        "must not be empty",
		"missing": "not defined in [signing_keys] of the user config",
		"bad":     `unsupported type; the supported type is "openpgp"`,
	} {
		_, err := cfg.SigningPolicy(name)
		assert.ErrorContains(t, err, msg, name)
	}

	var none *GlobalConfig
	_, err = none.SigningPolicy("acme")
	assert.ErrorContains(t, err, "not defined in [signing_keys] of the user config")
}

func TestSigningPolicyKeyName(t *testing.T) {
	armored := publicArmored(t, generateTestKey(t, "acme"))
	keyFile := "acme.asc"
	cfg := &GlobalConfig{
		SigningKeys: map[string]SigningKeyDefinition{
			"acme": {Type: SigningKeyTypeOpenPGP, PublicKey: &armored},
			"file": {Type: SigningKeyTypeOpenPGP, PublicKeyFile: &keyFile},
		},
		Path: filepath.Join(t.TempDir(), "config.toml"),
	}
	names := []string{"acme", "columnar"}
	if keyFilesSupported {
		names = append(names, "file")
	}
	for _, name := range names {
		policy, err := cfg.SigningPolicy(name)
		require.NoError(t, err, name)
		assert.Equal(t, name, policy.KeyName())
	}

	key, err := NewOpenPGPSigningKey([]byte(armored))
	require.NoError(t, err)
	assert.Equal(t, "columnar", SigningPolicy{}.KeyName())
	assert.Empty(t, SignWith(key).KeyName())
	assert.Empty(t, Unsigned().KeyName())
}

func TestConfiguredSigningKeys(t *testing.T) {
	armored := publicArmored(t, generateTestKey(t, "acme"))
	other := publicArmored(t, generateTestKey(t, "other"))
	keyFile := "missing.asc"
	project := &ProjectConfig{
		SigningKeys: map[string]SigningKeyDefinition{
			"zeta": {Type: SigningKeyTypeOpenPGP, PublicKey: &armored},
			"acme": {Type: SigningKeyTypeOpenPGP, PublicKey: &other},
		},
		Path: filepath.Join(t.TempDir(), "dbc.toml"),
	}
	userKeys := map[string]SigningKeyDefinition{
		"acme": {Type: SigningKeyTypeOpenPGP, PublicKey: &armored},
	}
	if keyFilesSupported {
		userKeys["file"] = SigningKeyDefinition{Type: SigningKeyTypeOpenPGP, PublicKeyFile: &keyFile}
	}
	global := &GlobalConfig{SigningKeys: userKeys, ExcludeBuiltinRegistries: true, Path: filepath.Join(t.TempDir(), "config.toml")}

	keys, err := ConfiguredSigningKeys(global, project)
	require.NoError(t, err)
	type row struct {
		name   string
		origin SigningKeyOrigin
	}
	var got []row
	for _, k := range keys {
		assert.Equal(t, k.Name, k.Policy.KeyName())
		got = append(got, row{k.Name, k.Origin})
	}
	want := []row{{"acme", SigningKeyOriginProject}, {"zeta", SigningKeyOriginProject}, {"acme", SigningKeyOriginUser}}
	if keyFilesSupported {
		want = append(want, row{"file", SigningKeyOriginUser})
	}
	// Excluding the built-in registries doesn't remove the built-in keys.
	want = append(want, row{"columnar", SigningKeyOriginBuiltin})
	assert.Equal(t, want, got)

	// The same name in two files is two keys.
	assert.False(t, keys[0].Policy.Equal(keys[2].Policy))
	if keyFilesSupported {
		// A key file is read only when the key is resolved.
		_, err := keys[3].Policy.ResolveKey()
		assert.Error(t, err)
	}

	keys, err = ConfiguredSigningKeys(nil, nil)
	require.NoError(t, err)
	require.Len(t, keys, 1)
	assert.Equal(t, "columnar", keys[0].Name)

	project.SigningKeys["columnar"] = SigningKeyDefinition{Type: SigningKeyTypeOpenPGP, PublicKey: &armored}
	_, err = ConfiguredSigningKeys(nil, project)
	assert.ErrorContains(t, err, "reserved for a built-in signing key")
	assert.ErrorContains(t, err, project.Path)
}
