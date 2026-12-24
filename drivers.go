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
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/Masterminds/semver/v3"
	"github.com/columnar-tech/dbc/auth"
	"github.com/columnar-tech/dbc/internal"
	"github.com/columnar-tech/dbc/internal/download"
	"github.com/columnar-tech/dbc/internal/registryurl"
	"github.com/columnar-tech/dbc/internal/resolution"
	"github.com/go-faster/yaml"
	"github.com/google/uuid"
)

var (
	ErrUnauthorized         = errors.New("not authorized")
	ErrUnauthorizedColumnar = errors.New("not authorized to access")
)

type Registry struct {
	Name    string
	Drivers []Driver
	BaseURL *url.URL
	// Signing says which key the registry's driver packages are verified
	// with. The zero value is the built-in Columnar key.
	Signing SigningPolicy
}

func mustParseURL(u string) *url.URL {
	uri, err := url.Parse(u)
	if err != nil {
		panic(fmt.Sprintf("failed to parse URL %s: %v", u, err))
	}
	return uri
}

var (
	Version = "unknown"
	mid     string
	uid     uuid.UUID

	// DefaultClient is the HTTP client used for all requests. For registry
	// requests in native Go builds, dbc refuses HTTPS-to-HTTP redirects. When
	// a redirect crosses origins, dbc removes the Referer header and any
	// Authorization value carried over from the original request. A custom
	// redirect policy can supply different credentials for the destination.
	//
	// Deprecated: Use NewClient with WithHTTPClient instead.
	// DefaultClient must be set during program initialization,
	// before any concurrent calls to GetDriverList or makereq.
	DefaultClient = http.DefaultClient

	setupOnce      sync.Once
	internalClient *http.Client
)

type uaRoundTripper struct {
	http.RoundTripper
	userAgent string
}

// custom RoundTripper that sets the User-Agent header on any requests
func (u *uaRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("User-Agent", u.userAgent)
	return u.RoundTripper.RoundTrip(req)
}

func init() {
	info, ok := debug.ReadBuildInfo()
	if ok && Version == "unknown" {
		Version = info.Main.Version
	}
}

func ensureSetup() {
	setupOnce.Do(func() {
		userAgent := fmt.Sprintf("dbc-cli/%s (%s; %s)",
			Version, runtime.GOOS, runtime.GOARCH)

		if ci := os.Getenv("CI"); ci != "" {
			if val, _ := strconv.ParseBool(ci); val {
				userAgent += " CI"
			}
		}

		internalClient = &http.Client{
			Transport: &uaRoundTripper{
				RoundTripper: http.DefaultTransport,
				userAgent:    userAgent,
			},
			CheckRedirect: checkRedirect,
		}

		mid, _ = telemetryMachineID()

		userdir, err := internal.GetUserConfigPath()
		if err != nil {
			uid = uuid.New()
			return
		}

		fp := filepath.Join(userdir, "uid.uuid")
		data, err := os.ReadFile(fp)
		if err == nil {
			if err = uid.UnmarshalBinary(data); err == nil {
				return
			}
		}

		uid = uuid.New()
		if err = os.MkdirAll(filepath.Dir(fp), 0o700); err == nil {
			if data, err = uid.MarshalBinary(); err == nil {
				os.WriteFile(fp, data, 0o600)
			}
		}
	})
}

func getHTTPClient() *http.Client {
	ensureSetup()
	if DefaultClient != http.DefaultClient {
		return DefaultClient
	}
	return internalClient
}

