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

package dbc_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/columnar-tech/dbc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewClientDefaults(t *testing.T) {
	c, err := dbc.NewClient()
	require.NoError(t, err)
	assert.NotNil(t, c)
	assert.NotNil(t, c.HTTPClient())
	assert.Len(t, c.Registries(), 2)
}

func TestNewClientWithHTTPClient(t *testing.T) {
	custom := &http.Client{}
	c, err := dbc.NewClient(dbc.WithHTTPClient(custom))
	require.NoError(t, err)
	assert.Same(t, custom, c.HTTPClient())
}

func TestNewClientWithRegistries(t *testing.T) {
	u, err := url.Parse("https://example.com")
	require.NoError(t, err)
	regs := []dbc.Registry{{BaseURL: u}}
	c, err := dbc.NewClient(dbc.WithRegistries(regs))
	require.NoError(t, err)
	policy, err := (*dbc.GlobalConfig)(nil).SigningPolicy("columnar")
	require.NoError(t, err)
	assert.Equal(t, []dbc.Registry{{BaseURL: u, Signing: policy}}, c.Registries())
	assert.Zero(t, regs[0].Signing)
}

func TestNewClientWithBaseURL(t *testing.T) {
	c, err := dbc.NewClient(dbc.WithBaseURL("https://custom.example.com"))
	require.NoError(t, err)
	regs := c.Registries()
	require.Len(t, regs, 1)
	assert.Equal(t, "https://custom.example.com", regs[0].BaseURL.String())
}

func TestNewClientWithInvalidBaseURL(t *testing.T) {
	for _, raw := range []string{
		"https://user:private-password@example.test/%zz?token=private-token",
		"/relative?token=private-token",
		"ftp://user:private-password@example.test/?token=private-token",
		"https:///no-host?token=private-token",
	} {
		_, err := dbc.NewClient(dbc.WithBaseURL(raw))
		require.ErrorContains(t, err, "invalid registry base URL")
		assert.NotContains(t, err.Error(), "private-password")
		assert.NotContains(t, err.Error(), "private-token")
	}
}

func TestNewClientWithUserAgent(t *testing.T) {
	c, err := dbc.NewClient(dbc.WithUserAgent("custom-agent/1.0"))
	require.NoError(t, err)
	assert.Equal(t, "custom-agent/1.0", c.UserAgent())
}

func TestNewClientUserAgentCI(t *testing.T) {
	tests := []struct {
		name   string
		ci     string
		wantCI bool
	}{
		{"unset", "", false},
		{"true", "true", true},
		{"one", "1", true},
		{"false", "false", false},
		{"zero", "0", false},
		{"unparsable", "yes", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("CI", tt.ci)
			c, err := dbc.NewClient()
			require.NoError(t, err)
			if tt.wantCI {
				assert.True(t, strings.HasSuffix(c.UserAgent(), " CI"), c.UserAgent())
			} else {
				assert.NotContains(t, c.UserAgent(), "CI")
			}
		})
	}
}

func TestNewClientWithUserAgentSuffix(t *testing.T) {
	base, err := dbc.NewClient()
	require.NoError(t, err)

	c, err := dbc.NewClient(dbc.WithUserAgentSuffix("my-tool/2.0"))
	require.NoError(t, err)
	assert.Equal(t, base.UserAgent()+" my-tool/2.0", c.UserAgent())

	c, err = dbc.NewClient(dbc.WithUserAgentSuffix(""))
	require.NoError(t, err)
	assert.Equal(t, base.UserAgent(), c.UserAgent(), "empty suffix must not add a trailing space")
}

// The suffix is applied after all options, so it composes with WithUserAgent
// regardless of option order.
func TestNewClientUserAgentSuffixAppliesToCustomUserAgent(t *testing.T) {
	for _, opts := range [][]dbc.Option{
		{dbc.WithUserAgent("custom-agent/1.0"), dbc.WithUserAgentSuffix("my-tool/2.0")},
		{dbc.WithUserAgentSuffix("my-tool/2.0"), dbc.WithUserAgent("custom-agent/1.0")},
	} {
		c, err := dbc.NewClient(opts...)
		require.NoError(t, err)
		assert.Equal(t, "custom-agent/1.0 my-tool/2.0", c.UserAgent())
	}
}

