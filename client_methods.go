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
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/columnar-tech/dbc/auth"
	"github.com/columnar-tech/dbc/config"
	"github.com/columnar-tech/dbc/internal/download"
	"github.com/columnar-tech/dbc/internal/registryindex"
	"github.com/columnar-tech/dbc/internal/registryurl"
	"github.com/go-faster/yaml"
)

func (c *Client) makeRequest(ctx context.Context, u string) (*http.Response, error) {
	uri, err := url.Parse(u)
	if err != nil {
		return nil, fmt.Errorf("failed to parse URL %s: %w", u, err)
	}

	// Replaced requests are anonymous: no credentials, no telemetry ids.
	eff, replaced, err := c.router.route(uri)
	if err != nil {
		return nil, err
	}
	if replaced {
		return anonymousGet(ctx, c.httpClient, c.router, eff, uri.Path)
	}

	c.setup()
	// A redirect must not reach an origin that a rule replaces either.
	hc := c.router.guardRedirects(c.httpClient, false)

	cred, err := c.getCredential(uri)
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("failed to read credentials: %w", err)
	}

	// Only the built-in registries receive the telemetry IDs. Requests to
	// other hosts keep their query exactly as given, which matters for a
	// presigned archive URL.
	target := uri
	if sendsTelemetryIDs(uri) {
		target = addTelemetryIDs(uri, c.mid, c.uid.String())
		hc = withoutForeignReferer(hc, uri)
	}

	buildReq := func(token string) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
		if err != nil {
			return nil, err
		}
		if uri.Path == "/index.yaml" {
			req.Header.Set("Accept", "application/yaml")
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		return req, nil
	}

	token := ""
	if cred != nil {
		if auth.IsColumnarPrivateRegistry(uri) {
			_ = auth.FetchColumnarLicense(ctx, cred)
		}
		token = cred.GetAuthToken(ctx)
	}

	req, err := buildReq(token)
	if err != nil {
		return nil, fmt.Errorf("failed to build request: %w", err)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode == http.StatusUnauthorized && cred != nil {
		resp.Body.Close()
		if err := cred.RefreshAndPersist(ctx); err != nil {
			return nil, fmt.Errorf("failed to refresh auth token: %w", err)
		}
		req, err = buildReq(cred.GetAuthToken(ctx))
		if err != nil {
			return nil, fmt.Errorf("failed to build retry request: %w", err)
		}
		resp, err = hc.Do(req)
		if err != nil {
			return nil, err
		}
	}

	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		err = ErrUnauthorized
		if auth.IsColumnarPrivateRegistry(uri) && cred != nil {
			err = ErrUnauthorizedColumnar
		}
		resp.Body.Close()
		return nil, fmt.Errorf("%s%s: %w", uri.Host, uri.Path, err)
	}

	return resp, nil
}