func makereq(u string) (resp *http.Response, err error) {
	uri, err := url.Parse(u)
	if err != nil {
		return nil, fmt.Errorf("failed to parse URL %s: %w", u, err)
	}

	// Replaced requests are anonymous: no credentials, no telemetry ids.
	router := defaultRouter.Load()
	eff, replaced, err := router.route(uri)
	if err != nil {
		return nil, err
	}
	if replaced {
		return anonymousGet(context.Background(), getHTTPClient(), router, eff, uri.Path)
	}

	ensureSetup()
	hc := registryClient(getHTTPClient(), router, uri, mid, uid.String())

	cred, err := auth.GetCredentials(uri)
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("failed to read credentials: %w", err)
	}

	buildLegacyReq := func(token string) (*http.Request, error) {
		r, err := http.NewRequestWithContext(context.Background(), http.MethodGet, uri.String(), nil)
		if err != nil {
			return nil, err
		}
		if uri.Path == "/index.yaml" {
			r.Header.Set("Accept", "application/yaml")
		}
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		return r, nil
	}

	token := ""
	if cred != nil {
		if auth.IsColumnarPrivateRegistry(uri) {
			// if we're accessing the private registry then attempt to
			// fetch the trial license. This will be a no-op if they have
			// a license saved already, and if they haven't started their
			// trial or it is expired, then this will silently fail.
			_ = auth.FetchColumnarLicense(context.Background(), cred)
		}
		token = cred.GetAuthToken(context.Background())
	}

	req, err := buildLegacyReq(token)
	if err != nil {
		return nil, fmt.Errorf("failed to build request: %w", err)
	}
	resp, err = hc.Do(req)
	if err != nil {
		return
	}

	if resp.StatusCode == http.StatusUnauthorized && cred != nil {
		resp.Body.Close()
		if err := cred.RefreshAndPersist(context.Background()); err != nil {
			return nil, fmt.Errorf("failed to refresh auth token: %w", err)
		}
		retryReq, retryErr := buildLegacyReq(cred.GetAuthToken(context.Background()))
		if retryErr != nil {
			return nil, fmt.Errorf("failed to build retry request: %w", retryErr)
		}
		resp, err = hc.Do(retryReq)
		if err != nil {
			return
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

	return resp, err
}

//go:embed columnar.pubkey
var armoredPubKey string

type ProgressFunc func(written, total int64)

type progressWriter struct {
	w       io.Writer
	total   int64
	written int64
	fn      ProgressFunc
}

func (pw *progressWriter) Write(p []byte) (n int, err error) {
	n, err = pw.w.Write(p)
	pw.written += int64(n)
	if pw.fn != nil {
		pw.fn(pw.written, pw.total)
	}
	return
}

type PkgInfo struct {
	Driver        Driver
	Version       *semver.Version
	PlatformTuple string

	Path *url.URL

	// ArchiveSHA256 is the lowercase hex SHA-256 (64 characters, without the
	// "sha256:" prefix) of the package archive as published by the registry.
	// It is empty when the registry did not publish a hash for this package.
	ArchiveSHA256 string

	// Yanked and YankReason report the registry's yank status and reason for
	// this version. For packages built without reading an index, such as from
	// a lock file or an installed manifest, the zero value means the status
	// is unknown.
	Yanked     bool
	YankReason string
}

// DownloadPackage saves the package archive to a file in a private temporary
// directory. An archive larger than 512 MiB is refused. Every error starts
// with "failed to download driver". A status other than 200 is reported by
// its code and standard text. The details of a failed request are redacted,
// or hidden altogether, where they may contain credentials; errors.As still
// finds the cause.
//
// Deprecated: Use Client.Download instead.
func (p PkgInfo) DownloadPackage(prog ProgressFunc) (*os.File, error) {
	return p.downloadPackage(prog, download.MaxArchiveBytes)
}

// downloadPackage is DownloadPackage with the archive size limit as an
// argument, so tests can use a small one.
func (p PkgInfo) downloadPackage(prog ProgressFunc, limit int64) (*os.File, error) {
	f, err := saveArchive(p, makereq, limit, prog)
	if err != nil {
		return nil, fmt.Errorf("failed to download driver: %w", err)
	}
	return f, nil
}

// location names the package URL in errors: its host and escaped path,
// without the userinfo and query, which may hold a registry token.
func (p PkgInfo) location() string {
	return p.Path.Host + p.Path.EscapedPath()
}

// urlSecrets lists the values in the package and registry URLs, and in any
// further URLs given, that errors must not show; see registryurl.Secrets.
func (p PkgInfo) urlSecrets(more ...*url.URL) []string {
	urls := append([]*url.URL{p.Path}, more...)
	if p.Driver.Registry != nil {
		urls = append(urls, p.Driver.Registry.BaseURL)
	}
	return registryurl.Secrets(urls)
}

// requestSecrets lists what the text of err, a failed request for p, must
// not show: the secrets of the package and registry URLs, and any mid and
// uid in the URL that err quotes. The URL of the request does not have the
// telemetry IDs, but a registry can copy them into a redirect. When that
// redirect is refused, net/http quotes its Location, and registryurl.Redact
// does not strip a relative one. Other query values of that URL, such as
// those of a redirect target, are left to the URL stripping of
// registryurl.Redact: a short one would hide the whole error.
func (p PkgInfo) requestSecrets(err error) []string {
	urlErr, ok := errors.AsType[*url.Error](err)
	if !ok {
		return p.urlSecrets()
	}
	u, perr := url.Parse(urlErr.URL)
	if perr != nil {
		return p.urlSecrets()
	}
	q, ids := u.Query(), url.Values{}
	for _, key := range []string{"mid", "uid"} {
		if v, ok := q[key]; ok {
			ids[key] = v
		}
	}
	return p.urlSecrets(&url.URL{RawQuery: ids.Encode()})
}

// statusText describes an HTTP status by its code and standard text. It
// leaves out the reason phrase that the server sent, which may echo the
// request.
func statusText(code int) string {
	if text := http.StatusText(code); text != "" {
		return fmt.Sprintf("%d %s", code, text)
	}
	return strconv.Itoa(code)
}

// saveArchive requests the archive of p with get and saves it to a file in a
// private temporary directory, which the caller removes. It fails without
// keeping a file when the archive is larger than limit bytes. Its errors do
// not say that the download failed: the exported caller adds that once.
func saveArchive(p PkgInfo, get func(string) (*http.Response, error), limit int64, prog ProgressFunc) (*os.File, error) {
	if p.Path == nil {
		return nil, fmt.Errorf("cannot download package for %s: no url set", p.Driver.Title)
	}

	rsp, err := get(p.Path.String())
	if err != nil {
		// The error quotes the URL that was requested and any redirect
		// target, and a token in the registry or package URL can show up
		// elsewhere in its text.
		return nil, registryurl.RedactError(err, p.requestSecrets(err))
	}
	defer rsp.Body.Close()

	if rsp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", p.location(), statusText(rsp.StatusCode))
	}
	if err := download.CheckLength(rsp.ContentLength, limit); err != nil {
		return nil, err
	}

	// Name the file after the escaped URL path only: a query (for example a
	// registry token) must not end up in the file name, and decoding could
	// turn %5C into a Windows path separator.
	fname := path.Base(p.Path.EscapedPath())
	tmpdir, err := os.MkdirTemp(os.TempDir(), "adbc-drivers-*")
	if err != nil {
		return nil, fmt.Errorf("failed to create temp dir: %w", err)
	}

	output, err := os.Create(filepath.Join(tmpdir, fname))
	if err != nil {
		os.RemoveAll(tmpdir)
		return nil, fmt.Errorf("failed to create temp file to download to: %w", err)
	}

	pw := &progressWriter{w: output, total: rsp.ContentLength, fn: prog}
	if _, err := download.CopyLimited(pw, rsp.Body, limit); err != nil {
		output.Close()
		os.RemoveAll(tmpdir)
		if errors.Is(err, download.ErrArchiveTooLarge) {
			return nil, err
		}
		return nil, fmt.Errorf("failed to copy package archive: %w", err)
	}
	return output, nil
}

