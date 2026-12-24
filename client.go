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
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/columnar-tech/dbc/auth"
	"github.com/columnar-tech/dbc/internal"
	"github.com/columnar-tech/dbc/internal/registryurl"
	"github.com/google/uuid"
)

type clientConfig struct {
	httpClient *http.Client
	// registries holds the explicit registry list passed by WithRegistries.
	registries         []Registry
	userAgent          string
	userAgentSuffix    string
	baseURL            string
	credentialResolver func(*url.URL) (*auth.Credential, error)
	globalConfig       *GlobalConfig
	project            *ProjectConfig
	// explicitRegistries tracks whether the caller passed WithRegistries.
	// When true, registry-config options (global/project) are ignored so
	// the caller's explicit registry set is used as-is.
	explicitRegistries bool
	// urlReplacements holds the rules passed to WithURLReplacements, which
	// take precedence over the global config's.
	urlReplacements         []URLReplacement
	explicitURLReplacements bool
}

type Option func(*clientConfig)

// Client is a dbc client for searching registries and managing ADBC drivers.
type Client struct {
	httpClient         *http.Client
	registries         []ConfiguredRegistry
	userAgent          string
	mid                string
	uid                uuid.UUID
	setupOnce          sync.Once
	credentialResolver func(*url.URL) (*auth.Credential, error)
	router             *urlRouter
	// hasProject is set when WithProjectConfig gave a project configuration.
	hasProject bool
	// projectSigning holds the policies of the [signing_keys] definitions of
	// the project configuration, by name.
	projectSigning map[string]SigningPolicy
}

type redirectOrigin struct {
	scheme   string
	hostname string
	port     string
}

func originOf(u *url.URL) redirectOrigin {
	scheme := strings.ToLower(u.Scheme)
	port := u.Port()
	if port == "" {
		switch scheme {
		case "http":
			port = "80"
		case "https":
			port = "443"
		}
	}
	return redirectOrigin{
		scheme:   scheme,
		hostname: strings.ToLower(u.Hostname()),
		port:     port,
	}
}

// checkRedirect keeps Go's limit of 10 redirects. Sensitive headers must stay
// within both the initial and previous origins: net/http copies initial headers
// on every hop, including an explicit Referer, or generates Referer from the
// previous URL, potentially including credentials in its query string.
func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	initial := via[0].URL
	previous := via[len(via)-1].URL
	if strings.EqualFold(previous.Scheme, "https") && strings.EqualFold(req.URL.Scheme, "http") {
		return errors.New("refusing HTTPS to HTTP redirect")
	}
	if originOf(req.URL) != originOf(initial) || originOf(req.URL) != originOf(previous) {
		req.Header.Del("Authorization")
		req.Header.Del("Referer")
	}
	return nil
}