func TestClientConfiguredRegistries(t *testing.T) {
	defaults, err := dbc.NewClient()
	require.NoError(t, err)
	require.Len(t, defaults.Registries(), 2)
	first, second := defaults.Registries()[0], defaults.Registries()[1]

	type entry struct {
		url    string
		name   string
		origin dbc.RegistryOrigin
	}
	builtin := func(r dbc.Registry) entry { return entry{r.BaseURL.String(), r.Name, dbc.RegistryOriginBuiltin} }
	for _, tc := range []struct {
		name string
		opts []dbc.Option
		want []entry
	}{
		{name: "defaults", want: []entry{builtin(first), builtin(second)}},
		{name: "resolution order and user override", opts: []dbc.Option{
			dbc.WithProjectConfig(&dbc.ProjectConfig{Registries: []dbc.RegistryEntry{
				{URL: "https://project.example", Name: "Project"},
			}}),
			dbc.WithGlobalConfig(&dbc.GlobalConfig{Registries: []dbc.RegistryEntry{
				{URL: first.BaseURL.String(), Name: "User"},
			}}),
		}, want: []entry{
			{"https://project.example", "Project", dbc.RegistryOriginProject},
			{first.BaseURL.String(), "User", dbc.RegistryOriginUser},
			builtin(second),
		}},
		{name: "excluded with matching configured URL", opts: []dbc.Option{dbc.WithGlobalConfig(&dbc.GlobalConfig{
			Registries: []dbc.RegistryEntry{{URL: first.BaseURL.String()}}, ExcludeBuiltinRegistries: true,
		})}, want: []entry{{first.BaseURL.String(), "", dbc.RegistryOriginUser}}},
		{name: "excluded by project", opts: []dbc.Option{dbc.WithProjectConfig(&dbc.ProjectConfig{
			ExcludeBuiltinRegistries: true,
		})}},
		{name: "matching base URL override", opts: []dbc.Option{dbc.WithBaseURL(first.BaseURL.String())},
			want: []entry{{first.BaseURL.String(), "", dbc.RegistryOriginExplicit}}},
		{name: "explicit registry", opts: []dbc.Option{dbc.WithRegistries([]dbc.Registry{first})},
			want: []entry{{first.BaseURL.String(), first.Name, dbc.RegistryOriginExplicit}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, err := dbc.NewClient(tc.opts...)
			require.NoError(t, err)
			configured := client.ConfiguredRegistries()
			plain := client.Registries()
			require.Len(t, plain, len(configured))
			var got []entry
			for i, r := range configured {
				assert.Equal(t, plain[i], r.Registry)
				got = append(got, entry{r.Registry.BaseURL.String(), r.Registry.Name, r.Origin})
			}
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestClientConfiguredRegistriesReturnsCopies(t *testing.T) {
	client, err := dbc.NewClient(dbc.WithRegistries([]dbc.Registry{{
		Name: "Explicit", BaseURL: &url.URL{Scheme: "https", Host: "example.com"},
		Drivers: []dbc.Driver{{Path: "original"}},
	}}))
	require.NoError(t, err)
	snapshot := client.ConfiguredRegistries()
	snapshot[0].Origin = dbc.RegistryOriginBuiltin
	snapshot[0].Registry.Name = "Changed"
	snapshot[0].Registry.BaseURL.Host = "changed.example.com"
	snapshot[0].Registry.Drivers[0].Path = "changed"
	got := client.ConfiguredRegistries()[0]
	assert.Equal(t, dbc.RegistryOriginExplicit, got.Origin)
	assert.Equal(t, "Explicit", got.Registry.Name)
	assert.Equal(t, "example.com", got.Registry.BaseURL.Host)
	assert.Equal(t, "original", got.Registry.Drivers[0].Path)
}