const registryHashPrefix = "sha256:"

// registryHash is the optional "hash" of a registry package entry. Decoding
// never fails: a malformed value is only recorded, so that just the affected
// package is rejected when it is resolved instead of the whole index.
type registryHash struct {
	digest  string
	present bool
	valid   bool
}

// registryBool is an optional advisory boolean of a registry index, such as
// "deprecated". Decoding never fails. Only a boolean of the YAML 1.2 core
// schema is recognized: true, True or TRUE is true, and any other value is
// false, like an omitted one. This includes quoted strings such as "true",
// words such as yes, numbers, lists and mappings.
type registryBool bool

func (b *registryBool) UnmarshalYAML(value *yaml.Node) error {
	*b = registryBool(value.Kind == yaml.ScalarNode && value.ShortTag() == "!!bool" &&
		slices.Contains([]string{"true", "True", "TRUE"}, value.Value))
	return nil
}

// registryText is an optional advisory text of a registry index, such as
// "deprecation_message". Decoding never fails: a scalar such as a number or a
// boolean is read as its text, and a list or a mapping is read as empty.
type registryText string

func (t *registryText) UnmarshalYAML(value *yaml.Node) error {
	var s string
	if err := value.Decode(&s); err != nil {
		s = ""
	}
	*t = registryText(s)
	return nil
}

func (h *registryHash) UnmarshalYAML(value *yaml.Node) error {
	h.present = true
	h.valid = false
	if value.Kind != yaml.ScalarNode || value.Tag != "!!str" {
		return nil
	}
	hexDigest, ok := strings.CutPrefix(value.Value, registryHashPrefix)
	if !ok || len(hexDigest) != sha256.Size*2 {
		return nil
	}
	for _, c := range hexDigest {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return nil
		}
	}
	h.digest = hexDigest
	h.valid = true
	return nil
}

