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

package packslip

import (
	"errors"
	"fmt"
	"strings"
)

// GitHubIssuer is the OIDC issuer of GitHub Actions, which signs the releases
// of every github.com project.
const GitHubIssuer = "https://token.actions.githubusercontent.com"

var (
	errProjectMismatch     = errors.New("signed for another project")
	errDifferentRepository = errors.New("signed from a different repository")
)

// Pin is a repository that a project's releases and release list must come from. It gives a
// repository ID, a signer fingerprint or both.
type Pin struct {
	// Source says where the pin comes from, such as "dbc.lock", for errors.
	Source string
	// RepositoryID is the forge's ID of the repository. A certificate without
	// an ID cannot be compared with it, and is then checked by name alone.
	RepositoryID string
	// Fingerprint is a signer fingerprint. It refuses a certificate without a
	// repository ID.
	Fingerprint string
}

// Release is a release statement whose signer may sign for the requested
// project.
type Release struct {
	Statement *Statement
	// RepositoryID is the repository ID to pin for later releases. It is empty
	// when the certificate does not record one.
	RepositoryID string
	// Renamed reports that the repository was renamed or transferred:
	// Statement.Project is its name at the time of signing.
	Renamed bool
}

// AuthenticateRelease reads the release statement of a verified bundle and
// checks that it was signed from the repository of the requested project, and
// that it matches every pin. Only github.com projects are supported.
//
// Without a pin it trusts whichever repository has the project's name now. It
// does not compare the release with earlier ones, for which
// [Store.AcceptRelease] is, and it does not check the downloaded files.
func AuthenticateRelease(v *Verified, requested string, pins ...Pin) (*Release, error) {
	s, err := ParseStatement(v.Payload)
	if err != nil {
		return nil, err
	}
	renamed, err := authenticate(v.Certificate, requested, s.Project, s.Identity, pins)
	if err != nil {
		return nil, fmt.Errorf("packslip: %w", err)
	}
	return &Release{
		Statement:    s,
		RepositoryID: v.Certificate.SourceRepositoryIdentifier,
		Renamed:      renamed,
	}, nil
}

// authenticate checks the project and the identity that a statement declares
// against its certificate, the requested project and the pins.
func authenticate(c Claims, requested, signed string, declared Identity, pins []Pin) (renamed bool, err error) {
	if err := checkSigner(declared, c); err != nil {
		return false, err
	}
	return checkProject(requested, signed, c, pins)
}

// checkSigner requires a statement to name the signer that the certificate
// identifies.
func checkSigner(declared Identity, c Claims) error {
	if declared.Scheme != SchemeKeyless {
		return fmt.Errorf("the statement declares the signing scheme %q, but the bundle is signed with a certificate", declared.Scheme)
	}
	if declared.KeyID != c.SubjectAlternativeName {
		return fmt.Errorf("the statement declares the signer %q, but the certificate is for %q", declared.KeyID, c.SubjectAlternativeName)
	}
	if declared.Issuer != c.Issuer {
		return fmt.Errorf("the statement declares the issuer %q, but the certificate has %q", declared.Issuer, c.Issuer)
	}
	return nil
}

// checkProject requires signed, the project that a statement names, to be the
// requested project and the certificate to come from its repository. The names
// may differ if a pin shows that the repository is the same.
func checkProject(requested, signed string, c Claims, pins []Pin) (renamed bool, err error) {
	want, err := parseGitHubProject(requested)
	if err != nil {
		return false, err
	}
	got, err := parseGitHubProject(signed)
	if err != nil {
		return false, fmt.Errorf("%w: %w", errProjectMismatch, err)
	}
	if c.Issuer != GitHubIssuer {
		return false, fmt.Errorf("%s must be signed through %s, not %q", signed, GitHubIssuer, c.Issuer)
	}
	if err := checkRepository(got, c); err != nil {
		return false, err
	}

	samePinned := false
	for _, pin := range pins {
		compared, err := pin.check(c)
		if err != nil {
			return false, err
		}
		samePinned = samePinned || compared
	}

	if got.subpath != want.subpath {
		return false, fmt.Errorf("%w: %s, not %s", errProjectMismatch, signed, requested)
	}
	if lowerASCII(got.repository) == lowerASCII(want.repository) {
		return false, nil
	}
	if !samePinned {
		return false, fmt.Errorf("%w: %s, not %s, and no pinned repository ID shows that they are the same repository", errProjectMismatch, signed, requested)
	}
	return true, nil
}