// NewClient creates a new driver registry client with the given options.
func NewClient(opts ...Option) (*Client, error) {
	cfg := &clientConfig{
		userAgent: fmt.Sprintf("dbc-cli/%s (%s; %s)", Version, runtime.GOOS, runtime.GOARCH),
	}

	if ci := os.Getenv("CI"); ci != "" {
		if val, _ := strconv.ParseBool(ci); val {
			cfg.userAgent += " CI"
		}
	}

	for _, opt := range opts {
		opt(cfg)
	}

	if cfg.userAgentSuffix != "" {
		cfg.userAgent += " " + cfg.userAgentSuffix
	}

	replacements := cfg.urlReplacements
	if !cfg.explicitURLReplacements && cfg.globalConfig != nil {
		replacements = cfg.globalConfig.Network.URLReplacements
	}
	router, err := newURLRouter(replacements)
	if err != nil {
		return nil, err
	}

	httpClient := cfg.httpClient
	if httpClient == nil {
		httpClient = &http.Client{
			Transport: &uaRoundTripper{
				RoundTripper: http.DefaultTransport,
				userAgent:    cfg.userAgent,
			},
			CheckRedirect: checkRedirect,
		}
	}

	// The project's signing key definitions also serve sources other than
	// registries, so they are parsed even when the registries are replaced;
	// its registry entries are only merged when no override is given. Its
	// registries use the same policies as ProjectSigningPolicy returns.
	var projectSigning map[string]SigningPolicy
	if cfg.project != nil {
		projectSigning, err = signingPoliciesFromDefinitions(cfg.project.SigningKeys, cfg.project.Path, true)
		if err != nil {
			return nil, err
		}
	}

	var registries []ConfiguredRegistry
	if cfg.baseURL != "" {
		baseURL, err := registryurl.Parse(cfg.baseURL)
		if err != nil {
			return nil, errors.New("invalid registry base URL: expected an absolute HTTP or HTTPS URL with a host")
		}
		registries = []ConfiguredRegistry{{Registry: Registry{BaseURL: baseURL}, Origin: RegistryOriginExplicit}}
	} else if cfg.explicitRegistries {
		// Explicit registries take precedence over global and project entries.
		for _, r := range cfg.registries {
			registries = append(registries, ConfiguredRegistry{Registry: r, Origin: RegistryOriginExplicit})
		}
	} else {
		// A project can exclude the built-in registries but cannot bring
		// back ones that the global config excludes.
		var projectRegs []Registry
		var excludeBuiltin bool
		if cfg.project != nil {
			projectRegs, err = registriesFromEntries(cfg.project.Registries, projectSigning)
			if err != nil {
				return nil, err
			}
			excludeBuiltin = cfg.project.ExcludeBuiltinRegistries
		}
		var globalRegs []Registry
		var globalExclude bool
		if cfg.globalConfig != nil {
			globalRegs, err = parseRegistryConfig(cfg.globalConfig.Registries, cfg.globalConfig.SigningKeys, cfg.globalConfig.Path, false)
			if err != nil {
				return nil, err
			}
			globalExclude = cfg.globalConfig.ExcludeBuiltinRegistries
		}
		var defaults []Registry
		if !globalExclude {
			signing, err := defaultSigningKey.policy()
			if err != nil {
				return nil, err
			}
			for _, base := range builtinRegistryURLs() {
				defaults = append(defaults, Registry{BaseURL: base, Signing: signing})
			}
		}
		if err := checkProjectRedeclarations(projectRegs, globalRegs, globalExclude, defaults); err != nil {
			return nil, err
		}
		// The merge may leave no registries: a project can take every driver
		// from another source, such as an HTTP source.
		registries = mergeRegistries(projectRegs, globalRegs, excludeBuiltin || globalExclude, defaults)
	}

	for i := range registries {
		r := &registries[i].Registry
		policy, err := r.Signing.effectivePolicy()
		if err != nil {
			return nil, fmt.Errorf("registry %s: %w", registryurl.ForMessage(r.BaseURL), err)
		}
		if err := policy.validate(); err != nil {
			return nil, fmt.Errorf("registry %s: %w", registryurl.ForMessage(r.BaseURL), err)
		}
		r.Signing = policy
	}

	credResolver := cfg.credentialResolver
	if credResolver == nil {
		credResolver = auth.GetCredentials
	}

	return &Client{
		httpClient:         httpClient,
		registries:         registries,
		userAgent:          cfg.userAgent,
		credentialResolver: credResolver,
		router:             router,
		hasProject:         cfg.project != nil,
		projectSigning:     projectSigning,
	}, nil
}

func (c *Client) setup() {
	c.setupOnce.Do(func() {
		c.mid, _ = telemetryMachineID()

		userdir, err := internal.GetUserConfigPath()
		if err != nil {
			c.uid = uuid.New()
			return
		}

		fp := filepath.Join(userdir, "uid.uuid")
		data, err := os.ReadFile(fp)
		if err == nil {
			if err = c.uid.UnmarshalBinary(data); err == nil {
				return
			}
		}

		c.uid = uuid.New()
		if err = os.MkdirAll(filepath.Dir(fp), 0o700); err == nil {
			if data, err = c.uid.MarshalBinary(); err == nil {
				os.WriteFile(fp, data, 0o600)
			}
		}
	})
}

func (c *Client) HTTPClient() *http.Client { return c.httpClient }