type pkgEntry struct {
	PlatformTuple string       `yaml:"platform"`
	URL           string       `yaml:"url"`
	Hash          registryHash `yaml:"hash"`
}

type pkginfo struct {
	Version    *semver.Version `yaml:"version"`
	Packages   []pkgEntry      `yaml:"packages"`
	Yanked     bool            `yaml:"-"`
	YankReason string          `yaml:"-"`
}

// UnmarshalYAML decodes a version record of a registry index. Like the
// deprecation fields of a driver entry, a malformed yank field cannot make
// the whole index unreadable.
func (p *pkginfo) UnmarshalYAML(value *yaml.Node) error {
	type plain pkginfo // drops this method
	record := struct {
		plain      `yaml:",inline"`
		Yanked     registryBool `yaml:"yanked"`
		YankReason registryText `yaml:"yank_reason"`
	}{plain(*p), registryBool(p.Yanked), registryText(p.YankReason)}
	if err := value.Decode(&record); err != nil {
		return err
	}
	*p = pkginfo(record.plain)
	p.Yanked = bool(record.Yanked)
	p.YankReason = string(record.YankReason)
	return nil
}

// versionInfo exports a version record.
func (p pkginfo) versionInfo() VersionInfo {
	pkgs := make([]PackageInfo, 0, len(p.Packages))
	for _, pkg := range p.Packages {
		pkgs = append(pkgs, PackageInfo{
			Platform: pkg.PlatformTuple,
			URL:      pkg.URL,
		})
	}
	return VersionInfo{
		Version:    p.Version,
		Packages:   pkgs,
		Yanked:     p.Yanked,
		YankReason: p.YankReason,
	}
}

func (p pkginfo) hasBuildFor(target resolution.Target) bool {
	return slices.ContainsFunc(p.Packages, func(entry pkgEntry) bool {
		return target.MatchesPlatformTuple(entry.PlatformTuple)
	})
}

// packageForVersion finds a unique build in the selected version record.
// Keep the index tuple for constructing the archive URL.
func (d Driver) packageForVersion(selected pkginfo, target resolution.Target, platformTuple string) (PkgInfo, error) {
	var pkg pkgEntry
	found := false
	version := selected.Version.String()
	for _, entry := range selected.Packages {
		if !target.MatchesPlatformTuple(entry.PlatformTuple) {
			continue
		}
		if found {
			return PkgInfo{}, fmt.Errorf("version %s of driver %s lists more than one package for %s, so its build for that platform is ambiguous",
				version, d.Path, target.PlatformTuple())
		}
		pkg, found = entry, true
	}
	if len(selected.Packages) == 0 {
		return PkgInfo{}, fmt.Errorf("no packages available for version %s", version)
	}
	if d.Registry == nil {
		return PkgInfo{}, fmt.Errorf("cannot resolve package URL for %s: driver has no registry", d.Title)
	}
	if !found {
		return PkgInfo{}, fmt.Errorf("no package found for platform '%s'", platformTuple)
	}
	if pkg.Hash.present && !pkg.Hash.valid {
		return PkgInfo{}, fmt.Errorf("invalid archive hash in registry for driver %s version %s platform %s: expected %s followed by 64 lowercase hex characters",
			d.Path, version, pkg.PlatformTuple, registryHashPrefix)
	}

	base := d.Registry.BaseURL
	var uri *url.URL
	if pkg.URL != "" {
		var err error
		uri, err = url.Parse(pkg.URL)
		if err != nil {
			return PkgInfo{}, &InvalidPackageURLError{URL: pkg.URL, Err: err}
		}
		if !uri.IsAbs() {
			uri = base.JoinPath(pkg.URL)
		}
	} else {
		uri = base.JoinPath(d.Path, version, d.Path+"_"+pkg.PlatformTuple+"-"+version+".tar.gz")
	}

	return PkgInfo{
		Driver:        d,
		Version:       selected.Version,
		PlatformTuple: pkg.PlatformTuple,
		Path:          uri,
		ArchiveSHA256: pkg.Hash.digest,
		Yanked:        selected.Yanked,
		YankReason:    selected.YankReason,
	}, nil
}

func filter[T any](items iter.Seq[T], predicate func(T) bool) iter.Seq[T] {
	return func(yield func(T) bool) {
		for item := range items {
			if predicate(item) && !yield(item) {
				return
			}
		}
	}
}