// checkRepository requires the certificate to come from a workflow run of the
// project's repository. The workflow itself may belong to another repository.
// Only a certificate that does not record its source repository is judged by
// the workflow.
func checkRepository(p githubProject, c Claims) error {
	uri := "https://github.com/" + p.repository
	if c.SourceRepositoryURI != "" {
		if lowerASCII(c.SourceRepositoryURI) != lowerASCII(uri) {
			return fmt.Errorf("the certificate is for the repository %q, not %s", c.SourceRepositoryURI, uri)
		}
		return nil
	}
	if !strings.HasPrefix(lowerASCII(c.SubjectAlternativeName), lowerASCII(uri)+"/") {
		return fmt.Errorf("the signer %q is not a workflow of %s", c.SubjectAlternativeName, uri)
	}
	return nil
}

// check compares the certificate with the pin. It reports false without an
// error when the certificate has no repository ID to compare.
func (p Pin) check(c Claims) (bool, error) {
	if p.RepositoryID == "" && p.Fingerprint == "" {
		return false, fmt.Errorf("the pin from %s is empty", p.Source)
	}
	id := c.SourceRepositoryIdentifier
	if p.Fingerprint != "" {
		if !fingerprintForm.MatchString(p.Fingerprint) {
			return false, fmt.Errorf("the pin from %s is invalid: %q is not a signer fingerprint", p.Source, p.Fingerprint)
		}
		actual := SignerFingerprint(c.Issuer, id)
		if actual == "" {
			return false, fmt.Errorf("the certificate has no usable repository ID to compare with the signer fingerprint %s from %s", p.Fingerprint, p.Source)
		}
		if actual != p.Fingerprint {
			return false, fmt.Errorf("%w: its signer fingerprint is %s, but %s pins %s", errDifferentRepository, actual, p.Source, p.Fingerprint)
		}
	}
	if p.RepositoryID != "" && id != "" && id != p.RepositoryID {
		return false, fmt.Errorf("%w: its repository ID is %q, but %s pins %q", errDifferentRepository, id, p.Source, p.RepositoryID)
	}
	return id != "", nil
}

// githubProject is a project name on github.com.
type githubProject struct {
	repository string // owner/repo, compared without regard to ASCII case
	subpath    string // a tool in a monorepo, compared exactly
}

func parseGitHubProject(name string) (githubProject, error) {
	if !validProject(name) {
		return githubProject{}, fmt.Errorf("invalid project %q", name)
	}
	path, ok := strings.CutPrefix(name, "github.com/")
	if !ok {
		return githubProject{}, fmt.Errorf("unsupported project %s: only github.com projects are supported", name)
	}
	parts := strings.SplitN(path, "/", 3)
	if len(parts) < 2 {
		return githubProject{}, fmt.Errorf("project %s does not name a repository", name)
	}
	p := githubProject{repository: parts[0] + "/" + parts[1]}
	if len(parts) == 3 {
		p.subpath = parts[2]
	}
	return p, nil
}

// lowerASCII lowers only ASCII letters. strings.EqualFold would also equate
// letters such as K and the Kelvin sign.
func lowerASCII(s string) string {
	return strings.Map(func(c rune) rune {
		if 'A' <= c && c <= 'Z' {
			return c + ('a' - 'A')
		}
		return c
	}, s)
}