// Registries returns the effective driver registries, including their
// effective signing policies.
func (c *Client) Registries() []Registry {
	if c.registries == nil {
		return nil
	}
	registries := make([]Registry, len(c.registries))
	for i, entry := range c.registries {
		registries[i] = entry.Registry
	}
	return registries
}

// ConfiguredRegistries returns the effective registries and their origins in
// resolution order without fetching indexes. Signing policies include any
// defaults applied by NewClient. The returned slice, URL values,
// and Drivers slices are copies. Nested data within caller-supplied Driver
// values, such as their Registry pointers, remains shared.
func (c *Client) ConfiguredRegistries() []ConfiguredRegistry {
	registries := slices.Clone(c.registries)
	for i := range registries {
		r := &registries[i].Registry
		drivers := r.Drivers
		*r = copyRegistryMetadata(r)
		r.Drivers = slices.Clone(drivers)
	}
	return registries
}

// ProjectSigningPolicy looks up a named key in the project configuration
// (see WithProjectConfig) or among built-in keys. It requires a project
// configuration and works even when WithBaseURL or WithRegistries replaces
// the project's registries. It does not read key files.
// The project's registries that name the same definition share the policy,
// so within one SigningOperation the first key read from that definition
// serves both.
func (c *Client) ProjectSigningPolicy(name string) (SigningPolicy, error) {
	if !c.hasProject {
		return SigningPolicy{}, fmt.Errorf("signing_key %q cannot be looked up without a project configuration", name)
	}
	policy, ok, err := lookupSigningPolicy(name, c.projectSigning)
	if !ok {
		return SigningPolicy{}, fmt.Errorf("signing_key %q is not defined in [signing_keys] of the project or among built-in keys", name)
	}
	return policy, err
}

// UserAgent returns the user agent string used by this client.
func (c *Client) UserAgent() string { return c.userAgent }

// WithHTTPClient sets the HTTP client to use for requests. For registry
// requests in native Go builds, dbc refuses HTTPS-to-HTTP redirects. When a
// redirect crosses origins, dbc removes the Referer header and any
// Authorization value carried over from the original request. A custom
// redirect policy can supply different credentials for the destination.
func WithHTTPClient(hc *http.Client) Option {
	return func(cfg *clientConfig) { cfg.httpClient = hc }
}

// WithCredentialResolver sets the resolver used to look up credentials for a
// registry URL, overriding the default on-disk resolver. Useful where there is
// no credential file (e.g. WASM hosts injecting a token).
func WithCredentialResolver(resolver func(*url.URL) (*auth.Credential, error)) Option {
	return func(cfg *clientConfig) { cfg.credentialResolver = resolver }
}

// WithRegistries sets the driver registries to use. When passed, this takes
// precedence over the registries of any WithGlobalConfig / WithProjectConfig
// options. NewClient fills in default signing policies in its copy of the list.
// Set Registry.Signing to verify a registry's packages with a key other than
// the Columnar key; NewClient rejects an invalid policy such as
// SignWith(nil).
func WithRegistries(r []Registry) Option {
	return func(cfg *clientConfig) {
		cfg.registries = append([]Registry(nil), r...)
		cfg.explicitRegistries = true
	}
}

// WithBaseURL replaces the registry list with a single registry.
// An empty URL leaves the list unchanged.
//
// Deprecated: Use WithRegistries with a single Registry instead.
func WithBaseURL(u string) Option {
	return func(cfg *clientConfig) { cfg.baseURL = u }
}

// WithUserAgent sets the user agent string for requests. This only takes
// effect when no custom HTTP client is provided via WithHTTPClient; if a
// custom client is supplied its transport is used as-is.
func WithUserAgent(ua string) Option {
	return func(cfg *clientConfig) { cfg.userAgent = ua }
}

// WithUserAgentSuffix appends suffix, separated by a space, to the user agent
// string (the default or one set via WithUserAgent). Like WithUserAgent, it
// has no effect on a custom HTTP client supplied via WithHTTPClient.
func WithUserAgentSuffix(suffix string) Option {
	return func(cfg *clientConfig) { cfg.userAgentSuffix = suffix }
}