// Driver is a single driver in a registry and its available versions.
//
// A Driver is read from a registry index. Encoding it as YAML does not give
// back the entry it was read from: fields such as the deprecation status are
// not encoded.
type Driver struct {
	Registry *Registry `yaml:"-"`

	Title   string `yaml:"name"`
	Desc    string `yaml:"description"`
	License string `yaml:"license"`
	Path    string `yaml:"path"`
	// URLs holds the index's "urls" field, which is reserved: dbc reads it
	// but does not use it.
	URLs    []string  `yaml:"urls"`
	DocsURL string    `yaml:"docs_url"`
	PkgInfo []pkginfo `yaml:"pkginfo"`

	// Deprecated is true when the registry marks this driver entry as
	// deprecated. It applies only to this registry's entry. An entry with the
	// same path in another registry has its own value. It is a notice for
	// users and does not change which registry or version is selected.
	//
	// For drivers built without reading an index, such as from a lock file or
	// an installed manifest, the zero value means the status is unknown.
	//
	// Only a boolean of the YAML 1.2 core schema is recognized. Any other
	// value, such as the quoted string "true", is read as false, and the rest
	// of the index stays readable.
	Deprecated bool `yaml:"-"`
	// DeprecationMessage is the registry's optional plain-text explanation
	// for users, such as which driver to use instead. It is empty when the
	// registry gives none, and it has no effect unless Deprecated is true.
	// A number or a boolean is read as its text, and a list or a mapping is
	// read as empty.
	DeprecationMessage string `yaml:"-"`
}

// UnmarshalYAML decodes a driver entry of a registry index. The advisory
// fields are decoded so that a malformed value cannot make the whole index
// unreadable, since readers that predate them ignore them.
func (d *Driver) UnmarshalYAML(value *yaml.Node) error {
	type plain Driver // drops this method
	entry := struct {
		plain              `yaml:",inline"`
		Deprecated         registryBool `yaml:"deprecated"`
		DeprecationMessage registryText `yaml:"deprecation_message"`
	}{plain(*d), registryBool(d.Deprecated), registryText(d.DeprecationMessage)}
	if err := value.Decode(&entry); err != nil {
		return err
	}
	*d = Driver(entry.plain)
	d.Deprecated = bool(entry.Deprecated)
	d.DeprecationMessage = string(entry.DeprecationMessage)
	return nil
}

func (d Driver) HasNonPrerelease() bool {
	return slices.ContainsFunc(d.PkgInfo, func(p pkginfo) bool {
		return p.Version.Prerelease() == ""
	})
}

func (d Driver) validatePackageVersions() error {
	for _, pkg := range d.PkgInfo {
		// TODO: we may want to do other validation
		if pkg.Version == nil {
			return fmt.Errorf("invalid package metadata for driver %s: missing version", d.Path)
		}
	}
	return nil
}

// GetWithConstraint returns the newest compatible package satisfying c.
//
// This lookup uses only this Driver and performs no signer checks. It accepts
// constraints containing build metadata, but compares only SemVer precedence,
// so build metadata does not select a record. Among records of equal precedence it
// prefers the first record that has a build for platformTuple. A nil constraint
// limits selection to stable versions.
//
// Deprecated: Use SelectRegistry to resolve a version constraint.
func (d Driver) GetWithConstraint(c *semver.Constraints, platformTuple string) (PkgInfo, error) {
	target, err := resolution.TargetFromPlatformTuple(platformTuple)
	if err != nil {
		return PkgInfo{}, err
	}
	if err := d.validatePackageVersions(); err != nil {
		return PkgInfo{}, err
	}
	var latest pkginfo
	var eligible bool
	for _, pkg := range d.PkgInfo {
		if !resolution.VersionEligible(pkg.Version, c, false) {
			continue
		}
		eligible = true
		if latest.Version != nil && !pkg.Version.GreaterThan(latest.Version) {
			continue
		}
		if pkg.hasBuildFor(target) {
			latest = pkg
		}
	}
	if !eligible {
		return PkgInfo{}, d.selectionMiss(c)
	}
	if latest.Version == nil {
		return PkgInfo{}, fmt.Errorf("no package found for platform '%s'", platformTuple)
	}
	return d.packageForVersion(latest, target, platformTuple)
}