func (c *Client) getDriverListFromIndex(ctx context.Context, index *Registry) ([]Driver, error) {
	resp, err := c.makeRequest(ctx, index.BaseURL.JoinPath("/index.yaml").String())
	if err != nil {
		return nil, fmt.Errorf("failed to fetch drivers: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("failed to fetch drivers: %s", resp.Status)
	}

	defer resp.Body.Close()
	drivers := struct {
		Name    string   `yaml:"name"`
		Drivers []Driver `yaml:"drivers"`
	}{}

	if err = yaml.NewDecoder(resp.Body).Decode(&drivers); err != nil {
		return nil, fmt.Errorf("failed to parse driver registry index: %s", err)
	}

	// A name from the registry configuration takes precedence; the index
	// only names registries that the configuration leaves unnamed.
	if index.Name == "" {
		index.Name = drivers.Name
	}

	for i := range drivers.Drivers {
		drivers.Drivers[i].Registry = index
	}

	result := drivers.Drivers
	sort.Slice(result, func(i, j int) bool {
		return result[i].Path < result[j].Path
	})

	return result, nil
}

// FetchIndex fetches the complete indexes in configured registry order.
// A partial fetch returns a snapshot for SelectRegistry to check. A failure
// of every configured registry returns an error.
func (c *Client) FetchIndex(ctx context.Context) (Index, error) {
	registries := make([]Registry, len(c.registries))
	for i := range c.registries {
		registries[i] = copyRegistryMetadata(&c.registries[i].Registry)
	}
	index := c.fetchIndexes(ctx, registries)
	if registryindex.Succeeded(index) == 0 && registryindex.Failures(index) != nil {
		return nil, registryindex.Failures(index)
	}
	return index, nil
}

// FetchRegistryIndex fetches only the configured registry at endpoint. It
// fails when no configured registry or more than one has that endpoint, for
// example when WithRegistries lists it twice with different signing policies.
func (c *Client) FetchRegistryIndex(ctx context.Context, endpoint *url.URL) (Index, error) {
	var matches []Registry
	if endpoint != nil {
		for i := range c.registries {
			if registryURLKey(c.registries[i].Registry.BaseURL) == registryURLKey(endpoint) {
				matches = append(matches, copyRegistryMetadata(&c.registries[i].Registry))
			}
		}
	}
	switch len(matches) {
	case 0:
		return nil, errors.New("registry is not configured")
	case 1:
	default:
		return nil, fmt.Errorf("registry is ambiguous: it matches %d configured registries", len(matches))
	}
	index := c.fetchIndexes(ctx, matches)
	if err := registryindex.Failures(index); err != nil {
		return nil, err
	}
	return index, nil
}

func (c *Client) fetchIndexes(ctx context.Context, registries []Registry) Index {
	var allDrivers []Driver
	var errs []error
	succeeded := 0
	for i := range registries {
		registry := &registries[i]
		drivers, err := c.getDriverListFromIndex(ctx, registry)
		if err != nil {
			errs = append(errs, &RegistryIndexError{Registry: registry, Err: err})
			continue
		}
		succeeded++
		registry.Drivers = drivers
		allDrivers = append(allDrivers, drivers...)
	}
	return registryindex.New(allDrivers, succeeded, errors.Join(errs...))
}

// Search searches for drivers matching the given pattern across all registries.
func (c *Client) Search(ctx context.Context, pattern string) ([]Driver, error) {
	index := c.fetchIndexes(ctx, c.Registries())
	allDrivers, totalErr := registryindex.Entries(index), registryindex.Failures(index)
	if pattern == "" {
		return allDrivers, totalErr
	}

	lowerPattern := strings.ToLower(pattern)
	var filtered []Driver
	for _, d := range allDrivers {
		if strings.Contains(strings.ToLower(d.Path), lowerPattern) ||
			strings.Contains(strings.ToLower(d.Title), lowerPattern) {
			filtered = append(filtered, d)
		}
	}

	return filtered, totalErr
}

// downloadPackage saves the archive of pkg to a file in a private temporary
// directory, as saveArchive does, with the client's credentials.
func (c *Client) downloadPackage(ctx context.Context, pkg PkgInfo, limit int64) (*os.File, error) {
	get := func(u string) (*http.Response, error) { return c.makeRequest(ctx, u) }
	return saveArchive(pkg, get, limit, nil)
}

// Download fetches the tarball for pkg and returns its contents as an
// io.ReadCloser. The caller is responsible for closing the returned body.
// Auth credentials are resolved and injected automatically, including token
// refresh on 401. Unlike Install, which refuses to save an archive over its
// download limit, Download does not bound the stream; a caller that saves it
// should limit how much it reads.
//
// Errors name the package by host and path only. When the server answers
// with a status other than 200, the error gives the status code and its
// standard text, but not the reason phrase or the body of the response; 401
// and 403 are reported as authorization errors such as ErrUnauthorized. When
// the request fails, the details are redacted, or hidden altogether, where
// they may contain credentials; errors.As still finds the cause.
func (c *Client) Download(ctx context.Context, pkg PkgInfo) (io.ReadCloser, error) {
	if pkg.Path == nil {
		return nil, fmt.Errorf("cannot download package for %s: no url set", pkg.Driver.Title)
	}
	rsp, err := c.makeRequest(ctx, pkg.Path.String())
	if err != nil {
		err = fmt.Errorf("failed to download %s: %w", pkg.location(), err)
		return nil, registryurl.RedactError(err, pkg.requestSecrets(err))
	}
	if rsp.StatusCode != http.StatusOK {
		rsp.Body.Close()
		return nil, fmt.Errorf("failed to download %s: %s", pkg.location(), statusText(rsp.StatusCode))
	}
	return rsp.Body, nil
}

// InstallOption configures Client.Install.
type InstallOption func(*installOptions)

type installOptions struct{ skipPackageSignatureCheck bool }

// SkipPackageSignatureCheck makes Client.Install skip package signature
// verification, like the CLI's --skip-package-signature-check: an unsigned
// package, or one whose signature does not verify, is installed. Use it only
// for drivers from a trusted private registry.
func SkipPackageSignatureCheck() InstallOption {
	return func(o *installOptions) { o.skipPackageSignatureCheck = true }
}

// Install installs a driver with the given name to the specified
// configuration, verifying the driver library's signature with the key that
// the registry of the selected package uses (the Columnar key unless the
// registry's Signing says otherwise) unless SkipPackageSignatureCheck is
// given or the registry is Unsigned. When the registry publishes a SHA-256
// for the package, the downloaded archive must match it even with
// SkipPackageSignatureCheck. Verification runs on the staged package before
// it is published, so a driver that fails it leaves any existing install in
// place. An archive larger than 512 MiB is refused. Errors from downloading
// the archive are reported as by PkgInfo.DownloadPackage: their details may
// be redacted or hidden where they may contain credentials.
func (c *Client) Install(ctx context.Context, cfg config.Config, driverName string, opts ...InstallOption) (*config.Manifest, error) {
	var o installOptions
	for _, opt := range opts {
		opt(&o)
	}

	index, err := c.FetchIndex(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to search for driver %s: %w", driverName, err)
	}
	// Keep signer selection and package verification in the same operation.
	var signing SigningOperation
	platform := config.PlatformTuple()
	selected, err := SelectRegistry(&signing, index, Request{Name: driverName, Targets: []string{platform}})
	if err != nil {
		if !selected.Found() && errors.Is(err, ErrPackageMiss) {
			err = errors.Join(err, copyIndexFailures(registryindex.Failures(index)))
		}
		return nil, fmt.Errorf("failed to get package for driver %s: %w", driverName, err)
	}
	pkg, err := selected.Package(platform)
	if err != nil {
		return nil, fmt.Errorf("failed to get package for driver %s: %w", driverName, err)
	}

	installOpts := config.InstallPackageOptions{ExpectedArchiveSHA256: pkg.ArchiveSHA256, ExpectedVersion: pkg.Version}
	// The key is selected before the download, so a key that cannot be
	// loaded fails without fetching the package. When the check is skipped,
	// the key only names the expected signer in the install receipt.
	key, keyErr := signing.registryKey(pkg.Driver.Registry)
	if !o.skipPackageSignatureCheck {
		if keyErr != nil {
			return nil, fmt.Errorf("driver %s: could not load the signing key of its registry: %w", driverName, keyErr)
		}
		if key != nil {
			installOpts.SignatureVerifier = key.VerifyPackage
		}
	}
	installOpts.InstallationRequest = registryInstallationRequest(pkg.Driver.Registry, key, keyErr)

	f, err := c.downloadPackage(ctx, pkg, download.MaxArchiveBytes)
	if err != nil {
		return nil, fmt.Errorf("failed to download driver %s: %w", driverName, err)
	}
	defer os.RemoveAll(filepath.Dir(f.Name()))

	manifest, err := config.InstallPackage(ctx, cfg, driverName, f, installOpts)
	if err != nil {
		return nil, fmt.Errorf("failed to install driver %s: %w", driverName, err)
	}

	return &manifest, nil
}

// Uninstall removes a driver's runtime registration from the specified
// configuration. For external registrations, the shared library remains in
// place because dbc does not own it.
func (c *Client) Uninstall(cfg config.Config, driverName string) error {
	di, err := config.GetDriver(cfg, driverName)
	if err != nil {
		return fmt.Errorf("failed to find driver %q: %w", driverName, err)
	}

	if err := config.UninstallDriver(cfg, di); err != nil {
		return fmt.Errorf("failed to uninstall driver %q: %w", driverName, err)
	}

	return nil
}

// OpenAnonymous opens u with a GET request that carries no registry
// credentials and no telemetry identifiers, for a file that a driver source
// other than a registry names, such as an HTTP URL template source in
// dbc.toml. u must be an absolute http or https URL without user
// information, query or fragment. The client's URL replacements apply as for
// a registry, but a URL replacement or redirect never turns an HTTPS request
// into an HTTP one, and a redirect never reaches an origin that a rule
// replaces. In Wasm, the browser's fetch follows redirects internally, so
// these redirect checks cannot be applied there. A status other than 200 OK
// is an error. Errors name u, never a URL that a replacement or redirect led
// to, and unwrap to the cause. The caller closes the returned body. The
// returned length is the length that the response declares, such as its
// Content-Length, or -1 when it is unknown; the body may still be longer or
// shorter.
func (c *Client) OpenAnonymous(ctx context.Context, u *url.URL) (io.ReadCloser, int64, error) {
	if u == nil || (!strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https")) ||
		u.Host == "" || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, -1, errors.New("open: an absolute http or https URL without user information, query or fragment is required")
	}
	where := u.Host + u.EscapedPath()
	eff, replaced, err := c.router.route(u)
	if err != nil {
		return nil, -1, &openError{where: where, err: err}
	}
	if !replaced {
		eff = u
	}
	if strings.EqualFold(u.Scheme, "https") && !strings.EqualFold(eff.Scheme, "https") {
		// newURLRouter rejects such rules; keep the guarantee here as well.
		return nil, -1, &openError{where: where, err: errors.New("refusing to replace an https URL by an http one")}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, eff.String(), nil)
	if err != nil {
		return nil, -1, &openError{where: where, err: err}
	}
	resp, err := c.router.guardRedirects(noDowngrade(c.httpClient), replaced).Do(req)
	if err != nil {
		return nil, -1, &openError{where: where, err: err}
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, -1, &openError{where: where, status: resp.StatusCode}
	}
	return resp.Body, resp.ContentLength, nil
}

// openError is a failure of OpenAnonymous. Its text names the requested
// location only: the *url.Error of net/http names the URL it last tried,
// which a redirect may have chosen, with a query that may hold a token.
type openError struct {
	where  string
	status int
	err    error
}

func (e *openError) Error() string {
	if e.err == nil {
		return fmt.Sprintf("request to %s: %d %s", e.where, e.status, http.StatusText(e.status))
	}
	cause := e.err
	if urlErr, ok := errors.AsType[*url.Error](cause); ok {
		cause = urlErr.Err
	}
	return fmt.Sprintf("request to %s: %v", e.where, cause)
}

func (e *openError) Unwrap() error { return e.err }

// noDowngrade returns a copy of hc that also refuses HTTPS to HTTP redirects,
// whatever the redirect policy of hc, which may come from WithHTTPClient. The
// scheme of the previous request is read before that policy runs, since the
// policy may change the request it is given and the requests before it.
func noDowngrade(hc *http.Client) *http.Client {
	guarded := *hc
	guarded.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		secure := strings.EqualFold(via[len(via)-1].URL.Scheme, "https")
		downgraded := func() bool { return secure && !strings.EqualFold(req.URL.Scheme, "https") }
		if downgraded() {
			return errors.New("refusing HTTPS to HTTP redirect")
		}
		if hc.CheckRedirect == nil {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			return nil
		}
		if err := hc.CheckRedirect(req, via); err != nil {
			// Includes http.ErrUseLastResponse, which must reach net/http
			// unwrapped.
			return err
		}
		if downgraded() {
			return errors.New("refusing HTTPS to HTTP redirect")
		}
		return nil
	}
	return &guarded
}

// registryInstallationRequest returns the request that Install records for a
// driver selected from registry, whose signing key resolved to key or failed
// with keyErr. It is nil when the registry is not known. An expected signer
// that could not be resolved is left out.
func registryInstallationRequest(registry *Registry, key *SigningKey, keyErr error) *config.InstallationRequest {
	if registry == nil {
		return nil
	}
	source, err := config.NewRegistryInstallationSource(registry.BaseURL)
	if err != nil {
		return nil
	}
	request := &config.InstallationRequest{ManagedBy: config.ManagedByInstall, Source: source}
	switch {
	case keyErr != nil:
	case key == nil:
		request.Signer = &config.InstallationSigner{Type: config.InstallationSignerNone}
	default:
		request.Signer = &config.InstallationSigner{Type: config.InstallationSignerOpenPGP, Fingerprint: key.Fingerprint()}
	}
	return request
}