func (d Driver) selectionMiss(constraint *semver.Constraints) error {
	switch {
	case constraint != nil && len(d.PkgInfo) == 0:
		return packageMiss{fmt.Errorf("no package info available for driver %s", d.Path)}
	case constraint != nil:
		return packageMiss{fmt.Errorf("no package found for driver %s that satisfies constraints %s", d.Path, constraint)}
	case len(d.PkgInfo) > 0:
		// TODO: it may also be possible there's no packages for this platform?
		return packageMiss{fmt.Errorf("driver `%s` not found (but prerelease versions filtered out); try: dbc install --pre %s", d.Path, d.Path)}
	default:
		return packageMiss{fmt.Errorf("driver `%s` not found", d.Path)}
	}
}

// Versions lists versions with a build for platformTuple. An invalid platform
// tuple yields an empty collection.
func (d Driver) Versions(platformTuple string) semver.Collection {
	target, err := resolution.TargetFromPlatformTuple(platformTuple)
	if err != nil {
		return semver.Collection{}
	}
	versions := make(semver.Collection, 0, len(d.PkgInfo))
	for _, pkg := range d.PkgInfo {
		if pkg.Version != nil && pkg.hasBuildFor(target) {
			versions = append(versions, pkg.Version)
		}
	}

	sort.Sort(versions)
	return versions
}

// GetPackage returns the package of version for platformTuple. A non-nil
// version must match exactly one record by its full version string, including
// build metadata. If version is nil, it selects the highest SemVer precedence
// before checking platform availability and reports an error if multiple
// records share that precedence. Prereleases require allowPrerelease.
//
// GetWithConstraint can choose an older version that has a build for
// platformTuple. GetPackage with a nil version fails if the highest version
// lacks that build. Neither skips yanked versions: a nil version can select
// one. Use SelectRegistry for constraint-based resolution, which does.
func (d Driver) GetPackage(version *semver.Version, platformTuple string, allowPrerelease bool) (PkgInfo, error) {
	target, err := resolution.TargetFromPlatformTuple(platformTuple)
	if err != nil {
		return PkgInfo{}, err
	}
	if err := d.validatePackageVersions(); err != nil {
		return PkgInfo{}, err
	}
	pkglist := d.PkgInfo

	// Filter prereleases when no specific stable version is requested.
	// When version is a specific stable release (Prerelease() == ""),
	// filtering is unnecessary — the exact-match search below will
	// only match the requested stable version.
	if !allowPrerelease && (version == nil || version.Prerelease() != "") {
		hadPackages := len(d.PkgInfo) > 0
		pkglist = slices.Collect(filter(slices.Values(d.PkgInfo), func(p pkginfo) bool {
			return p.Version.Prerelease() == ""
		}))
		if len(pkglist) == 0 {
			if hadPackages {
				return PkgInfo{}, packageMiss{fmt.Errorf("driver `%s` not found (but prerelease versions filtered out); try: dbc install --pre %s", d.Path, d.Path)}
			}
			return PkgInfo{}, packageMiss{fmt.Errorf("driver `%s` not found", d.Path)}
		}
	}

	var pkg pkginfo
	if version == nil {
		if len(pkglist) == 0 {
			return PkgInfo{}, packageMiss{fmt.Errorf("driver `%s` not found", d.Path)}
		}
		pkg = pkglist[0]
		tied := false
		for _, candidate := range pkglist[1:] {
			switch order := candidate.Version.Compare(pkg.Version); {
			case order > 0:
				pkg, tied = candidate, false
			case order == 0:
				tied = true
			}
		}
		if tied {
			return PkgInfo{}, fmt.Errorf("driver %s lists multiple records at the same highest SemVer precedence as %s, so the latest version is ambiguous", d.Path, pkg.Version)
		}
	} else {
		for _, candidate := range pkglist {
			if !resolution.SameVersion(candidate.Version, version) {
				continue
			}
			if pkg.Version != nil {
				return PkgInfo{}, fmt.Errorf("driver %s lists more than one record for version %s, so the version is ambiguous", d.Path, version)
			}
			pkg = candidate
		}
		if pkg.Version == nil {
			if !allowPrerelease && version.Prerelease() != "" {
				return PkgInfo{}, packageMiss{fmt.Errorf("version %s is a prerelease; use --pre to allow it", version)}
			}
			return PkgInfo{}, packageMiss{fmt.Errorf("version %s not found", version)}
		}
	}

	return d.packageForVersion(pkg, target, platformTuple)
}

// MaxVersion returns the record with the highest SemVer precedence, or false
// if the driver has no version records. Ties return the first such record in
// index order.
func (d Driver) MaxVersion() (VersionInfo, bool) {
	if len(d.PkgInfo) == 0 {
		return VersionInfo{}, false
	}
	p := slices.MaxFunc(d.PkgInfo, func(a, b pkginfo) int {
		return a.Version.Compare(b.Version)
	})
	return p.versionInfo(), true
}

// PackageInfo holds the platform and raw URL string for a single package entry.
// The URL may be relative (joined against the registry base URL) or absolute.
type PackageInfo struct {
	Platform string
	URL      string
}

// VersionInfo holds the version and its associated packages for a driver.
type VersionInfo struct {
	Version  *semver.Version
	Packages []PackageInfo

	// Yanked is true when the registry marks this version record as yanked
	// to discourage new installations. It applies to every package of the
	// version in that registry. Only a boolean of the YAML 1.2 core schema is
	// recognized. Any other value, such as the quoted string "true", is read
	// as false. For a VersionInfo built without reading an index, the zero
	// value means the status is unknown.
	// SelectRegistry skips yanked versions unless the request names the
	// complete version.
	Yanked bool
	// YankReason is the registry's optional plain-text reason for the yank.
	// It is empty when the registry gives none, and it has no effect unless
	// Yanked is true. A number or a boolean is read as its text, and a list
	// or a mapping is read as empty.
	YankReason string
}

// AllVersions returns all version/package entries for the driver as exported
// VersionInfo values. This allows callers outside the dbc package to iterate
// over every version and platform without needing access to the unexported
// pkginfo type.
func (d Driver) AllVersions() []VersionInfo {
	result := make([]VersionInfo, 0, len(d.PkgInfo))
	for _, pi := range d.PkgInfo {
		result = append(result, pi.versionInfo())
	}
	return result
}

// GetDriverList lists the available drivers. The deprecated DBC_BASE_URL
// environment variable overrides the default registries.
//
// Deprecated: Use NewClient and Client.Search. Pass WithRegistries to
// NewClient to select registries explicitly.
func GetDriverList() ([]Driver, error) {
	ensureSetup()
	var opts []Option
	if val := os.Getenv("DBC_BASE_URL"); val != "" {
		opts = append(opts, WithBaseURL(val))
	}
	c, err := NewClient(append(opts, WithHTTPClient(getHTTPClient()))...)
	if err != nil {
		return nil, err
	}
	return c.Search(context.Background(), "")
}

// Deprecated: Signature verification is now handled internally by Client.Install.
// SignedByColumnar returns nil if the library was signed by
// the columnar public key (embedded in the CLI) or an error
// otherwise.
func SignedByColumnar(lib, sig io.Reader) error {
	key, err := ColumnarSigningKey()
	if err != nil {
		return err
	}
	return key.Verify(lib, sig)
}

// InvalidPackageURLError reports that a package URL published in a registry
// index could not be parsed.
type InvalidPackageURLError struct {
	URL string
	Err error
}

func (e *InvalidPackageURLError) Error() string {
	return fmt.Sprintf("invalid package URL %q: %v", e.URL, e.Err)
}

func (e *InvalidPackageURLError) Unwrap() error { return e.Err }

// ErrPackageMiss indicates that selection found no eligible version.
var ErrPackageMiss = errors.New("no eligible package version")

// packageMiss marks a miss from a single Driver lookup.
type packageMiss struct{ error }

func (e packageMiss) Is(target error) bool { return target == ErrPackageMiss }

// RegistryIndexError reports that the index of one registry could not be
// fetched or parsed. Client.Search and Client.FetchIndex use one per failed registry.
type RegistryIndexError struct {
	// Registry is the configuration of the registry, which also tells how
	// its packages are verified.
	Registry *Registry
	Err      error
}

// Error names the registry without credentials. The cause is redacted too:
// an HTTP error repeats the request URL with the registry's user information
// and query. Unwrap still returns the original cause.
func (e *RegistryIndexError) Error() string {
	msg := fmt.Sprintf("registry %s: %v", registryLabel(e.Registry), e.Err)
	if e.Registry == nil {
		return msg
	}
	return registryurl.Redact(msg, registryurl.Secrets([]*url.URL{e.Registry.BaseURL}))
}

func (e *RegistryIndexError) Unwrap() error { return e.Err }

// ErrIncompleteIndex is returned by SelectRegistry
// when the index of a registry is missing and that registry might list the
// driver with another signer than the registries that do list it. Choosing where a driver comes
// from compares the signers of every registry that lists the driver, so a
// missing index only matters when its registry's signer differs (or cannot
// be determined).
var ErrIncompleteIndex = errors.New("the index of a registry that might list the driver with another signer is missing")

// SignerConflictError is returned by SelectRegistry
// when registries whose packages are verified with different signers list
// the same driver name: registries with different certificates, or two
// unsigned registries. A registry must be chosen explicitly to resolve a
// driver with conflicting signers.
type SignerConflictError struct {
	Name string
	// Registries are the registries that list the driver, in priority order.
	Registries []*Registry
	// Signers describe the signers of Registries, in the same order.
	Signers []string
}

func (e *SignerConflictError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "driver `%s` is published by registries whose packages are verified with different signers:", e.Name)
	for i, r := range e.Registries {
		fmt.Fprintf(&b, " %s (%s)", registryLabel(r), e.Signers[i])
		if i < len(e.Registries)-1 {
			b.WriteString(",")
		}
	}
	return b.String()
}

// registryLabel names a registry in messages without its user information,
// query or fragment, which may hold credentials.
func registryLabel(r *Registry) string {
	if r == nil || r.BaseURL == nil {
		return "unknown registry"
	}
	u := *r.BaseURL
	u.User, u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment = nil, "", false, "", ""
	if r.Name != "" {
		return fmt.Sprintf("%s [%s]", u.String(), r.Name)
	}
	return u.String()
}

// checkRegistrySigners establishes the trust boundary before version selection.
func checkRegistrySigners(drivers []Driver, indexErr error, name string, signerOf func(*Registry) (signerIdentity, error)) error {
	var candidates []*Registry
	for _, d := range drivers {
		if d.Path == name && !slices.Contains(candidates, d.Registry) {
			candidates = append(candidates, d.Registry)
		}
	}
	// A single registry without failed ones needs no comparison, so its key
	// is not read here.
	if len(candidates) > 1 || indexErr != nil {
		signers := make([]signerIdentity, 0, len(candidates))
		for _, r := range candidates {
			signer, err := signerOf(r)
			if err != nil {
				return fmt.Errorf("driver %s: %s: %w", name, registryLabel(r), err)
			}
			signers = append(signers, signer)
		}
		for _, s := range signers[min(1, len(signers)):] {
			if s.key != signers[0].key {
				labels := make([]string, len(signers))
				for i, s := range signers {
					labels[i] = s.label
				}
				return &SignerConflictError{Name: name, Registries: candidates, Signers: labels}
			}
		}
		if indexErr != nil {
			if err := checkFailedRegistries(indexErr, signers, signerOf); err != nil {
				return fmt.Errorf("cannot resolve driver %s: %w", name, err)
			}
		}
	}

	return nil
}

// checkFailedRegistries returns ErrIncompleteIndex, joined with indexErr,
// unless every failure in indexErr is a RegistryIndexError of a registry
// whose signer is the same as the candidates' signer (signers), or, without
// candidates, the same as that of the other failed registries.
func checkFailedRegistries(indexErr error, signers []signerIdentity, signerOf func(*Registry) (signerIdentity, error)) error {
	failed, ok := failedRegistries(indexErr)
	if !ok {
		return fmt.Errorf("%w:\n%w", ErrIncompleteIndex, indexErr)
	}
	var want string
	known := len(signers) > 0
	if known {
		want = signers[0].key
	}
	for _, r := range failed {
		signer, err := signerOf(r)
		if err != nil {
			return fmt.Errorf("%w: %s: %w\n%w", ErrIncompleteIndex, registryLabel(r), err, indexErr)
		}
		if !known {
			want, known = signer.key, true
		}
		if signer.key != want {
			return fmt.Errorf("%w:\n%w", ErrIncompleteIndex, indexErr)
		}
	}
	return nil
}

// failedRegistries returns the registries of the RegistryIndexErrors in the
// tree of err, and whether every failure in it is one with a registry. It
// does not look inside a RegistryIndexError: its cause is the failure of
// that one registry.
func failedRegistries(err error) ([]*Registry, bool) {
	switch e := err.(type) {
	case *RegistryIndexError:
		return []*Registry{e.Registry}, e.Registry != nil
	case interface{ Unwrap() []error }:
		var all []*Registry
		for _, sub := range e.Unwrap() {
			registries, ok := failedRegistries(sub)
			if !ok {
				return nil, false
			}
			all = append(all, registries...)
		}
		return all, len(all) > 0
	case interface{ Unwrap() error }:
		return failedRegistries(e.Unwrap())
	}
	return nil, false
}
